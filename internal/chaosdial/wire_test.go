package chaosdial

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"
)

func TestOpConstructors(t *testing.T) {
	t.Parallel()
	same(t, "OpCreate", asJSON(t, OpCreate(testNote, "My Title")),
		map[string]any{"op": createnode, kind2: testNote, label2: "My Title"})
	same(t, "OpCreate default label", asJSON(t, OpCreate(testNote, "")),
		map[string]any{"op": createnode, kind2: testNote, label2: ""})
	same(t, "literal edge", asJSON(t, OpAdd("aa", hasname, Literal("x"))),
		map[string]any{"op": addedge, fromID2: "aa", predicate2: hasname, toLiteral: "x", toNode: nil})
	same(t, "node edge", asJSON(t, OpAdd("aa", testParent, Node("bb"))),
		map[string]any{"op": addedge, fromID2: "aa", predicate2: testParent, toLiteral: nil, toNode: "bb"})
	same(t, "blob edge", asJSON(t, OpAdd("a", "p", Blob("7"))),
		map[string]any{"op": addedge, fromID2: "a", predicate2: "p", toLiteral: nil, toNode: nil, "to_blob": "7"})
	same(t, "typed edge", asJSON(t, OpAdd("a", "p", TypedLiteral("v", testInstant))),
		map[string]any{"op": addedge, fromID2: "a", predicate2: "p", toLiteral: "v", toNode: nil, dtype: testInstant})
}

func TestOpRemoveCarriesTheGraphPinOnlyWhenGiven(t *testing.T) {
	t.Parallel()
	same(t, "unpinned", asJSON(t, OpRemove("a", "p", Node("n"), "")),
		map[string]any{"op": removeedge, fromID2: "a", predicate2: "p", toLiteral: nil, toNode: "n"})
	pinned := OpRemove("a", "p", Literal("v"), hex64("c"))
	same(t, "pinned", asJSON(t, pinned),
		map[string]any{"op": removeedge, fromID2: "a", predicate2: "p", toLiteral: "v", toNode: nil, graph2: hex64("c")})
	if _, has := OpRemove("a", "p", Literal("v"), "")[graph2]; has {
		t.Error("an unpinned removal carries a graph key")
	}
}

func TestExpectJSON(t *testing.T) {
	t.Parallel()
	g := notes
	raw, err := json.Marshal([]Expect{
		ExpectHeldBlob("s", testTreeContent, "17"),
		{S: "s", Predicate: testStatus, G: &g, Held: []Held{HeldLiteral("x"), HeldNode("n")}},
	})
	asserts.NoErr(t, err)
	want := `[{"s":"s","predicate":"tree_content","held":[{"$blob":"17"}]},` +
		`{"s":"s","predicate":"status","g":"notes","held":[{"literal":"x"},{"node":"n"}]}]`
	if string(raw) != want {
		t.Errorf("expect JSON = %s, want %s", raw, want)
	}
}

func TestErrorDefaults(t *testing.T) {
	t.Parallel()
	e := newError(CodeWireError, "x")
	if e.Code != "wire_error" || len(e.Violations) != 0 || e.Error() != "x" {
		t.Errorf("newError = %+v", e)
	}
	if CodeOf(e) != CodeWireError || CodeOf(nil) != "" || IsConflict(e) || !IsConflict(newError(CodeConflict, "c")) {
		t.Error("CodeOf and IsConflict misread an error")
	}
}

func TestScopeHashIsSHA256OfTheName(t *testing.T) {
	t.Parallel()
	sum := sha256.Sum256([]byte("café ☃"))
	if got := ScopeHash("café ☃"); got != hex.EncodeToString(sum[:]) {
		t.Errorf("ScopeHash = %s", got)
	}
}

func TestGraphTokenAndPlacedGraph(t *testing.T) {
	t.Parallel()
	g := hex64("c")
	if GraphToken(g) != g || GraphToken(notes) != ScopeHash(notes) {
		t.Error("GraphToken keeps a token and hashes a name")
	}
	if PlacedGraph("") != "" || PlacedGraph(notes) != ScopeHash(notes) || PlacedGraph(g) != g {
		t.Error("PlacedGraph keeps an empty graph empty")
	}
}

func TestIsNodeTokenIsLowercaseHexOnly(t *testing.T) {
	t.Parallel()
	if !IsNodeToken(hex64("a")) || IsNodeToken(hex64("A")) || IsNodeToken(hex64("a")[1:]) || IsNodeToken("") {
		t.Error("IsNodeToken")
	}
}

func TestChaosRows(t *testing.T) {
	t.Parallel()
	decode := func(s string) any {
		var val any
		err := json.Unmarshal([]byte(s), &val)
		asserts.NoErr(t, err)

		return val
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
	for _, client := range cases {
		got, found := ChaosRows(decode(client.raw))
		if found != client.ok {
			t.Errorf("ChaosRows(%s) ok = %v", client.raw, found)

			continue
		}
		if found {
			same(t, "rows of "+client.raw, got, client.want)
		}
	}
}

func TestAsStr(t *testing.T) {
	t.Parallel()
	for _, client := range []struct {
		in   any
		want string
	}{
		{"s", "s"}, {true, testTrue}, {false, "false"}, {json.Number("7"), "7"}, {json.Number("1.5"), "1.5"},
		{float64(3), "3"}, {5, "5"}, {int64(9), "9"}, {nil, ""}, {map[string]any{}, ""}, {[]any{}, ""},
	} {
		if got := asStr(client.in); got != client.want {
			t.Errorf("asStr(%#v) = %q, want %q", client.in, got, client.want)
		}
	}
}

func TestLiteralTarget(t *testing.T) {
	t.Parallel()
	same(t, testInstant, asJSON(t, LiteralTarget("mtime", "2026-10-17T22:11:45Z")),
		asJSON(t, TypedLiteral("2026-10-17T22:11:45Z", testInstant)))
	got := LiteralTarget("ctime", "2026-10-17 18:11:45.5")
	if got.ToLiteral == nil || *got.ToLiteral != test20261017t1811 || got.Dtype != testWallclock {
		t.Errorf("wallclock target = %+v", got)
	}
	for _, c := range [][2]string{{"created", "2026-10-17"}, {testStatus, "2026-10-17T22:11:45Z"}, {testStatus, "x"}} {
		tgt := LiteralTarget(c[0], c[1])
		if tgt.ToLiteral == nil || *tgt.ToLiteral != c[1] || tgt.Dtype != "" {
			t.Errorf("LiteralTarget(%s, %q) = %+v, want untyped as given", c[0], c[1], tgt)
		}
		if _, has := OpAdd("a", c[0], tgt)[dtype]; has {
			t.Errorf("an untyped target carries a dtype key")
		}
	}
}

func TestRetractTargets(t *testing.T) {
	t.Parallel()
	typed := RetractTargets("mtime", test20261017t18113)
	if len(typed) != 2 || typed[0].Dtype != "" || typed[1].Dtype != testInstant ||
		*typed[0].ToLiteral != test20261017t18113 || *typed[1].ToLiteral != test20261017t18113 {
		t.Errorf("instant retract targets = %+v", typed)
	}
	wall := RetractTargets("ctime", test20261017t18112)
	if len(wall) != 2 || wall[1].Dtype != testWallclock || *wall[1].ToLiteral != test20261017t18112 {
		t.Errorf("wallclock retract targets = %+v", wall)
	}
}

func TestRetractTargetsOfAnUntypedPredicateIsOneAsRead(t *testing.T) {
	t.Parallel()
	for _, c := range [][2]string{{"created", "2026-10-17"}, {testStatus, test20261017t18113}} {
		once := RetractTargets(c[0], c[1])
		if len(once) != 1 || *once[0].ToLiteral != c[1] || once[0].Dtype != "" {
			t.Errorf("RetractTargets(%s, %q) = %+v, want one as read", c[0], c[1], once)
		}
	}
}

func TestShapeFromTexts(t *testing.T) {
	t.Parallel()
	one, err := ShapeFromTexts([]string{`["019ff961"]`})
	asserts.NoErr(t, err)
	same(t, "one text", one, []any{"019ff961"})
	many, err := ShapeFromTexts([]string{`{"a":1}`, `{"b":2}`})
	asserts.NoErr(t, err)
	same(t, "several texts", asJSON(t, many), []any{map[string]any{"a": float64(1)}, map[string]any{"b": float64(2)}})
	none, err := ShapeFromTexts(nil)
	if err != nil || none != nil {
		t.Errorf("no texts is nil, not a silent []: %v, %v", none, err)
	}
	_, err = ShapeFromTexts([]string{"not json"})
	if err == nil {
		t.Error("a text that is not JSON is an error")
	}
}

const test20261017t18113 = "2026-10-17T18:11:45-04:00"
