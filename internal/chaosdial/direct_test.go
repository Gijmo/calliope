package chaosdial

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"git.notusmi.com/rob/stellar-core-go/mcpclient"
)

func sha(value, dtype string) string {
	sum := sha256.Sum256([]byte(value + "\x1f" + dtype + "\x1f"))
	return hex.EncodeToString(sum[:])
}

func okCapture(v any) func(string, map[string]any) (mcpclient.Reply, error) { return structured(v) }

func captureDial(t *testing.T, answer func(string, map[string]any) (mcpclient.Reply, error)) (*Live, *fakeDoor, *fakeDoor) {
	t.Helper()
	chaos := &fakeDoor{t: t, answer: answer}
	themis := &fakeDoor{t: t, answer: structured(map[string]any{"admitted": true})}
	return liveOn(t, chaos, themis, true), chaos, themis
}

func TestDirectCapturePostsOneCaptureAndNeverTouchesThemis(t *testing.T) {
	node := hex64("a")
	d, chaos, themis := captureDial(t, okCapture(map[string]any{
		"tx": 9, "results": []any{map[string]any{"op": "createNode", "id": node}},
	}))
	out, err := d.Admit(bg, []Op{OpCreate("Note", "n")}, scope, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(chaos.calls) != 1 || len(themis.calls) != 0 {
		t.Fatalf("chaos %d calls, themis %d", len(chaos.calls), len(themis.calls))
	}
	if chaos.calls[0].verb != "capture" {
		t.Errorf("verb = %s", chaos.calls[0].verb)
	}
	same(t, "body", chaos.calls[0].args, map[string]any{
		"ops":    []any{map[string]any{"op": "createNode", "label": "n", "kind": "Note"}},
		"author": "calliope",
	})
	if !out.Admitted || len(out.Minted) != 1 || out.Minted[0] != node || len(out.Violations) != 0 || out.Tx == nil || *out.Tx != 9 {
		t.Errorf("out = %+v", out)
	}
}

func TestDirectCaptureOnBehalfOf(t *testing.T) {
	d, chaos, _ := captureDial(t, okCapture(map[string]any{"tx": 9, "results": []any{}}))
	rob := "spiffe://notusmi.com/human/robfischer1"
	ctx := WithAuthor(bg, Author{AuthoredBy: "human/robfischer1", Subject: rob, Via: "star/charon", JTI: "j", Verb: "write_container"})
	if _, err := d.Admit(ctx, []Op{OpCreate("Note", "n")}, scope, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Admit(bg, []Op{OpCreate("Note", "n")}, scope, nil); err != nil {
		t.Fatal(err)
	}
	if chaos.calls[0].args["on_behalf_of"] != rob {
		t.Errorf("verified author: %v", chaos.calls[0].args)
	}
	if _, has := chaos.calls[1].args["on_behalf_of"]; has {
		t.Errorf("no author, yet on_behalf_of rode: %v", chaos.calls[1].args)
	}
	session := "spiffe://notusmi.com/session/0b5c8f0e-1111-4222-8333-444455556666"
	if _, err := d.Admit(WithCallerSubject(bg, session), []Op{OpCreate("Note", "n")}, scope, nil); err != nil {
		t.Fatal(err)
	}
	if chaos.calls[2].args["on_behalf_of"] != session {
		t.Errorf("verified session: %v", chaos.calls[2].args)
	}
}

func TestDirectCaptureScopeIsRequired(t *testing.T) {
	d, chaos, _ := captureDial(t, okCapture(map[string]any{}))
	_, err := d.Admit(bg, []Op{OpCreate("Note", "n")}, "", nil)
	if CodeOf(err) != CodeBadResult || !strings.Contains(err.Error(), "scope") {
		t.Errorf("err = %v", err)
	}
	if len(chaos.calls) != 0 {
		t.Error("an empty scope sent something")
	}
}

func TestDirectCaptureExpectRidesOnlyWhenNonEmptyVerbatim(t *testing.T) {
	d, chaos, _ := captureDial(t, okCapture(map[string]any{"tx": 1, "results": []any{}}))
	exp := []Expect{
		{S: hex64("a"), Predicate: "tree_content", Held: []Held{HeldBlob("17")}},
		{S: hex64("a"), Predicate: "status", G: ptr("notes"), Held: []Held{HeldLiteral("x")}},
	}
	for _, e := range [][]Expect{{}, nil, exp} {
		if _, err := d.Admit(bg, []Op{OpCreate("Note", "n")}, scope, e); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		if _, has := chaos.calls[i].args["expect"]; has {
			t.Errorf("call %d carried expect", i)
		}
	}
	same(t, "expect", chaos.calls[2].args["expect"], asJSON(t, exp))
}

func TestDirectCaptureTwoIdenticalAdmitsAreTwoIdenticalCaptures(t *testing.T) {
	d, chaos, _ := captureDial(t, okCapture(map[string]any{"tx": 1, "results": []any{}}))
	ops := []Op{OpCreate("Note", "n"), OpAdd("n", "title", Literal("t"))}
	for range 2 {
		if _, err := d.Admit(bg, ops, scope, nil); err != nil {
			t.Fatal(err)
		}
	}
	same(t, "second capture", chaos.calls[1].args, chaos.calls[0].args)
}

func wireOps(t *testing.T, ops []Op, scopeName string) any {
	t.Helper()
	d, chaos, _ := captureDial(t, okCapture(map[string]any{"tx": 1, "results": []any{}}))
	if _, err := d.Admit(bg, ops, scopeName, nil); err != nil {
		t.Fatalf("Admit: %v", err)
	}
	return chaos.calls[0].args["ops"]
}

func TestDirectCaptureOpsEqualWhatThemisToWireSends(t *testing.T) {
	node := hex64("a")
	t.Run("createNode with label and literal edge", func(t *testing.T) {
		same(t, "ops", wireOps(t, []Op{OpCreate("Work", "the-card"), lit("the-card", "status", "done")}, "moirae"), []any{
			map[string]any{"op": "createNode", "label": "the-card", "kind": "Work"},
			map[string]any{"op": "intern", "value": "done"},
			map[string]any{"op": "addEdge", "s": map[string]any{"$mint": float64(0)}, "predicate": "status", "o": sha("done", ""), "g": "moirae"},
		})
	})
	t.Run("node edge", func(t *testing.T) {
		same(t, "ops", wireOps(t, []Op{
			OpCreate("Note", "a"), OpCreate("Note", "b"), OpCreate("Note", "a"),
			OpAdd("a", "parent", Node("b")), OpAdd(node, "link", Node("a")), OpAdd("unlabelled", "link", Node(node)),
		}, "moirae"), []any{
			map[string]any{"op": "createNode", "label": "a", "kind": "Note"},
			map[string]any{"op": "createNode", "label": "b", "kind": "Note"},
			map[string]any{"op": "createNode", "label": "a", "kind": "Note"},
			map[string]any{"op": "addEdge", "s": map[string]any{"$mint": float64(0)}, "predicate": "parent", "o": map[string]any{"$mint": float64(1)}, "g": "moirae"},
			map[string]any{"op": "addEdge", "s": node, "predicate": "link", "o": map[string]any{"$mint": float64(0)}, "g": "moirae"},
			map[string]any{"op": "addEdge", "s": "unlabelled", "predicate": "link", "o": node, "g": "moirae"},
		})
	})
	t.Run("an empty label never names a mint", func(t *testing.T) {
		same(t, "ops", wireOps(t, []Op{OpCreate("Note", ""), OpAdd("", "link", Node(node))}, "moirae"), []any{
			map[string]any{"op": "createNode", "label": "", "kind": "Note"},
			map[string]any{"op": "addEdge", "s": "", "predicate": "link", "o": node, "g": "moirae"},
		})
	})
	t.Run("typed literal", func(t *testing.T) {
		micros := strconv.FormatInt(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).UnixMicro(), 10)
		same(t, "ops", wireOps(t, []Op{OpAdd(node, "when", TypedLiteral("2026-01-02T03:04:05Z", "instant"))}, "moirae"), []any{
			map[string]any{"op": "intern", "value": micros, "dtype": "instant"},
			map[string]any{"op": "addEdge", "s": node, "predicate": "when", "o": sha(micros, "instant"), "g": "moirae"},
		})
	})
	t.Run("removeEdge with a graph pin lands in that graph", func(t *testing.T) {
		pin := hex64("b")
		same(t, "ops", wireOps(t, []Op{
			OpRemove(node, "status", Literal("old"), pin), OpRemove(node, "status", Node(hex64("c")), ""),
		}, "moirae"), []any{
			map[string]any{"op": "intern", "value": "old"},
			map[string]any{"op": "removeEdge", "s": node, "predicate": "status", "o": sha("old", ""), "g": pin},
			map[string]any{"op": "removeEdge", "s": node, "predicate": "status", "o": hex64("c"), "g": "moirae"},
		})
	})
	t.Run("blob edge crosses as {$blob}", func(t *testing.T) {
		same(t, "ops", wireOps(t, []Op{OpAdd(node, "tree_content", Blob("9007199254740993"))}, "notes"), []any{
			map[string]any{"op": "addEdge", "s": node, "predicate": "tree_content", "o": map[string]any{"$blob": "9007199254740993"}, "g": "notes"},
		})
	})
	t.Run("relabel is a dictionary op with no graph", func(t *testing.T) {
		same(t, "ops", wireOps(t, []Op{{"op": "relabel", "id": node, "label": "new"}}, "moirae"), []any{
			map[string]any{"op": "relabel", "id": node, "label": "new"},
		})
	})
}

func TestDirectCaptureFollowsThemisWhereLocalAdmitDoesNot(t *testing.T) {
	node := hex64("a")
	issues := sha256.Sum256([]byte("issues"))
	issuesHex := hex.EncodeToString(issues[:])
	gOf := func(op Op, scopeName string) any {
		ops, _ := wireOps(t, []Op{op}, scopeName).([]any)
		return ops[len(ops)-1].(map[string]any)["g"]
	}
	pinned := OpAdd(node, "p", Node(node))
	pinned["graph"] = issuesHex
	if gOf(pinned, "moirae") != issuesHex {
		t.Error("the issues graph pin on addEdge was not honoured")
	}
	upper := OpAdd(node, "p", Node(node))
	upper["graph"] = strings.ToUpper(issuesHex)
	if gOf(upper, "m") != issuesHex {
		t.Error("an issues pin is lower-cased")
	}
	other := OpAdd(node, "p", Node(node))
	other["graph"] = hex64("b")
	if gOf(other, "m") != "m" {
		t.Error("every other addEdge graph is ignored")
	}
	if got := gOf(OpRemove(node, "p", Node(node), "issues"), "m"); got != "issues" {
		t.Errorf("a removeEdge pin by name rides whole, got %v", got)
	}
	authored := OpAdd(node, "p", Literal("x"))
	authored["author"] = "human"
	same(t, "per-fact author rides the fact op only", wireOps(t, []Op{authored}, "m"), []any{
		map[string]any{"op": "intern", "value": "x"},
		map[string]any{"op": "addEdge", "s": node, "predicate": "p", "o": sha("x", ""), "g": "m", "author": "human"},
	})
	same(t, "createNode takes node_type before kind",
		wireOps(t, []Op{{"op": "createNode", "node_type": "A", "kind": "B", "label": ""}}, "m"),
		[]any{map[string]any{"op": "createNode", "label": "", "kind": "A"}})
}

func TestDirectCaptureNaivePolicy(t *testing.T) {
	node := hex64("a")
	micros := strconv.FormatInt(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).UnixMicro(), 10)
	utc := OpAdd(node, "w", TypedLiteral("2026-01-02T03:04:05", "instant"))
	utc["naive"] = "utc"
	ops, _ := wireOps(t, []Op{utc}, "m").([]any)
	same(t, "naive utc reads an offset-less instant as UTC", ops[0], map[string]any{"op": "intern", "value": micros, "dtype": "instant"})

	d, chaos, _ := captureDial(t, okCapture(map[string]any{}))
	_, err := d.Admit(bg, []Op{OpAdd(node, "w", TypedLiteral("2026-01-02T03:04:05", "instant"))}, "m", nil)
	if CodeOf(err) != CodeBadResult || !strings.Contains(err.Error(), "direct capture:") || len(chaos.calls) != 0 {
		t.Errorf("refuse (the default) refuses an offset-less instant: %v", err)
	}
}

func TestDirectCaptureAcceptsTheLenientSpellings(t *testing.T) {
	node := hex64("a")
	for text, micros := range map[string]string{
		"2026-10-17T18:11:45.188-0400":       "1792275105188000",
		"2026-10-17T18:11:45+04":             "1792246305000000",
		"2026-10-17T18:11:45.1234567891234Z": "1792260705123456",
	} {
		ops, _ := wireOps(t, []Op{OpAdd(node, "mtime", TypedLiteral(text, "instant"))}, "m").([]any)
		same(t, "interned "+text, ops[0], map[string]any{"op": "intern", "value": micros, "dtype": "instant"})
	}
	ops, _ := wireOps(t, []Op{OpAdd(node, "ctime", TypedLiteral("2026-10-17 18:11:45.5", "wallclock"))}, "m").([]any)
	same(t, "a wallclock is interned canonical", ops[0], map[string]any{"op": "intern", "value": "2026-10-17T18:11:45.500000", "dtype": "wallclock"})
}

func TestDirectCaptureRefusesWhatThemisRefuses(t *testing.T) {
	node := hex64("a")
	naive := func(op Op, word string) Op { op["naive"] = word; return op }
	cases := map[string]Op{
		"naive beside a non-instant":     naive(lit(node, "w", "x"), "utc"),
		"naive that is no word":          naive(OpAdd(node, "w", TypedLiteral("2026-01-02T03:04:05", "instant")), "mars"),
		"dtype beside a node":            func() Op { o := OpAdd(node, "w", Node(node)); o["dtype"] = "instant"; return o }(),
		"an edge with no object":         {"op": "addEdge", "from_id": node, "predicate": "p"},
		"an unknown op":                  {"op": "close_it", "id": node},
		"a literal with the unit byte":   OpAdd(node, "p", Literal("a\u001fb")),
		"an instant that is not a time":  OpAdd(node, "p", TypedLiteral("nope", "instant")),
		"a wallclock carrying an offset": OpAdd(node, "p", TypedLiteral("2026-01-02T03:04:05Z", "wallclock")),
	}
	for name, op := range cases {
		t.Run(name, func(t *testing.T) {
			d, chaos, _ := captureDial(t, okCapture(map[string]any{}))
			_, err := d.Admit(bg, []Op{op}, "m", nil)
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
	cases := []struct{ detail, check string }{
		{"cycle guard: depends_on would loop", "depends_on_cycle"},
		{"write permission denied for calliope", "scope"},
		{"predicate not granted to caller", "scope"},
		{"object guard: o is not a node", "spo"},
		{"subject guard: s is a tombstone", "spo"},
		{"cardinality guard: slot already holds one", "cardinality"},
		{"shape: status must match ^(open|done)$", "shape"},
		{"unknown node token zz", "existence"},
		{"no nodes row for s=" + hex64("a"), "existence"},
		{"something nobody classified", "capture_refused"},
	}
	for _, c := range cases {
		d, _, themis := captureDial(t, refusedWith("capture_refused", c.detail))
		out, err := d.Admit(bg, []Op{OpCreate("Note", "n")}, scope, nil)
		if err != nil {
			t.Fatalf("%q: %v", c.detail, err)
		}
		if out.Admitted || len(out.Minted) != 0 || len(out.Violations) != 1 || len(themis.calls) != 0 {
			t.Fatalf("%q: out = %+v", c.detail, out)
		}
		v, _ := out.Violations[0].(map[string]any)
		if v["check"] != c.check || !strings.Contains(asStr(v["detail"]), c.detail) {
			t.Errorf("%q: violation = %v, want check %s", c.detail, v, c.check)
		}
	}
}

func TestDirectCaptureOtherDefiniteCodes(t *testing.T) {
	for code, check := range map[string]string{
		"bad_args": "bad_args", "unsigned_claim": "unsigned_claim", "on_behalf_of_refused": "on_behalf_of_refused",
		"policy_scope_refused": "scope", "write_permission_refused": "scope",
	} {
		d, _, _ := captureDial(t, refusedWith(code, "x"))
		out, err := d.Admit(bg, []Op{OpCreate("Note", "n")}, scope, nil)
		if err != nil || out.Admitted || len(out.Violations) != 1 {
			t.Fatalf("%s: %+v, %v", code, out, err)
		}
		if v, _ := out.Violations[0].(map[string]any); v["check"] != check {
			t.Errorf("%s: violation = %v, want check %s", code, v, check)
		}
	}
}

func TestDirectCaptureInDoubtIsAnErrorNeverARefusal(t *testing.T) {
	cases := [][2]string{
		{"busy", "try later"},
		{"policy_unreadable", "x"},
		{"internal", "boom"},
		{"capture_refused", "gostore: commit: x"},
		{"capture_refused", "context deadline exceeded"},
		{"invalid_input", "a proxy said capture_refused earlier"},
	}
	for _, c := range cases {
		d, _, _ := captureDial(t, refusedWith(c[0], c[1]))
		out, err := d.Admit(bg, []Op{OpCreate("Note", "n")}, scope, nil)
		if CodeOf(err) != CodeWireError || out.Admitted {
			t.Errorf("%v: out = %+v, err = %v", c, out, err)
		}
	}
}

func TestDirectCaptureConflictIsThrownNotAViolation(t *testing.T) {
	d, chaos, _ := captureDial(t, refusedWith("conflict", "slot held"))
	_, err := d.Admit(bg, []Op{OpCreate("Note", "n")}, scope, []Expect{{S: hex64("a"), Predicate: "p", Held: []Held{}}})
	wantErr(t, err, CodeConflict, "capture: conflict: slot held")
	if len(chaos.calls) != 1 {
		t.Errorf("calls = %d", len(chaos.calls))
	}
}

func TestDirectCaptureTransportFailureIsReturnedAsItself(t *testing.T) {
	boom := errors.New("connect ECONNREFUSED 10.0.0.1:8209")
	d, _, _ := captureDial(t, func(string, map[string]any) (mcpclient.Reply, error) { return mcpclient.Reply{}, boom })
	out, err := d.Admit(bg, []Op{OpCreate("Note", "n")}, scope, nil)
	if !errors.Is(err, boom) || out.Admitted {
		t.Errorf("out = %+v, err = %v", out, err)
	}
}

func TestDirectCaptureNoSuchSubjectKeepsItsText(t *testing.T) {
	node := hex64("a")
	text := "capture_refused: subject guard: no nodes row for s=" + node
	d, _, _ := captureDial(t, refusedWith("capture_refused", text))
	out, err := d.Admit(bg, []Op{lit(node, "p", "x")}, scope, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := string(asJSONBytes(out.Violations))
	if !strings.Contains(got, "no nodes row") || !strings.Contains(got, "s="+node) {
		t.Errorf("violations = %s", got)
	}
}

func TestDirectCaptureEmptyResultIsBadResult(t *testing.T) {
	d, _, _ := captureDial(t, func(string, map[string]any) (mcpclient.Reply, error) {
		return mcpclient.Reply{Texts: []string{""}}, nil
	})
	_, err := d.Admit(bg, []Op{OpCreate("Note", "n")}, scope, nil)
	wantErr(t, err, CodeBadResult, "capture: empty result")
}

func TestDirectCaptureMinted(t *testing.T) {
	cases := []struct {
		name  string
		reply map[string]any
		want  []string
	}{
		{"createNode ids in order, edge echoes skipped, lower-cased", map[string]any{"results": []any{
			map[string]any{"op": "intern", "id": hex64("c")},
			map[string]any{"op": "createNode", "id": strings.ToUpper(hex64("a"))},
			map[string]any{"op": "addEdge", "id": hex64("d")},
			map[string]any{"op": "createNode", "id": ""},
			map[string]any{"op": "createNode", "id": hex64("b")},
		}}, []string{hex64("a"), hex64("b")}},
		{"an admit-shaped minted list is the fallback", map[string]any{"minted": []any{"m", 3}}, []string{"m", "3"}},
		{"nothing minted", map[string]any{"tx": 1}, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := mintedOf(asJSON(t, c.reply).(map[string]any))
			same(t, "minted", got, c.want)
		})
	}
}

func TestDirectCaptureSuccessKeepsAdmitsShape(t *testing.T) {
	d, _, _ := captureDial(t, okCapture(map[string]any{"result": map[string]any{"tx": 4, "results": []any{}}}))
	out, err := d.Admit(bg, []Op{OpCreate("Note", "n")}, scope, nil)
	if err != nil || !out.Admitted || out.Tx == nil || *out.Tx != 4 || len(out.Violations) != 0 || len(out.Minted) != 0 {
		t.Errorf("a {result} envelope: %+v, %v", out, err)
	}
}
