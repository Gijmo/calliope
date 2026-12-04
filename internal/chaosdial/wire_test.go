package chaosdial

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
)

func TestOpConstructors(t *testing.T) {
	same(t, "OpCreate", asJSON(t, OpCreate("Note", "My Title")),
		map[string]any{"op": "createNode", "kind": "Note", "label": "My Title"})
	same(t, "OpCreate default label", asJSON(t, OpCreate("Note", "")),
		map[string]any{"op": "createNode", "kind": "Note", "label": ""})
	same(t, "literal edge", asJSON(t, OpAdd("aa", "hasName", Literal("x"))),
		map[string]any{"op": "addEdge", "from_id": "aa", "predicate": "hasName", "to_literal": "x", "to_node": nil})
	same(t, "node edge", asJSON(t, OpAdd("aa", "parent", Node("bb"))),
		map[string]any{"op": "addEdge", "from_id": "aa", "predicate": "parent", "to_literal": nil, "to_node": "bb"})
	same(t, "blob edge", asJSON(t, OpAdd("a", "p", Blob("7"))),
		map[string]any{"op": "addEdge", "from_id": "a", "predicate": "p", "to_literal": nil, "to_node": nil, "to_blob": "7"})
	same(t, "typed edge", asJSON(t, OpAdd("a", "p", TypedLiteral("v", "instant"))),
		map[string]any{"op": "addEdge", "from_id": "a", "predicate": "p", "to_literal": "v", "to_node": nil, "dtype": "instant"})
}

func TestOpRemoveCarriesTheGraphPinOnlyWhenGiven(t *testing.T) {
	same(t, "unpinned", asJSON(t, OpRemove("a", "p", Node("n"), "")),
		map[string]any{"op": "removeEdge", "from_id": "a", "predicate": "p", "to_literal": nil, "to_node": "n"})
	pinned := OpRemove("a", "p", Literal("v"), hex64("c"))
	same(t, "pinned", asJSON(t, pinned),
		map[string]any{"op": "removeEdge", "from_id": "a", "predicate": "p", "to_literal": "v", "to_node": nil, "graph": hex64("c")})
	if _, has := OpRemove("a", "p", Literal("v"), "")["graph"]; has {
		t.Error("an unpinned removal carries a graph key")
	}
}

func TestExpectJSON(t *testing.T) {
	g := "notes"
	raw, err := json.Marshal([]Expect{
		ExpectHeldBlob("s", "tree_content", "17"),
		{S: "s", Predicate: "status", G: &g, Held: []Held{HeldLiteral("x"), HeldNode("n")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"s":"s","predicate":"tree_content","held":[{"$blob":"17"}]},` +
		`{"s":"s","predicate":"status","g":"notes","held":[{"literal":"x"},{"node":"n"}]}]`
	if string(raw) != want {
		t.Errorf("expect JSON = %s, want %s", raw, want)
	}
}

func TestErrorDefaults(t *testing.T) {
	e := newError(CodeWireError, "x")
	if e.Code != "wire_error" || len(e.Violations) != 0 || e.Error() != "x" {
		t.Errorf("newError = %+v", e)
	}
	if CodeOf(e) != CodeWireError || CodeOf(nil) != "" || IsConflict(e) || !IsConflict(newError(CodeConflict, "c")) {
		t.Error("CodeOf and IsConflict misread an error")
	}
}

func TestScopeHashIsSHA256OfTheName(t *testing.T) {
	sum := sha256.Sum256([]byte("café ☃"))
	if got := ScopeHash("café ☃"); got != hex.EncodeToString(sum[:]) {
		t.Errorf("ScopeHash = %s", got)
	}
}

func TestGraphTokenAndPlacedGraph(t *testing.T) {
	g := hex64("c")
	if GraphToken(g) != g || GraphToken("notes") != ScopeHash("notes") {
		t.Error("GraphToken keeps a token and hashes a name")
	}
	if PlacedGraph("") != "" || PlacedGraph("notes") != ScopeHash("notes") || PlacedGraph(g) != g {
		t.Error("PlacedGraph keeps an empty graph empty")
	}
}

func TestIsNodeTokenIsLowercaseHexOnly(t *testing.T) {
	if !IsNodeToken(hex64("a")) || IsNodeToken(hex64("A")) || IsNodeToken(hex64("a")[1:]) || IsNodeToken("") {
		t.Error("IsNodeToken")
	}
}

func TestChaosRows(t *testing.T) {
	decode := func(s string) any {
		var v any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		raw  string
		want []any
		ok   bool
	}{
		{`[1]`, []any{float64(1)}, true},
		{`{"items":[1]}`, []any{float64(1)}, true},
		{`{"items":[]}`, []any{}, true},
		{`{"items":[1],"more":2}`, nil, false},
		{`{"rows":[]}`, nil, false},
		{`null`, nil, false},
	}
	for _, c := range cases {
		got, ok := ChaosRows(decode(c.raw))
		if ok != c.ok {
			t.Errorf("ChaosRows(%s) ok = %v", c.raw, ok)
			continue
		}
		if ok {
			same(t, "rows of "+c.raw, got, c.want)
		}
	}
}

func TestAsStr(t *testing.T) {
	for _, c := range []struct {
		in   any
		want string
	}{
		{"s", "s"}, {true, "true"}, {false, "false"}, {json.Number("7"), "7"}, {json.Number("1.5"), "1.5"},
		{float64(3), "3"}, {5, "5"}, {int64(9), "9"}, {nil, ""}, {map[string]any{}, ""}, {[]any{}, ""},
	} {
		if got := asStr(c.in); got != c.want {
			t.Errorf("asStr(%#v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestLiteralTarget(t *testing.T) {
	same(t, "instant", asJSON(t, LiteralTarget("mtime", "2026-10-17T22:11:45Z")),
		asJSON(t, TypedLiteral("2026-10-17T22:11:45Z", "instant")))
	got := LiteralTarget("ctime", "2026-10-17 18:11:45.5")
	if got.ToLiteral == nil || *got.ToLiteral != "2026-10-17T18:11:45.500000" || got.Dtype != "wallclock" {
		t.Errorf("wallclock target = %+v", got)
	}
	for _, c := range [][2]string{{"created", "2026-10-17"}, {"status", "2026-10-17T22:11:45Z"}, {"status", "x"}} {
		tgt := LiteralTarget(c[0], c[1])
		if tgt.ToLiteral == nil || *tgt.ToLiteral != c[1] || tgt.Dtype != "" {
			t.Errorf("LiteralTarget(%s, %q) = %+v, want untyped as given", c[0], c[1], tgt)
		}
		if _, has := OpAdd("a", c[0], tgt)["dtype"]; has {
			t.Errorf("an untyped target carries a dtype key")
		}
	}
}

func TestRetractTargets(t *testing.T) {
	typed := RetractTargets("mtime", "2026-10-17T18:11:45-04:00")
	if len(typed) != 2 || typed[0].Dtype != "" || typed[1].Dtype != "instant" ||
		*typed[0].ToLiteral != "2026-10-17T18:11:45-04:00" || *typed[1].ToLiteral != "2026-10-17T18:11:45-04:00" {
		t.Errorf("instant retract targets = %+v", typed)
	}
	wall := RetractTargets("ctime", "2026-10-17T18:11:45")
	if len(wall) != 2 || wall[1].Dtype != "wallclock" || *wall[1].ToLiteral != "2026-10-17T18:11:45" {
		t.Errorf("wallclock retract targets = %+v", wall)
	}
	for _, c := range [][2]string{{"created", "2026-10-17"}, {"status", "2026-10-17T18:11:45-04:00"}} {
		once := RetractTargets(c[0], c[1])
		if len(once) != 1 || *once[0].ToLiteral != c[1] || once[0].Dtype != "" {
			t.Errorf("RetractTargets(%s, %q) = %+v, want one as read", c[0], c[1], once)
		}
	}
}

func TestShapeFromTexts(t *testing.T) {
	one, err := ShapeFromTexts([]string{`["019ff961"]`})
	if err != nil {
		t.Fatal(err)
	}
	same(t, "one text", one, []any{"019ff961"})
	many, err := ShapeFromTexts([]string{`{"a":1}`, `{"b":2}`})
	if err != nil {
		t.Fatal(err)
	}
	same(t, "several texts", asJSON(t, many), []any{map[string]any{"a": float64(1)}, map[string]any{"b": float64(2)}})
	none, err := ShapeFromTexts(nil)
	if err != nil || none != nil {
		t.Errorf("no texts is nil, not a silent []: %v, %v", none, err)
	}
	if _, err := ShapeFromTexts([]string{"not json"}); err == nil {
		t.Error("a text that is not JSON is an error")
	}
}
