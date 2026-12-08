package chaosdial

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/stellar-core-go/mcpclient"
)

func sha(value, dtype string) string {
	sum := sha256.Sum256([]byte(value + "\x1f" + dtype + "\x1f"))

	return hex.EncodeToString(sum[:])
}

func okCapture(v any) func(string, map[string]any) (mcpclient.Reply, error) { return structured(v) }

func captureDial(
	t *testing.T,
	answer func(string, map[string]any) (mcpclient.Reply, error),
) (*Live, *fakeDoor, *fakeDoor) {
	t.Helper()
	chaos := &fakeDoor{t: t, answer: answer}
	themis := &fakeDoor{t: t, answer: structured(map[string]any{admitted: true})}

	return liveOn(t, chaos, themis, true), chaos, themis
}

func TestDirectCapturePostsOneCaptureAndNeverTouchesThemis(t *testing.T) {
	t.Parallel()
	node := hex64("a")
	d, chaos, themis := captureDial(t, okCapture(map[string]any{
		"tx": 9, results2: []any{map[string]any{"op": createnode, "id": node}},
	}))
	out, err := d.Admit(bg(), []Op{OpCreate(testNote, "n")}, scope, nil)
	asserts.NoErr(t, err)
	if len(chaos.calls) != 1 || len(themis.calls) != 0 {
		t.Fatalf("chaos %d calls, themis %d", len(chaos.calls), len(themis.calls))
	}
	if chaos.calls[0].verb != "capture" {
		t.Errorf("verb = %s", chaos.calls[0].verb)
	}
	same(t, "body", chaos.calls[0].args, map[string]any{
		ops2:   []any{map[string]any{"op": createnode, label2: "n", kind2: testNote}},
		author: "calliope",
	})
	if !out.Admitted || len(out.Minted) != 1 || out.Minted[0] != node || len(out.Violations) != 0 || out.Tx == nil ||
		*out.Tx != 9 {
		t.Errorf("out = %+v", out)
	}
}

func TestDirectCaptureOnBehalfOf(t *testing.T) {
	t.Parallel()
	live, chaos, _ := captureDial(t, okCapture(map[string]any{"tx": 9, results2: []any{}}))
	rob := "spiffe://notusmi.com/human/robfischer1"
	ctx := WithAuthor(
		bg(),
		Author{AuthoredBy: testHumanRobfischer1, Subject: rob, Via: testStarCharon, JTI: "j", Verb: testWriteContainer},
	)
	_, err := live.Admit(ctx, []Op{OpCreate(testNote, "n")}, scope, nil)
	asserts.NoErr(t, err)
	_, err = live.Admit(bg(), []Op{OpCreate(testNote, "n")}, scope, nil)
	asserts.NoErr(t, err)
	if chaos.calls[0].args["on_behalf_of"] != rob {
		t.Errorf("verified author: %v", chaos.calls[0].args)
	}
	if _, has := chaos.calls[1].args["on_behalf_of"]; has {
		t.Errorf("no author, yet on_behalf_of rode: %v", chaos.calls[1].args)
	}
	session := "spiffe://notusmi.com/session/0b5c8f0e-1111-4222-8333-444455556666"
	_, err = live.Admit(WithCallerSubject(bg(), session), []Op{OpCreate(testNote, "n")}, scope, nil)
	asserts.NoErr(t, err)
	if chaos.calls[2].args["on_behalf_of"] != session {
		t.Errorf("verified session: %v", chaos.calls[2].args)
	}
}

func TestDirectCaptureScopeIsRequired(t *testing.T) {
	t.Parallel()
	d, chaos, _ := captureDial(t, okCapture(map[string]any{}))
	_, err := d.Admit(bg(), []Op{OpCreate(testNote, "n")}, "", nil)
	if CodeOf(err) != CodeBadResult || !strings.Contains(err.Error(), scope2) {
		t.Errorf("err = %v", err)
	}
	if len(chaos.calls) != 0 {
		t.Error("an empty scope sent something")
	}
}

func TestDirectCaptureExpectRidesOnlyWhenNonEmptyVerbatim(t *testing.T) {
	t.Parallel()
	live, chaos, _ := captureDial(t, okCapture(map[string]any{"tx": 1, results2: []any{}}))
	exp := []Expect{
		{S: hex64("a"), Predicate: testTreeContent, Held: []Held{HeldBlob("17")}},
		{S: hex64("a"), Predicate: testStatus, G: new(notes), Held: []Held{HeldLiteral("x")}},
	}
	for _, e := range [][]Expect{{}, nil, exp} {
		_, err := live.Admit(bg(), []Op{OpCreate(testNote, "n")}, scope, e)
		asserts.NoErr(t, err)
	}
	for i := range 2 {
		if _, has := chaos.calls[i].args["expect"]; has {
			t.Errorf("call %d carried expect", i)
		}
	}
	same(t, "expect", chaos.calls[2].args["expect"], asJSON(t, exp))
}

func TestDirectCaptureTwoIdenticalAdmitsAreTwoIdenticalCaptures(t *testing.T) {
	t.Parallel()
	d, chaos, _ := captureDial(t, okCapture(map[string]any{"tx": 1, results2: []any{}}))
	ops := []Op{OpCreate(testNote, "n"), OpAdd("n", "title", Literal("t"))}
	for range 2 {
		_, err := d.Admit(bg(), ops, scope, nil)
		asserts.NoErr(t, err)
	}
	same(t, "second capture", chaos.calls[1].args, chaos.calls[0].args)
}

func wireOps(t *testing.T, ops []Op, scopeName string) any {
	t.Helper()
	d, chaos, _ := captureDial(t, okCapture(map[string]any{"tx": 1, results2: []any{}}))
	_, err := d.Admit(bg(), ops, scopeName, nil)
	if err != nil {
		t.Fatalf("Admit: %v", err)
	}

	return chaos.calls[0].args[ops2]
}

func TestDirectCaptureOpsEqualWhatThemisToWireSends(t *testing.T) {
	t.Parallel()
	t.Run("createNode with label and literal edge", directOpsCreateNodeWithLabelAnd)
	t.Run("node edge", directOpsNodeEdge)
	t.Run("an empty label never names a mint", directOpsAnEmptyLabelNever)
	t.Run("typed literal", directOpsTypedLiteral)
	t.Run("removeEdge with a graph pin lands in that graph", directOpsRemoveEdgeWithAGraph)
	t.Run("blob edge crosses as {$blob}", directOpsBlobEdgeCrossesAs)
	t.Run("relabel is a dictionary op with no graph", directOpsRelabelIsADictionary)
}

func directOpsCreateNodeWithLabelAnd(t *testing.T) {
	t.Parallel()
	same(t, ops2, wireOps(t, []Op{OpCreate("Work", "the-card"), lit("the-card", testStatus, "done")}, testMoirae), []any{
		map[string]any{"op": createnode, label2: "the-card", kind2: "Work"},
		map[string]any{"op": testIntern, value2: "done"},
		map[string]any{"op": addedge, "s": map[string]any{testMint: float64(0)}, predicate2: testStatus, "o": sha(
			"done",
			"",
		), "g": testMoirae},
	})
}

func directOpsNodeEdge(t *testing.T) {
	t.Parallel()
	node := hex64("a")
	same(t, ops2, wireOps(t, []Op{
		OpCreate(testNote, "a"), OpCreate(testNote, "b"), OpCreate(testNote, "a"),
		OpAdd("a", testParent, Node("b")), OpAdd(node, testLink, Node("a")), OpAdd("unlabelled", testLink, Node(node)),
	}, testMoirae), []any{
		map[string]any{"op": createnode, label2: "a", kind2: testNote},
		map[string]any{"op": createnode, label2: "b", kind2: testNote},
		map[string]any{"op": createnode, label2: "a", kind2: testNote},
		map[string]any{
			"op":       addedge,
			"s":        map[string]any{testMint: float64(0)},
			predicate2: testParent,
			"o":        map[string]any{testMint: float64(1)},
			"g":        testMoirae,
		},
		map[string]any{
			"op":       addedge,
			"s":        node,
			predicate2: testLink,
			"o":        map[string]any{testMint: float64(0)},
			"g":        testMoirae,
		},
		map[string]any{"op": addedge, "s": "unlabelled", predicate2: testLink, "o": node, "g": testMoirae},
	})
}

func directOpsAnEmptyLabelNever(t *testing.T) {
	t.Parallel()
	node := hex64("a")
	same(t, ops2, wireOps(t, []Op{OpCreate(testNote, ""), OpAdd("", testLink, Node(node))}, testMoirae), []any{
		map[string]any{"op": createnode, label2: "", kind2: testNote},
		map[string]any{"op": addedge, "s": "", predicate2: testLink, "o": node, "g": testMoirae},
	})
}

func directOpsTypedLiteral(t *testing.T) {
	t.Parallel()
	node := hex64("a")
	micros := strconv.FormatInt(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).UnixMicro(), 10)
	same(t, ops2, wireOps(
		t,
		[]Op{OpAdd(node, "when", TypedLiteral("2026-01-02T03:04:05Z", testInstant))},
		testMoirae,
	), []any{
		map[string]any{"op": testIntern, value2: micros, dtype: testInstant},
		map[string]any{"op": addedge, "s": node, predicate2: "when", "o": sha(micros, testInstant), "g": testMoirae},
	})
}

func directOpsRemoveEdgeWithAGraph(t *testing.T) {
	t.Parallel()
	node := hex64("a")
	pin := hex64("b")
	same(t, ops2, wireOps(t, []Op{
		OpRemove(node, testStatus, Literal("old"), pin), OpRemove(node, testStatus, Node(hex64("c")), ""),
	}, testMoirae), []any{
		map[string]any{"op": testIntern, value2: "old"},
		map[string]any{"op": removeedge, "s": node, predicate2: testStatus, "o": sha("old", ""), "g": pin},
		map[string]any{"op": removeedge, "s": node, predicate2: testStatus, "o": hex64("c"), "g": testMoirae},
	})
}

func directOpsBlobEdgeCrossesAs(t *testing.T) {
	t.Parallel()
	node := hex64("a")
	same(t, ops2, wireOps(t, []Op{OpAdd(node, testTreeContent, Blob("9007199254740993"))}, notes), []any{
		map[string]any{
			"op":       addedge,
			"s":        node,
			predicate2: testTreeContent,
			"o":        map[string]any{"$blob": "9007199254740993"},
			"g":        notes,
		},
	})
}

func directOpsRelabelIsADictionary(t *testing.T) {
	t.Parallel()
	node := hex64("a")
	same(t, ops2, wireOps(t, []Op{{"op": "relabel", "id": node, label2: "new"}}, testMoirae), []any{
		map[string]any{"op": "relabel", "id": node, label2: "new"},
	})
}

func TestDirectCaptureFollowsThemisWhereLocalAdmitDoesNot(t *testing.T) {
	t.Parallel()
	node := hex64("a")
	issues := sha256.Sum256([]byte(issues2))
	issuesHex := hex.EncodeToString(issues[:])
	gOf := func(op Op, scopeName string) any {
		ops, _ := wireOps(t, []Op{op}, scopeName).([]any)

		return asserts.Map(t, ops[len(ops)-1])["g"]
	}
	pinned := OpAdd(node, "p", Node(node))
	pinned[graph2] = issuesHex
	if gOf(pinned, testMoirae) != issuesHex {
		t.Error("the issues graph pin on addEdge was not honoured")
	}
	upper := OpAdd(node, "p", Node(node))
	upper[graph2] = strings.ToUpper(issuesHex)
	if gOf(upper, "m") != issuesHex {
		t.Error("an issues pin is lower-cased")
	}
	other := OpAdd(node, "p", Node(node))
	other[graph2] = hex64("b")
	if gOf(other, "m") != "m" {
		t.Error("every other addEdge graph is ignored")
	}
	if got := gOf(OpRemove(node, "p", Node(node), issues2), "m"); got != issues2 {
		t.Errorf("a removeEdge pin by name rides whole, got %v", got)
	}
	authored := OpAdd(node, "p", Literal("x"))
	authored[author] = "human"
	same(t, "per-fact author rides the fact op only", wireOps(t, []Op{authored}, "m"), []any{
		map[string]any{"op": testIntern, value2: "x"},
		map[string]any{"op": addedge, "s": node, predicate2: "p", "o": sha("x", ""), "g": "m", author: "human"},
	})
	same(t, "createNode takes node_type before kind",
		wireOps(t, []Op{{"op": createnode, "node_type": "A", kind2: "B", label2: ""}}, "m"),
		[]any{map[string]any{"op": createnode, label2: "", kind2: "A"}})
}

func TestDirectCaptureNaivePolicy(t *testing.T) {
	t.Parallel()
	node := hex64("a")
	micros := strconv.FormatInt(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).UnixMicro(), 10)
	utc := OpAdd(node, "w", TypedLiteral("2026-01-02T03:04:05", testInstant))
	utc["naive"] = "utc"
	ops, _ := wireOps(t, []Op{utc}, "m").([]any)
	same(
		t,
		"naive utc reads an offset-less instant as UTC",
		ops[0],
		map[string]any{"op": testIntern, value2: micros, dtype: testInstant},
	)

	d, chaos, _ := captureDial(t, okCapture(map[string]any{}))
	_, err := d.Admit(bg(), []Op{OpAdd(node, "w", TypedLiteral("2026-01-02T03:04:05", testInstant))}, "m", nil)
	if CodeOf(err) != CodeBadResult || !strings.Contains(err.Error(), "direct capture:") || len(chaos.calls) != 0 {
		t.Errorf("refuse (the default) refuses an offset-less instant: %v", err)
	}
}

func TestDirectCaptureAcceptsTheLenientSpellings(t *testing.T) {
	t.Parallel()
	node := hex64("a")
	for text, micros := range map[string]string{
		"2026-10-17T18:11:45.188-0400":       "1792275105188000",
		"2026-10-17T18:11:45+04":             "1792246305000000",
		"2026-10-17T18:11:45.1234567891234Z": "1792260705123456",
	} {
		ops, _ := wireOps(t, []Op{OpAdd(node, "mtime", TypedLiteral(text, testInstant))}, "m").([]any)
		same(t, "interned "+text, ops[0], map[string]any{"op": testIntern, value2: micros, dtype: testInstant})
	}
	ops, _ := wireOps(t, []Op{OpAdd(node, "ctime", TypedLiteral("2026-10-17 18:11:45.5", testWallclock))}, "m").([]any)
	same(
		t,
		"a wallclock is interned canonical",
		ops[0],
		map[string]any{"op": testIntern, value2: test20261017t1811, dtype: testWallclock},
	)
}

func TestDirectCaptureRefusesWhatThemisRefuses(t *testing.T) {
	t.Parallel()
	node := hex64("a")
	naive := func(op Op, word string) Op {
		op["naive"] = word

		return op
	}
	cases := map[string]Op{
		"naive beside a non-instant": naive(lit(node, "w", "x"), "utc"),
		"naive that is no word":      naive(OpAdd(node, "w", TypedLiteral("2026-01-02T03:04:05", testInstant)), "mars"),
		"dtype beside a node": func() Op {
			o := OpAdd(node, "w", Node(node))
			o[dtype] = testInstant

			return o
		}(),
		"an edge with no object":         {"op": addedge, fromID2: node, predicate2: "p"},
		"an unknown op":                  {"op": "close_it", "id": node},
		"a literal with the unit byte":   OpAdd(node, "p", Literal("a\u001fb")),
		"an instant that is not a time":  OpAdd(node, "p", TypedLiteral(testNope, testInstant)),
		"a wallclock carrying an offset": OpAdd(node, "p", TypedLiteral("2026-01-02T03:04:05Z", testWallclock)),
	}
	for name, op := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, chaos, _ := captureDial(t, okCapture(map[string]any{}))
			_, err := d.Admit(bg(), []Op{op}, "m", nil)
			var e *Error
			if !errors.As(err, &e) || e.Code != CodeBadResult || !strings.HasPrefix(e.Msg, "direct capture: ") {
				t.Errorf("err = %v", err)
			}
			if len(chaos.calls) != 0 {
				t.Error("something was sent")
			}
		})
	}
}

func TestDirectCaptureDefiniteRefusalsAreViolations(t *testing.T) {
	t.Parallel()
	cases := []struct{ detail, check string }{
		{"cycle guard: depends_on would loop", "depends_on_cycle"},
		{"write permission denied for calliope", scope2},
		{"predicate not granted to caller", scope2},
		{"object guard: o is not a node", "spo"},
		{"subject guard: s is a tombstone", "spo"},
		{"cardinality guard: slot already holds one", "cardinality"},
		{"shape: status must match ^(open|done)$", "shape"},
		{"unknown node token zz", "existence"},
		{"no nodes row for s=" + hex64("a"), "existence"},
		{"something nobody classified", testCaptureRefused},
	}
	for _, client := range cases {
		d, _, themis := captureDial(t, refusedWith(testCaptureRefused, client.detail))
		out, err := d.Admit(bg(), []Op{OpCreate(testNote, "n")}, scope, nil)
		if err != nil {
			t.Fatalf("%q: %v", client.detail, err)
		}
		if out.Admitted || len(out.Minted) != 0 || len(out.Violations) != 1 || len(themis.calls) != 0 {
			t.Fatalf("%q: out = %+v", client.detail, out)
		}
		v, _ := out.Violations[0].(map[string]any)
		if v["check"] != client.check || !strings.Contains(asStr(v["detail"]), client.detail) {
			t.Errorf("%q: violation = %v, want check %s", client.detail, v, client.check)
		}
	}
}

func TestDirectCaptureOtherDefiniteCodes(t *testing.T) {
	t.Parallel()
	for code, check := range map[string]string{
		testBadArgs: testBadArgs, "unsigned_claim": "unsigned_claim", "on_behalf_of_refused": "on_behalf_of_refused",
		"policy_scope_refused": scope2, "write_permission_refused": scope2,
	} {
		d, _, _ := captureDial(t, refusedWith(code, "x"))
		out, err := d.Admit(bg(), []Op{OpCreate(testNote, "n")}, scope, nil)
		if err != nil || out.Admitted || len(out.Violations) != 1 {
			t.Fatalf("%s: %+v, %v", code, out, err)
		}
		if v, _ := out.Violations[0].(map[string]any); v["check"] != check {
			t.Errorf("%s: violation = %v, want check %s", code, v, check)
		}
	}
}

func TestDirectCaptureInDoubtIsAnErrorNeverARefusal(t *testing.T) {
	t.Parallel()
	cases := [][2]string{
		{"busy", "try later"},
		{"policy_unreadable", "x"},
		{"internal", "boom"},
		{testCaptureRefused, "gostore: commit: x"},
		{testCaptureRefused, "context deadline exceeded"},
		{"invalid_input", "a proxy said capture_refused earlier"},
	}
	for _, c := range cases {
		d, _, _ := captureDial(t, refusedWith(c[0], c[1]))
		out, err := d.Admit(bg(), []Op{OpCreate(testNote, "n")}, scope, nil)
		if CodeOf(err) != CodeWireError || out.Admitted {
			t.Errorf("%v: out = %+v, err = %v", c, out, err)
		}
	}
}

func TestDirectCaptureConflictIsThrownNotAViolation(t *testing.T) {
	t.Parallel()
	d, chaos, _ := captureDial(t, refusedWith("conflict", "slot held"))
	expect := []Expect{{S: hex64("a"), Predicate: "p", Held: []Held{}}}
	_, err := d.Admit(bg(), []Op{OpCreate(testNote, "n")}, scope, expect)
	wantErr(t, err, CodeConflict, "capture: conflict: slot held")
	if len(chaos.calls) != 1 {
		t.Errorf("calls = %d", len(chaos.calls))
	}
}

func TestDirectCaptureTransportFailureIsReturnedAsItself(t *testing.T) {
	t.Parallel()
	boom := errConnectEconnrefused1000
	d, _, _ := captureDial(t, func(string, map[string]any) (mcpclient.Reply, error) { return mcpclient.Reply{}, boom })
	out, err := d.Admit(bg(), []Op{OpCreate(testNote, "n")}, scope, nil)
	if !errors.Is(err, boom) || out.Admitted {
		t.Errorf("out = %+v, err = %v", out, err)
	}
}

func TestDirectCaptureNoSuchSubjectKeepsItsText(t *testing.T) {
	t.Parallel()
	node := hex64("a")
	text := "capture_refused: subject guard: no nodes row for s=" + node
	d, _, _ := captureDial(t, refusedWith(testCaptureRefused, text))
	out, err := d.Admit(bg(), []Op{lit(node, "p", "x")}, scope, nil)
	asserts.NoErr(t, err)
	got := string(asJSONBytes(out.Violations))
	if !strings.Contains(got, "no nodes row") || !strings.Contains(got, "s="+node) {
		t.Errorf("violations = %s", got)
	}
}

func TestDirectCaptureEmptyResultIsBadResult(t *testing.T) {
	t.Parallel()
	d, _, _ := captureDial(t, func(string, map[string]any) (mcpclient.Reply, error) {
		return mcpclient.Reply{Texts: []string{""}}, nil
	})
	_, err := d.Admit(bg(), []Op{OpCreate(testNote, "n")}, scope, nil)
	wantErr(t, err, CodeBadResult, "capture: empty result")
}

func TestDirectCaptureMinted(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		reply map[string]any
		want  []string
	}{
		{"createNode ids in order, edge echoes skipped, lower-cased", map[string]any{results2: []any{
			map[string]any{"op": testIntern, "id": hex64("c")},
			map[string]any{"op": createnode, "id": strings.ToUpper(hex64("a"))},
			map[string]any{"op": addedge, "id": hex64("d")},
			map[string]any{"op": createnode, "id": ""},
			map[string]any{"op": createnode, "id": hex64("b")},
		}}, []string{hex64("a"), hex64("b")}},
		{"an admit-shaped minted list is the fallback", map[string]any{minted2: []any{"m", 3}}, []string{"m", "3"}},
		{"nothing minted", map[string]any{"tx": 1}, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := mintedOf(asserts.Map(t, asJSON(t, c.reply)))
			same(t, minted2, got, c.want)
		})
	}
}

func TestDirectCaptureSuccessKeepsAdmitsShape(t *testing.T) {
	t.Parallel()
	d, _, _ := captureDial(t, okCapture(map[string]any{result2: map[string]any{"tx": 4, results2: []any{}}}))
	out, err := d.Admit(bg(), []Op{OpCreate(testNote, "n")}, scope, nil)
	if err != nil || !out.Admitted || out.Tx == nil || *out.Tx != 4 || len(out.Violations) != 0 || len(out.Minted) != 0 {
		t.Errorf("a {result} envelope: %+v, %v", out, err)
	}
}

const testTreeContent = "tree_content"

const testStatus = "status"

const testIntern = "intern"

const testMint = "$mint"

const testMoirae = "moirae"

const testParent = "parent"

const testLink = "link"

const test20261017t1811 = "2026-10-17T18:11:45.500000"

const testWallclock = "wallclock"

const testCaptureRefused = "capture_refused"

const testBadArgs = "bad_args"

var errConnectEconnrefused1000 = errors.New("connect ECONNREFUSED 10.0.0.1:8209")
