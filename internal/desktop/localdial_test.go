package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/stellar-core-go/mcpclient"
)

const (
	doneHash   = "2411a110d4381fb605941b4185150c7e4e6fb0cb73bacc8b048f02e623f9884b"
	moiraeHash = "585e0303b9dced9b8aadfba60bdf4c6726c16c7dfc2aa58617d8b629163279f9"
	zInstant   = "2026-10-17T22:11:45.188Z"
	eastern    = "2026-10-17T18:11:45.188000-04:00"
	micros     = "1792275105188000"
)

// door is a chaos door answering from a function and recording each call as
// the JSON the wire carries.
type door struct {
	t      *testing.T
	answer func(verb string, args map[string]any) (mcpclient.Reply, error)
	verbs  []string
	args   []map[string]any
}

func (d *door) CallReply(_ context.Context, verb string, args map[string]any) (mcpclient.Reply, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		d.t.Fatal(err)
	}
	var wire map[string]any
	err = json.Unmarshal(raw, &wire)
	if err != nil {
		d.t.Fatal(err)
	}
	d.verbs = append(d.verbs, verb)
	d.args = append(d.args, wire)

	return d.answer(verb, args)
}

func replying(v any) func(string, map[string]any) (mcpclient.Reply, error) {
	return func(string, map[string]any) (mcpclient.Reply, error) {
		raw, _ := json.Marshal(v)

		return mcpclient.Reply{Structured: raw}, nil
	}
}

func dialOver(t *testing.T, answer func(string, map[string]any) (mcpclient.Reply, error)) (*LocalDial, *door) {
	t.Helper()
	d := &door{t: t, answer: answer}

	return NewLocalDialOver(d, LocalAuthor), d
}

func wireOps(t *testing.T, ops []chaosdial.Op, scope string) []any {
	t.Helper()
	dial, door := dialOver(t, replying(map[string]any{"tx": 1, results: []any{}}))
	_, err := dial.Admit(bg(), ops, scope, nil)
	asserts.NoErr(t, err)

	return asserts.List(t, door.args[0][ops2])
}

func obj(kv ...any) map[string]any {
	out := map[string]any{}
	for i := 0; i < len(kv); i += 2 {
		out[fmt.Sprint(kv[i])] = kv[i+1]
	}

	return out
}

func lit(s string) chaosdial.Target { return chaosdial.Literal(s) }

func TestContentHashAndNameHashArePinnedToTheCourtsConstants(t *testing.T) {
	t.Parallel()
	got, err := ContentHash("done", "", "")
	if err != nil || got != doneHash {
		t.Fatalf("ContentHash(done) = %q, %v", got, err)
	}
	if got := chaosdial.ScopeHash("moirae"); got != moiraeHash {
		t.Fatalf("ScopeHash(moirae) = %q", got)
	}
}

func TestContentHashRefusesAScalarFieldCarryingTheUnitSeparator(t *testing.T) {
	t.Parallel()
	for _, args := range [][3]string{{"a\x1fb", "", ""}, {"a", "d\x1f", ""}, {"a", "", "l\x1f"}} {
		_, err := ContentHash(args[0], args[1], args[2])
		if chaosdial.CodeOf(err) != chaosdial.CodeBadResult || !strings.Contains(err.Error(), "0x1f") {
			t.Fatalf("ContentHash%q = %v", args, err)
		}
	}
}

func TestTheToWireBatchOfACreateALiteralEdgeAndANodeEdge(t *testing.T) {
	t.Parallel()
	got := wireOps(t, []chaosdial.Op{
		chaosdial.OpCreate("Work", "the-card"),
		chaosdial.OpAdd("the-card", "status", lit("done")),
		chaosdial.OpAdd("the-card", "parent", chaosdial.Node("aa11")),
	}, "moirae")
	want := []any{
		obj("op", "createNode", "label", "the-card", "kind", "Work"),
		obj("op", "intern", "value", "done"),
		obj("op", "addEdge", "s", obj("$mint", 0.0), "predicate", "status", "o", doneHash, "g", "moirae"),
		obj("op", "addEdge", "s", obj("$mint", 0.0), "predicate", "parent", "o", "aa11", "g", "moirae"),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ops = %v\nwant %v", got, want)
	}
}

func TestABlobTargetCrossesAsTheBlobObjectForm(t *testing.T) {
	t.Parallel()
	got := wireOps(
		t,
		[]chaosdial.Op{chaosdial.OpAdd(strings.Repeat("aa", 32), "tree_content", chaosdial.Blob("17"))},
		"notes",
	)
	if len(got) != 1 {
		t.Fatalf("ops = %v", got)
	}
	row := asserts.Map(t, got[0])
	if !reflect.DeepEqual(row["o"], obj("$blob", "17")) || row["g"] != "notes" || row["op"] != "addEdge" {
		t.Fatalf("row = %v", row)
	}
}

func TestAnUnboundScopeIsRefusedAsAPhantomGraph(t *testing.T) {
	t.Parallel()
	dial, d := dialOver(t, replying(nil))
	_, err := dial.Admit(bg(), []chaosdial.Op{chaosdial.OpCreate("Note", "x")}, "", nil)
	if chaosdial.CodeOf(err) != chaosdial.CodeBadResult || !strings.Contains(err.Error(), "scope") {
		t.Fatalf("err = %v", err)
	}
	if len(d.verbs) != 0 {
		t.Fatal("a refused batch reached the door")
	}
}

func TestAnAmbiguousEdgeTargetIsRefused(t *testing.T) {
	t.Parallel()
	dial, _ := dialOver(t, replying(nil))
	both := chaosdial.Target{ToLiteral: new("x"), ToBlob: new("1")}
	_, err := dial.Admit(bg(), []chaosdial.Op{chaosdial.OpAdd("a", "p", both)}, "notes", nil)
	if chaosdial.CodeOf(err) != chaosdial.CodeBadResult {
		t.Fatalf("err = %v", err)
	}
}

func TestTheFirstCreateWinsADuplicateLabel(t *testing.T) {
	t.Parallel()
	got := wireOps(t, []chaosdial.Op{
		chaosdial.OpCreate("Note", "twin"),
		chaosdial.OpCreate("Note", "twin"),
		chaosdial.OpAdd("twin", "parent", chaosdial.Node("bb22")),
	}, "notes")
	if row := asserts.Map(t, got[2]); !reflect.DeepEqual(row["s"], obj("$mint", 0.0)) {
		t.Fatalf("row = %v", row)
	}
}

func TestARemoveEdgePinsToItsRecordedGraph(t *testing.T) {
	t.Parallel()
	graph := strings.Repeat("cd", 32)
	got := wireOps(t, []chaosdial.Op{chaosdial.OpRemove("a", "p", lit("v"), graph)}, "notes")
	if row := asserts.Map(t, got[1]); row["op"] != "removeEdge" || row["g"] != graph {
		t.Fatalf("row = %v", row)
	}
}

func TestAnInstantInternsAsMicrosecondsAndHashesTheCanonicalForm(t *testing.T) {
	t.Parallel()
	got := wireOps(
		t,
		[]chaosdial.Op{chaosdial.OpAdd("aa11", "mtime", chaosdial.TypedLiteral(zInstant, "instant"))},
		"notes",
	)
	if !reflect.DeepEqual(got[0], obj("op", "intern", "value", micros, "dtype", "instant")) {
		t.Fatalf("intern = %v", got[0])
	}
	want, _ := ContentHash(micros, "instant", "")
	notWant, _ := ContentHash(zInstant, "", "")
	if o := asserts.Map(t, got[1])["o"]; o != want || o == notWant {
		t.Fatalf("o = %v, want %s", o, want)
	}
}

func TestTheSameInstantInTwoSpellingsIsOneScalar(t *testing.T) {
	t.Parallel()
	spell := func(literal string) any {
		return wireOps(
			t,
			[]chaosdial.Op{chaosdial.OpAdd("aa11", "mtime", chaosdial.TypedLiteral(literal, "instant"))},
			"notes",
		)[1]
	}
	if !reflect.DeepEqual(spell(zInstant), spell(eastern)) {
		t.Fatal("two spellings of one instant hashed apart")
	}
}

func TestAWallclockInternsCanonicalAndAnUntypedLiteralIsUnchanged(t *testing.T) {
	t.Parallel()
	typed := wireOps(
		t,
		[]chaosdial.Op{chaosdial.OpAdd("aa11", "ctime", chaosdial.TypedLiteral("2026-10-17T18:11:45.5", "wallclock"))},
		"notes",
	)
	if !reflect.DeepEqual(typed[0], obj("op", "intern", "value", "2026-10-17T18:11:45.500000", "dtype", "wallclock")) {
		t.Fatalf("intern = %v", typed[0])
	}
	plain := wireOps(t, []chaosdial.Op{chaosdial.OpAdd("aa11", "status", lit("done"))}, "notes")
	if !reflect.DeepEqual(plain[0], obj("op", "intern", "value", "done")) {
		t.Fatalf("intern = %v", plain[0])
	}
}

func TestADtypeItCannotCanonicaliseIsRefused(t *testing.T) {
	t.Parallel()
	dial, _ := dialOver(t, replying(nil))
	_, err := dial.Admit(
		bg(),
		[]chaosdial.Op{chaosdial.OpAdd("aa11", "mtime", chaosdial.TypedLiteral("soon", "instant"))},
		"notes",
		nil,
	)
	if chaosdial.CodeOf(err) != chaosdial.CodeBadResult {
		t.Fatalf("err = %v", err)
	}
}

func TestAdmitCapturesAsHumanAlwaysAdmittedWithNoViolations(t *testing.T) {
	t.Parallel()
	node := strings.Repeat("a", 64)
	dial, door := dialOver(
		t,
		replying(map[string]any{"tx": 4, results: []any{obj(
			"op",
			"createNode",
			"id",
			node,
		), obj("op", "addEdge", "id", "x")}}),
	)
	out, err := dial.Admit(bg(), []chaosdial.Op{chaosdial.OpCreate("Note", "n")}, "notes", nil)
	asserts.NoErr(t, err)
	if !out.Admitted || !reflect.DeepEqual(out.Minted, []string{node}) || len(out.Violations) != 0 || out.Tx == nil ||
		*out.Tx != 4 {
		t.Fatalf("out = %+v", out)
	}
	if door.verbs[0] != "capture" || door.args[0]["author"] != "human" {
		t.Fatalf("call = %s %v", door.verbs[0], door.args[0])
	}
	if _, has := door.args[0]["expect"]; has {
		t.Fatal("an expectation rode a batch that named none")
	}
}

func TestAdmitCarriesItsExpectations(t *testing.T) {
	t.Parallel()
	dial, door := dialOver(t, replying(map[string]any{results: []any{}}))
	expect := []chaosdial.Expect{chaosdial.ExpectHeldBlob(strings.Repeat("a", 64), "tree_content", "7")}
	out, err := dial.Admit(bg(), []chaosdial.Op{chaosdial.OpCreate("Note", "n")}, "notes", expect)
	if err != nil || out.Tx != nil {
		t.Fatalf("out = %+v, %v", out, err)
	}
	if got, ok := door.args[0]["expect"].([]any); !ok || len(got) != 1 {
		t.Fatalf("expect = %v", door.args[0]["expect"])
	}
}

func TestAdmitReadsTheResultEnvelopeAndTheTextForm(t *testing.T) {
	t.Parallel()
	node := strings.Repeat("b", 64)
	body := map[string]any{"tx": 2, results: []any{obj("op", "createNode", "id", node)}}
	for name, reply := range map[string]mcpclient.Reply{
		"enveloped": {Structured: mustJSON(map[string]any{"result": body})},
		text2:       {Texts: []string{string(mustJSON(body))}},
	} {
		dial, _ := dialOver(t, func(string, map[string]any) (mcpclient.Reply, error) { return reply, nil })
		out, err := dial.Admit(bg(), []chaosdial.Op{chaosdial.OpCreate("Note", "n")}, "notes", nil)
		if err != nil || !reflect.DeepEqual(out.Minted, []string{node}) {
			t.Fatalf("%s: %+v, %v", name, out, err)
		}
	}
}

func mustJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}

	return raw
}

func TestAnEmptyOrUnreadableCaptureResultIsABadResult(t *testing.T) {
	t.Parallel()
	for name, reply := range map[string]mcpclient.Reply{
		"nothing":   {},
		"null":      {Structured: json.RawMessage("null")},
		"scalar":    {Texts: []string{"7"}},
		"empty":     {Texts: []string{""}},
		"enveloped": {Structured: mustJSON(map[string]any{"result": "no"})},
	} {
		dial, _ := dialOver(t, func(string, map[string]any) (mcpclient.Reply, error) { return reply, nil })
		_, err := dial.Admit(bg(), []chaosdial.Op{chaosdial.OpCreate("Note", "n")}, "notes", nil)
		if chaosdial.CodeOf(err) != chaosdial.CodeBadResult {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	dial, _ := dialOver(t, func(string, map[string]any) (mcpclient.Reply, error) {
		return mcpclient.Reply{Texts: []string{"{not json"}}, nil
	})
	_, err := dial.Admit(bg(), []chaosdial.Op{chaosdial.OpCreate("Note", "n")}, "notes", nil)
	if err == nil {
		t.Fatal("a body that is not JSON was admitted")
	}
}

func TestARefusedCaptureIsAWireErrorAndAConflictKeepsItsCode(t *testing.T) {
	t.Parallel()
	refusal := func(code, detail string) func(string, map[string]any) (mcpclient.Reply, error) {
		return func(verb string, _ map[string]any) (mcpclient.Reply, error) {
			return mcpclient.Reply{}, &mcpclient.ToolError{Verb: verb, Text: code + ": " + detail, Code: code, Detail: detail}
		}
	}
	dial, _ := dialOver(t, refusal("conflict", "slot moved"))
	_, err := dial.Admit(bg(), []chaosdial.Op{chaosdial.OpCreate("Note", "n")}, "notes", nil)
	if !chaosdial.IsConflict(err) || err.Error() != "local capture: conflict: slot moved" {
		t.Fatalf("err = %v", err)
	}
	dial, _ = dialOver(t, refusal("capture_refused", "object guard"))
	_, err = dial.Admit(bg(), []chaosdial.Op{chaosdial.OpCreate("Note", "n")}, "notes", nil)
	if chaosdial.CodeOf(err) != chaosdial.CodeWireError || !strings.Contains(err.Error(), "local capture: ") {
		t.Fatalf("err = %v", err)
	}
	boom := errConnectionRefused
	dial, _ = dialOver(t, func(string, map[string]any) (mcpclient.Reply, error) { return mcpclient.Reply{}, boom })
	_, err = dial.Admit(bg(), []chaosdial.Op{chaosdial.OpCreate("Note", "n")}, "notes", nil)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestThePlacedReadsRideTheSameLoopbackDoor(t *testing.T) {
	t.Parallel()
	node, graph := strings.Repeat("aa", 32), strings.Repeat("cc", 32)
	dial, door := dialOver(t, loopbackPlaced(node, graph))
	edges, err := dial.PlacedEdges(bg(), node)
	if err != nil || len(edges) != 1 || edges[0].Subject != node || edges[0].Predicate != "p" || edges[0].IsNode ||
		edges[0].Graph != graph {
		t.Fatalf("placed = %+v, %v", edges, err)
	}
	if !reflect.DeepEqual(door.verbs, []string{"materialize_edges"}) {
		t.Fatalf("verbs = %v", door.verbs)
	}
}

func TestTheReferrersRideTheSameLoopbackDoor(t *testing.T) {
	t.Parallel()
	node, graph := strings.Repeat("aa", 32), strings.Repeat("cc", 32)
	dial, door := dialOver(t, loopbackPlaced(node, graph))
	refs, err := dial.Referrers(bg(), node)
	if err != nil || len(refs) != 1 {
		t.Fatalf("referrers = %+v, %v", refs, err)
	}
	if !reflect.DeepEqual(door.verbs, []string{"quads_to"}) {
		t.Fatalf("verbs = %v", door.verbs)
	}
}

func loopbackPlaced(node, graph string) func(verb string, _ map[string]any) (mcpclient.Reply, error) {
	return func(verb string, _ map[string]any) (mcpclient.Reply, error) {
		if verb == "materialize_edges" {
			return mcpclient.Reply{Structured: mustJSON(map[string]any{"edges": []any{obj(
				"predicate",
				"p",
				"value",
				"v",
				"graph",
				graph,
			)}})}, nil
		}

		return mcpclient.Reply{Structured: mustJSON([]any{obj(
			"s",
			strings.Repeat("bb", 32),
			"predicate",
			"q",
			"o",
			node,
			"o_domain",
			"node",
			"g",
			graph,
		)})}, nil
	}
}

func TestADialOverAURLBuildsWithoutDialling(t *testing.T) {
	t.Parallel()
	dial := NewLocalDial("http://127.0.0.1:1")
	if dial == nil || dial.author != LocalAuthor {
		t.Fatalf("dial = %+v", dial)
	}
}

var errConnectionRefused = errors.New("connection refused")
