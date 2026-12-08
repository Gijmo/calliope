package verbs

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/tree"
)

type world struct {
	fixture  *chaosdial.Fixture
	producer *bus.MemoryProducer
	deps     Deps
}

func newWorld() *world {
	fixture := chaosdial.NewFixture()
	prose := blobs.NewFixtureStore()
	producer := &bus.MemoryProducer{}

	return &world{fixture: fixture, producer: producer, deps: Deps{
		Revisions:     notes.NewFixtureRevisionStore(),
		Chaos:         &chaosdial.Facet{Dial: fixture, Scope: testNotes},
		Tags:          notes.NewFixtureTagStore(),
		Focus:         &bus.FocusRegister{},
		Containers:    &tree.Facet{Blobs: prose, Dial: fixture, GC: blobs.NewFixtureGc(prose)},
		Consciousness: bus.NewConsciousnessPublisher(producer, time.Now),
		Telemetry:     &bus.MemoryProducer{},
	}}
}

func (w *world) call(t *testing.T, verb string, args map[string]any) map[string]any {
	t.Helper()
	res := callOn(t, w.deps, verb, args)
	if res.IsError {
		t.Fatalf("%s refused: %s", verb, textOf(t, res))
	}
	m, _ := res.StructuredContent.(map[string]any)

	return m
}

func (w *world) mint(t *testing.T, title string) string {
	t.Helper()

	return asserts.As[string](t, w.call(t, createNote, map[string]any{title2: title})["node_id"])
}

func (w *world) add(t *testing.T, container string, op map[string]any) map[string]any {
	t.Helper()

	return w.call(t, writeContainer, map[string]any{container2: container, "ops": []any{op}})
}

func (w *world) firstBlock(t *testing.T, node string) map[string]any {
	t.Helper()

	return asserts.As[map[string]any](
		t,
		asserts.As[[]any](t, w.call(t, "read_container", map[string]any{container2: node})["blocks"])[0],
	)
}

func TestAnEditRepublishesTheContainersThatPlaceIt(t *testing.T) {
	t.Parallel()
	world := newWorld()
	origin, placer := world.mint(t, "Alpha"), world.mint(t, "Beta")
	block := world.firstBlock(t, origin)
	slot, blob := asserts.As[string](t, block["slot"]), asserts.As[string](t, block["blobId"])
	world.add(t, placer, map[string]any{"op": testAdd, "ref": slot, testPosition: "a1"})
	world.producer.Reset()
	saved := world.add(t, origin, map[string]any{"op": "update", "slot": slot, "oldBlobId": blob, testText: "changed"})
	if saved["noop"] != false {
		t.Errorf("the edit netted out: %v", saved)
	}
}

func TestPublishingWithoutAPublisherOrTagsDoesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	bare := &registry{}
	bare.publishNote(ctx, "n", "")
	if got := bare.afterContainerWrite(ctx, "n"); got != nil {
		t.Errorf("no facets reconcile nothing: %v", got)
	}
	w := newWorld()
	if got := (&registry{deps: w.deps}).afterContainerWrite(ctx, zeros); got != nil {
		t.Errorf("a node that is no note reconciles nothing: %v", got)
	}
}

func TestASuppressedNoteIsRetractedNotProjected(t *testing.T) {
	t.Parallel()
	world := newWorld()
	node := world.mint(t, "Alpha")
	world.add(t, node, map[string]any{"op": testAdd, testText: "words", testPosition: "a1"})
	world.call(t, "delete_note", map[string]any{"ids": []any{node}, "dry_run": false})
	world.producer.Reset()
	(&registry{deps: world.deps}).publishNote(context.Background(), node, "")
	records := world.producer.Records()
	if len(records) != 1 || records[0].Value != nil {
		t.Errorf("a suppressed note is one tombstone, got %d record(s)", len(records))
	}
}

type stampedDial struct {
	chaosdial.Dial

	edges   []chaosdial.NodeEdge
	history []chaosdial.HistoryEntry
}

func (d stampedDial) Edges(ctx context.Context, token string) ([]chaosdial.NodeEdge, error) {
	held, err := d.Dial.Edges(ctx, token)

	return append(held, d.edges...), err
}

func (d stampedDial) History(context.Context, []string, []string, string) ([]chaosdial.HistoryEntry, error) {
	return d.history, nil
}

func TestProjectNoteTakesTheArchiveFlagAndStampsFromEdgesAndHistory(t *testing.T) {
	t.Parallel()
	world := newWorld()
	node := world.mint(t, "Alpha")
	world.add(t, node, map[string]any{"op": testAdd, testText: "words", testPosition: "a1"})
	first, last := "2026-01-02T03:04:05.000Z", "2026-02-03T04:05:06.000Z"
	dial := stampedDial{
		Dial:    world.fixture,
		edges:   []chaosdial.NodeEdge{{Predicate: "isArchived", Value: true2}},
		history: []chaosdial.HistoryEntry{{Tx: 1, At: &first}, {Tx: 2, At: &last}},
	}
	facet := &tree.Facet{Blobs: world.deps.Containers.Blobs, Dial: dial, GC: world.deps.Containers.GC}
	p, ok, err := projectNote(context.Background(), facet, node, "")
	if err != nil || !ok {
		t.Fatalf("projectNote = %v, %v, %v", p, ok, err)
	}
	if p.Lifecycle != "archived" || p.CreatedAt != first || p.UpdatedAt != last {
		t.Errorf("projection = %q created %q updated %q", p.Lifecycle, p.CreatedAt, p.UpdatedAt)
	}
}

func TestTrimmedDropsTrailingSpace(t *testing.T) {
	t.Parallel()
	if got := trimmed(" \t a b \n"); got != "a b" {
		t.Errorf("trimmed = %q", got)
	}
}

func TestDateTimeDropsWhatIsNoDate(t *testing.T) {
	t.Parallel()
	bad := "garbage"
	if dateTime(&bad) != nil {
		t.Error("a string that is no date answers none")
	}
}

type nilTags struct{ notes.TagStore }

func (nilTags) Distinct(context.Context, notes.IDSet) ([]notes.TagCount, error) { return nil, nil }

type nilDeltas struct{ notes.RevisionStore }

func (nilDeltas) DeltasFor(context.Context, int64) ([]notes.RevisionDeltaRow, error) {
	return nil, nil
}

type nilHistory struct{ chaosdial.Dial }

func (nilHistory) History(context.Context, []string, []string, string) ([]chaosdial.HistoryEntry, error) {
	return nil, nil
}

func emptyList(t *testing.T, m map[string]any, key string) {
	t.Helper()
	list, ok := m[key].([]any)
	if !ok || len(list) != 0 {
		t.Errorf("%s = %#v, want an empty list", key, m[key])
	}
}

func TestAnEmptyStoreAnswerAnEmptyListNotNull(t *testing.T) {
	t.Parallel()
	world := newWorld()
	world.deps.Tags = nilTags{world.deps.Tags}
	emptyList(t, world.call(t, "list_tags", map[string]any{}), "tags")

	world = newWorld()
	world.deps.Revisions = nilDeltas{world.deps.Revisions}
	emptyList(t, world.call(t, "revision_deltas", map[string]any{"revision_id": 1}), "deltas")

	world = newWorld()
	world.deps.Containers = &tree.Facet{
		Blobs: world.deps.Containers.Blobs,
		Dial:  nilHistory{world.fixture},
		GC:    world.deps.Containers.GC,
	}
	emptyList(t, world.call(t, "container_history", map[string]any{container2: zeros}), "transactions")
}

func TestStyxAddressesResolveToTheirContainers(t *testing.T) {
	t.Parallel()
	world := newWorld()
	node := world.mint(t, "Alpha")
	world.fixture.AssignStyx(node, "able-frost-casual")
	if got := world.call(t, "read_container", map[string]any{container2: "able-frost-casual"}); got["blocks"] == nil {
		t.Errorf("a styx address reads its container: %v", got)
	}
	batch := world.call(t, "read_containers", map[string]any{"containers": []any{"able-frost-casual", node}})
	if list, _ := batch["containers"].([]any); len(list) == 0 {
		t.Errorf("a styx address reads in a batch: %v", batch)
	}
}

func TestSuppressingANoteHidesItsPins(t *testing.T) {
	t.Parallel()
	world := newWorld()
	node := world.mint(t, "Alpha")
	saved := world.add(t, node, map[string]any{"op": testAdd, testText: "stable text", testPosition: "a1"})
	slot := asserts.As[string](t, asserts.As[map[string]any](t, saved["minted"])["0"])
	stamp := "2026-12-03T11:00:00.000Z"
	message, err := json.Marshal(map[string]any{
		"v": 1, "type": "pointer-pin", "ts": stamp, "nodeId": node, "eventId": "e1", "pinId": "pin-1",
		"pointer": map[string]any{
			"kind":       "body",
			"node":       node,
			"section":    slot,
			"offsetFrom": 0,
			"offsetTo":   6,
			testText:     "stable",
			"ts":         stamp,
		},
	})
	asserts.NoErr(t, err)
	bus.HandleTelemetryMessage(world.deps.Focus, message, nil)
	if pins := asserts.As[[]any](t, world.call(t, "look", map[string]any{})["pins"]); len(pins) != 1 {
		t.Fatalf("a live note shows its pin, got %d", len(pins))
	}
	world.call(t, "delete_note", map[string]any{"ids": []any{node}, "dry_run": false})
	emptyList(t, world.call(t, "look", map[string]any{}), "pins")
}

func TestAnExportCarriesTheNotesFrontmatter(t *testing.T) {
	t.Parallel()
	world := newWorld()
	node := world.mint(t, "Alpha")
	world.call(t, "set_properties", map[string]any{
		"container_id": node,
		"properties":   []any{map[string]any{"predicate": "status", "values": []any{map[string]any{"literal": "open"}}}},
		"frontmatter":  "status: open",
	})
	exported := world.call(t, "export_note", map[string]any{"container_id": node})
	if md, _ := exported["markdown"].(string); !strings.Contains(md, "status: open") {
		t.Errorf("markdown = %q", md)
	}
}

func TestACallWithNoArgumentsRunsAsAnEmptyObject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, b := mcp.NewInMemoryTransports()
	_, err := NewServer("test", Deps{}).Connect(ctx, a, nil)
	asserts.NoErr(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, b, nil)
	asserts.NoErr(t, err)
	defer func() { _ = cs.Close() }()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: search2})
	asserts.NoErr(t, err)
	if !res.IsError || textOf(t, res) != "bad_args: required: query" {
		t.Errorf("no arguments = %q", textOf(t, res))
	}
}

func TestACallWhoseNumberDoesNotDecodeIsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, b := mcp.NewInMemoryTransports()
	_, err := NewServer("test", Deps{}).Connect(ctx, a, nil)
	asserts.NoErr(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, b, nil)
	asserts.NoErr(t, err)
	defer func() { _ = cs.Close() }()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: search2, Arguments: json.RawMessage(`{"query":"q","k":5.0}`)})
	asserts.NoErr(t, err)
	if !res.IsError || !strings.HasPrefix(textOf(t, res), "bad_args: decoding arguments: ") {
		t.Errorf("a number that is whole and spelled fractional = %q", textOf(t, res))
	}
}

func TestMustParsePanicsOnASchemaItCannotRead(t *testing.T) {
	t.Parallel()
	if !panics(func() { mustParse("x", []byte(`{`)) }) {
		t.Error("a schema that will not read must stop the boot")
	}
}

func TestSchemaCornersFallThrough(t *testing.T) {
	t.Parallel()
	s, err := parseSchema(json.RawMessage(`{"anyOf":5}`))
	if err != nil || len(s.branches) != 0 {
		t.Errorf("a union that is no list has no branches: %v %v", s, err)
	}
	if got := shapeIssue("x", parse(t, `{"type":"array"}`), []any{1.0}, true); got != "" {
		t.Errorf("an array with no item schema holds: %q", got)
	}
	if got := shapeIssue(
		"k",
		parse(t, `{"type":"integer"}`),
		"x",
		true,
	); got != "Invalid input: expected number, received string at k" {
		t.Errorf("an integer given a string = %q", got)
	}
	if got := shapeIssue(
		"e",
		parse(t, `{"type":"string","enum":["a","b"]}`),
		1.0,
		true,
	); !strings.HasPrefix(got, "Invalid option") {
		t.Errorf("an enum given the wrong type = %q", got)
	}
	plain := parse(t, `{"anyOf":[{"type":"object","properties":{"a":{"type":"string"}}},{"type":"string"}]}`)
	if got := shapeIssue("x", plain, map[string]any{"a": 1.0}, true); got == "" {
		t.Error("an object no branch holds is refused")
	}
	closed := parse(t, `{"type":"object","properties":{"u":{"anyOf":[{"type":"string"},
		{"type":"object","additionalProperties":false,"properties":{"a":{"type":"string"}}}]}}}`)
	if got := doorCheck(closed, map[string]any{"u": map[string]any{"a": "x", "b": 1.0}}); got != "no such field: u.b" {
		t.Errorf("an undeclared field of a union branch = %q", got)
	}
}

const testAdd = "add"

const testPosition = "position"

const testText = "text"
