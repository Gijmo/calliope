package verbs

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strconv"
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

const (
	tapeDir  = "../../contract/tape"
	pinnedAt = "2026-12-03T12:00:00.000Z"
	maxSweep = 60
)

type tapeFile struct {
	Door  string     `json:"door"`
	Cases []tapeCase `json:"cases"`
}

type tapeCase struct {
	ID    string            `json:"id"`
	Env   map[string]string `json:"env"`
	Setup struct {
		Seed struct {
			Revisions []notes.RevisionRow      `json:"revisions"`
			Deltas    []notes.RevisionDeltaRow `json:"deltas"`
		} `json:"seed"`
		Faults struct {
			Telemetry *string `json:"telemetry"`
		} `json:"faults"`
	} `json:"setup"`
	Steps []tapeStep `json:"steps"`
}

type tapeStep struct {
	Request *struct {
		Method  string            `json:"method"`
		Path    string            `json:"path"`
		Query   json.RawMessage   `json:"query"`
		Headers map[string]string `json:"headers"`
		Body    json.RawMessage   `json:"body"`
		RawBody *string           `json:"raw_body"`
	} `json:"request"`
	Response *struct {
		ContentType string `json:"content_type"`
		Body        any    `json:"body"`
	} `json:"response"`
	FocusMessage json.RawMessage            `json:"focus_message"`
	Fault        map[string]json.RawMessage `json:"fault"`
	Chaos        []chaosdial.Op             `json:"chaos"`
}

func loadRestCases(t *testing.T) []tapeCase {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(tapeDir, "*.json"))
	if err != nil || len(names) == 0 {
		t.Fatalf("no tape under %s: %v", tapeDir, err)
	}
	var out []tapeCase
	for _, name := range names {
		if filepath.Base(name) == "tape.schema.json" {
			continue
		}
		raw, err := os.ReadFile(name)
		asserts.NoErr(t, err)
		var file tapeFile
		err = json.Unmarshal(raw, &file)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if file.Door == "sidecar" {
			continue
		}
		for _, c := range file.Cases {
			c.ID = filepath.Base(name) + ": " + c.ID
			out = append(out, c)
		}
	}

	return out
}

// tapeFaultError is a failure whose text the tape recorded.
type tapeFaultError string

func (f tapeFaultError) Error() string { return string(f) }

// sink is a producer that keeps what it is sent.
type sink struct{ bus.MemoryProducer }

type rig struct {
	b       *budget
	fixture *chaosdial.Fixture
	prose   *blobs.FixtureStore
	focus   *bus.FocusRegister
	session *mcp.ClientSession
}

func parseInputs() map[string]*schema {
	out := map[string]*schema{}
	for name := range defs() {
		s, err := parseSchema(mustRead(inputSchemas, "inputschema/"+name+".schema.json"))
		if err != nil {
			panic(err)
		}
		out[name] = s
	}

	return out
}

func newRig(t *testing.T, client tapeCase) *rig {
	t.Helper()
	buf := &budget{}
	revs := notes.NewFixtureRevisionStore()
	ctx := context.Background()
	for _, row := range client.Setup.Seed.Revisions {
		err := revs.ImportRevision(ctx, row)
		asserts.NoErr(t, err)
	}
	for _, row := range client.Setup.Seed.Deltas {
		err := revs.ImportDelta(ctx, row)
		asserts.NoErr(t, err)
	}
	fixture := chaosdial.NewFixture()
	dial := &faultDial{Dial: chaosdial.Attributing(fixture, revs), placed: fixture, b: buf}
	prose := blobs.NewFixtureStore()
	now, err := time.Parse(time.RFC3339Nano, pinnedAt)
	asserts.NoErr(t, err)
	telemetry := &sink{}
	if client.Setup.Faults.Telemetry != nil {
		telemetry.Err = tapeFaultError(*client.Setup.Faults.Telemetry)
	}
	reader := &rig{b: buf, fixture: fixture, prose: prose, focus: &bus.FocusRegister{}}
	deps := Deps{
		Revisions: &faultRevisions{RevisionStore: revs, b: buf},
		Chaos:     &chaosdial.Facet{Dial: dial, Scope: testNotes},
		Tags:      &faultTags{TagStore: notes.NewFixtureTagStore(), b: buf},
		Focus:     reader.focus,
		Containers: &tree.Facet{
			Blobs: &faultProse{ProseStore: prose, b: buf},
			Dial:  dial,
			GC:    &faultGC{GcStore: blobs.NewFixtureGc(prose), b: buf},
		},
		Consciousness: bus.NewConsciousnessPublisher(&faultProducer{inner: &sink{}, b: buf}, func() time.Time { return now }),
		Telemetry:     &faultProducer{inner: telemetry, b: buf},
		Getenv:        func(name string) string { return client.Env[name] },
	}
	server := NewServer("test", deps)
	a, z := mcp.NewInMemoryTransports()
	_, err = server.Connect(ctx, a, nil)
	asserts.NoErr(t, err)
	reader.session, err = mcp.NewClient(&mcp.Implementation{Name: "tape", Version: "1"}, nil).Connect(ctx, z, nil)
	asserts.NoErr(t, err)
	t.Cleanup(func() { _ = reader.session.Close() })

	return reader
}

// toolCall is the verb and arguments a recorded request makes, or false when
// the request is the door's own business (a refusal, a poll, a replay).
func toolCall(inputs map[string]*schema, step tapeStep) (string, map[string]any, bool) {
	req := step.Request
	if !replayable(step) {
		return "", nil, false
	}
	segs := strings.Split(strings.TrimPrefix(req.Path, "/v1/"), "/")
	verb := segs[0]
	schema, known := inputs[verb]
	if !known {
		return "", nil, false
	}
	args, ok := pathArgs(segs)
	if !ok {
		return "", nil, false
	}
	if len(req.Body) > 0 {
		var body map[string]any
		if json.Unmarshal(req.Body, &body) != nil || body == nil {
			return "", nil, false
		}
		maps.Copy(args, body)
	}
	if len(req.Query) > 0 && !queryArgs(req.Query, schema, args) {
		return "", nil, false
	}

	return verb, args, true
}

func replayable(step tapeStep) bool {
	req := step.Request
	if req == nil || step.Response == nil || step.Response.ContentType != "application/vnd.stellar.result+json" ||
		req.RawBody != nil {
		return false
	}
	for k := range req.Headers {
		if strings.EqualFold(k, "idempotency-key") {
			return false
		}
	}

	return true
}

func pathArgs(segs []string) (map[string]any, bool) {
	args := map[string]any{}
	switch {
	case len(segs) == 1:
	case len(segs) == 2 && segs[1] == "live":
		args["dry_run"] = false
	case len(segs) == 3 && segs[1] == "repo":
		args["repo"] = segs[2]
	default:
		return nil, false
	}

	return args, true
}

func queryArgs(raw json.RawMessage, schema *schema, args map[string]any) bool {
	var query map[string]string
	if json.Unmarshal(raw, &query) != nil {
		return false
	}
	for key, val := range query {
		p := schema.prop(key)
		if p == nil || len(p.types) == 0 {
			return false
		}
		typed, ok := typedQueryValue(p.types[0], val)
		if !ok {
			return false
		}
		args[key] = typed
	}

	return true
}

func typedQueryValue(kind, val string) (any, bool) {
	switch kind {
	case "integer":
		n, err := strconv.ParseInt(val, 10, 64)

		return n, err == nil
	case "boolean":
		b, err := strconv.ParseBool(val)

		return b, err == nil
	}

	return val, true
}

func (r *rig) call(t *testing.T, verb string, args map[string]any) map[string]any {
	t.Helper()
	res, err := r.session.CallTool(context.Background(), &mcp.CallToolParams{Name: verb, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", verb, err)
	}
	var joined strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			joined.WriteString(tc.Text)
		}
	}
	text := joined.String()
	raw, _ := json.Marshal(res.StructuredContent)
	var structured any
	_ = json.Unmarshal(raw, &structured)

	return map[string]any{testText: text, "structuredContent": structured, "isError": res.IsError}
}

func (r *rig) apply(t *testing.T, step tapeStep) {
	t.Helper()
	switch {
	case len(step.FocusMessage) > 0:
		bus.HandleTelemetryMessage(r.focus, step.FocusMessage, func() time.Time {
			now, _ := time.Parse(time.RFC3339Nano, pinnedAt)

			return now
		})
	case step.Fault != nil:
		r.fault(step.Fault)
	case step.Chaos != nil:
		_, err := r.fixture.Admit(context.Background(), step.Chaos, testNotes, nil)
		if err != nil {
			t.Fatalf("chaos step: %v", err)
		}
	}
}

func (r *rig) fault(f map[string]json.RawMessage) {
	for name, raw := range f {
		switch name {
		case "chaos_admit":
			var recorded []json.RawMessage
			if json.Unmarshal(raw, &recorded) != nil || recorded == nil {
				r.fixture.AcceptAll()

				continue
			}
			violations := make([]any, len(recorded))
			for i, v := range recorded {
				violations[i] = v
			}
			r.fixture.RefuseAll(violations)
		case "held_blobs":
			r.fixture.FailHeldBlobs = string(raw) == `"fail"`
		case "drop_blob":
			var id string
			_ = json.Unmarshal(raw, &id)
			r.prose.ReapIDs([]string{id})
		}
	}
}

func TestToolsAnswerTheTape(t *testing.T) {
	t.Parallel()
	inputs := parseInputs()
	for _, c := range loadRestCases(t) {
		t.Run(c.ID, func(t *testing.T) {
			t.Parallel()
			rig := newRig(t, c)
			for idx, step := range c.Steps {
				verb, args, ok := toolCall(inputs, step)
				if !ok {
					rig.apply(t, step)

					continue
				}
				got := rig.call(t, verb, args)
				if issues := diff(step.Response.Body, got, "result"); len(issues) > 0 {
					t.Errorf("step %d (%s): %s", idx, verb, strings.Join(issues, "\n  "))
				}
			}
		})
	}
}

// TestEveryFacetCallMayFail runs each recorded tool call with its n-th facet
// call failing, for every n it makes: a failed call is a refusal, never a
// panic, and every path a fault can take is walked.
func TestEveryFacetCallMayFail(t *testing.T) {
	t.Parallel()
	inputs := parseInputs()
	for _, tapeCase := range loadRestCases(t) {
		t.Run(tapeCase.ID, func(t *testing.T) {
			t.Parallel()
			for key, step := range tapeCase.Steps {
				verb, args, ok := toolCall(inputs, step)
				if !ok {
					continue
				}
				for count := 1; count <= maxSweep; count++ {
					rig := newRig(t, tapeCase)
					for _, prior := range tapeCase.Steps[:key] {
						if pv, pa, ok := toolCall(inputs, prior); ok {
							rig.call(t, pv, pa)
						} else {
							rig.apply(t, prior)
						}
					}
					rig.b.calls, rig.b.failAt = 0, count
					rig.call(t, verb, args)
					if rig.b.calls < count {
						break
					}
				}
			}
		})
	}
}
