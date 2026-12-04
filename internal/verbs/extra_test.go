package verbs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/search"
	"git.notusmi.com/rob/calliope/internal/tree"
)

func textOf(r *mcp.CallToolResult) string {
	return r.Content[0].(*mcp.TextContent).Text
}

func TestFailureNamesTheMissAndKeepsTheFaultsApart(t *testing.T) {
	cases := []struct {
		name string
		got  *mcp.CallToolResult
		want string
	}{
		{"chaos", failure(&chaosdial.Error{Code: "conflict", Msg: "stale"}), "conflict: stale"},
		{"other", failure(errors.New("boom")), "internal: boom"},
		{"slot fact", writeFailure(&tree.SlotFactError{Msg: "bad fact"}), "bad_args: bad fact"},
		{"placement", writeFailure(&tree.PlacementError{Code: "has_placements", Msg: "placed"}), "has_placements: placed"},
		{"move", writeFailure(&tree.MoveBlocksError{Code: "not_found", Msg: "gone"}), "not_found: gone"},
		{"patch", writeFailure(&tree.PatchError{Code: "count_mismatch", Detail: "off"}), "count_mismatch: off"},
		{"write other", writeFailure(errors.New("boom")), "internal: boom"},
		{"create", noteFailure(&notes.CreateNoteError{Code: "bad_args", Detail: "title"}), "bad_args: title"},
		{"props", noteFailure(&notes.SetPropertiesError{Code: "not_a_note", Detail: "no"}), "not_a_note: no"},
		{"delete", noteFailure(&notes.DeleteNotesError{
			Code: "batch_refused", Detail: "1 of 1",
			Refused: []notes.DeleteRefusal{{NodeID: "n", Code: "protected", Detail: "owned"}},
			Notes:   []notes.NoteDeletion{{NodeID: "landed"}},
		}), "batch_refused: 1 of 1 (protected: owned) (landed first: landed)"},
		{"note other", noteFailure(errors.New("boom")), "internal: boom"},
	}
	for _, c := range cases {
		if !c.got.IsError || textOf(c.got) != c.want {
			t.Errorf("%s = %q, want %q", c.name, textOf(c.got), c.want)
		}
	}
}

func panics(f func()) (did bool) {
	defer func() { did = recover() != nil }()
	f()
	return false
}

func TestWithExtrasPanicsOnWhatIsNotAnObject(t *testing.T) {
	if !panics(func() { withExtras(make(chan int), nil) }) {
		t.Error("an unmarshalable result must panic")
	}
	if !panics(func() { withExtras([]int{1}, nil) }) {
		t.Error("a result that is not an object must panic")
	}
	out := withExtras(map[string]int{"a": 1}, map[string]any{"b": 2})
	if len(out) != 2 {
		t.Errorf("withExtras = %v", out)
	}
	if jsLen("a\U0001F600") != 3 {
		t.Error("jsLen counts UTF-16 code units")
	}
}

func TestRegistrationRefusesAVerbItDoesNotDefine(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("registering an undefined verb must panic at boot")
		}
	}()
	(&registry{server: NewServer("t", Deps{})}).add("no_such_verb", nil)
}

func TestMustReadPanicsOnAMissingEmbed(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a missing embedded schema must panic at boot")
		}
	}()
	mustRead(inputSchemas, "inputschema/none.schema.json")
}

func TestDepsEnvReadsTheProcessWhenGivenNoReader(t *testing.T) {
	t.Setenv("CALLIOPE_TEST_ENV", "x")
	if got := (Deps{}).env("CALLIOPE_TEST_ENV"); got != "x" {
		t.Errorf("env = %q", got)
	}
	if got := (Deps{Getenv: func(string) string { return "y" }}).env("A"); got != "y" {
		t.Errorf("env = %q", got)
	}
}

type fixedSearch struct {
	res search.SearchResponse
	err error
}

func (f fixedSearch) Search(context.Context, string, string, int) (search.SearchResponse, error) {
	return f.res, f.err
}

func TestSearchFiltersTheHiddenAndSurfacesAFailure(t *testing.T) {
	dial := chaosdial.NewFixture()
	facet := &chaosdial.Facet{Dial: dial, Scope: "notes"}
	deps := Deps{Chaos: facet, Search: fixedSearch{res: search.SearchResponse{Hits: []search.SearchHit{{ID: "a"}}}}}
	failing := Deps{Chaos: facet, Search: fixedSearch{err: errors.New("down")}}
	res := callOn(t, failing, "search", map[string]any{"query": "q"})
	if !res.IsError || !strings.HasPrefix(textOf(res), "internal: down") {
		t.Errorf("a failing provider = %q", textOf(res))
	}
	ok := callOn(t, deps, "search", map[string]any{"query": "q", "scope": "s", "k": 3})
	if ok.IsError || textOf(ok) != "1 hit(s)." {
		t.Errorf("a provider hit = %q", textOf(ok))
	}
	empty := callOn(t, Deps{Search: fixedSearch{}}, "search", map[string]any{"query": "q"})
	if textOf(empty) != "0 hit(s)." {
		t.Errorf("an empty provider = %q", textOf(empty))
	}
}

func callOn(t *testing.T, d Deps, verb string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx := context.Background()
	server := NewServer("test", d)
	a, b := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, a, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: verb, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestUTF16SliceIsJavaScriptsSlice(t *testing.T) {
	cases := []struct {
		text     string
		from, to int
		want     string
	}{
		{"hello", 1, 3, "el"},
		{"hello", -3, 5, "llo"},
		{"hello", 4, 2, ""},
		{"hello", 0, 99, "hello"},
		{"a\U0001F600b", 1, 3, "\U0001F600"},
	}
	for _, c := range cases {
		if got := utf16Slice(c.text, c.from, c.to); got != c.want {
			t.Errorf("slice(%q, %d, %d) = %q, want %q", c.text, c.from, c.to, got, c.want)
		}
	}
}

func parse(t *testing.T, doc string) *schema {
	t.Helper()
	s, err := parseSchema(json.RawMessage(doc))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestShapeRulesSpellTheirFirstBreak(t *testing.T) {
	cases := []struct {
		name, doc, value, want string
	}{
		{"max length", `{"type":"string","maxLength":2}`, `"abc"`, "Too big: expected string to have <=2 characters at x"},
		{"max items", `{"type":"array","maxItems":1}`, `[1,2]`, "Too big: expected array to have <=1 items at x"},
		{"exclusive max", `{"type":"number","exclusiveMaximum":3}`, `3`, "Too big: expected number to be <3 at x"},
		{"fractional bound", `{"type":"number","minimum":0.5}`, `0.25`, "Too small: expected number to be >=0.5 at x"},
		{"single enum", `{"enum":["a"]}`, `"b"`, `Invalid input: expected "a" at x`},
		{"object for string", `{"type":"string"}`, `{}`, "Invalid input: expected string, received object at x"},
		{"null", `{"type":"boolean"}`, `null`, "Invalid input: expected boolean, received null at x"},
		{"array for object", `{"type":"object","properties":{"a":{"type":"string"}}}`, `[]`, "Invalid input: expected object, received array at x"},
		{"open type", `{"type":["string","number"]}`, `true`, ""},
		{"no type", `{}`, `1`, ""},
		{"record value", `{"type":"object","additionalProperties":{"type":"string"}}`, `{"k":1}`, "Invalid input: expected string, received number at x.k"},
		{"items", `{"type":"array","items":{"type":"string"}}`, `["a",1]`, "Invalid input: expected string, received number at x[1]"},
		{"union", `{"anyOf":[{"type":"string"},{"type":"number"}]}`, `true`, "Invalid input: expected number, received boolean at x"},
		{"union fits", `{"anyOf":[{"type":"string"},{"type":"number"}]}`, `1`, ""},
	}
	for _, c := range cases {
		var v any
		if err := json.Unmarshal([]byte(c.value), &v); err != nil {
			t.Fatal(err)
		}
		if got := shapeIssue("x", parse(t, c.doc), v, true); got != c.want {
			t.Errorf("%s = %q, want %q", c.name, got, c.want)
		}
	}
	if got := shapeIssue("", parse(t, `{"type":"string"}`), 1.0, true); got != "Invalid input: expected string, received number" {
		t.Errorf("a root issue names no path: %q", got)
	}
	if got := shapeIssue("x", parse(t, `{"type":"object"}`), nil, false); got != "Invalid input: expected object, received undefined at x" {
		t.Errorf("a missing field = %q", got)
	}
	if got := shapeIssue("x", parse(t, `{"const":"a"}`), nil, false); got != `Invalid input: expected "a" at x` {
		t.Errorf("a missing literal = %q", got)
	}
	if got := shapeIssue("x", parse(t, `{"enum":["a","b"]}`), nil, false); !strings.HasPrefix(got, "Invalid option") {
		t.Errorf("a missing option = %q", got)
	}
	if got := shapeIssue("x", parse(t, `{"type":["a","b"]}`), nil, false); !strings.Contains(got, "received undefined") {
		t.Errorf("a missing union type = %q", got)
	}
	if got := shapeIssue("x", parse(t, `{"type":"object","additionalProperties":{"type":"string"}}`), nil, false); !strings.Contains(got, "expected record") {
		t.Errorf("a missing record = %q", got)
	}
	if got := shapeIssue("x", parse(t, `{}`), nil, false); !strings.Contains(got, "expected unknown") {
		t.Errorf("a missing unknown = %q", got)
	}
	if quoteJSON(make(chan int)) == "" {
		t.Error("an unmarshalable value is still spelled")
	}
	if number(1e20) != "1e+20" || number(2.5) != "2.5" {
		t.Error("number spells large and fractional bounds")
	}
}

func TestParseSchemaRefusesADocumentItCannotRead(t *testing.T) {
	for _, doc := range []string{
		`{`, `{"properties":{"a":`, `{"properties":{"a":"x"}}`, `{"properties":"x"}`, `{"items":"x"}`,
		`{"oneOf":["x"]}`, `{"properties":{"a":{"items":"x"}}}`,
	} {
		if _, err := parseSchema(json.RawMessage(doc)); err == nil {
			t.Errorf("parseSchema(%s) read a document it cannot", doc)
		}
	}
	if _, err := orderedKeys(json.RawMessage(`{"a":`)); err == nil {
		t.Error("orderedKeys of a cut document must fail")
	}
	if _, err := orderedKeys(json.RawMessage(``)); err == nil {
		t.Error("orderedKeys of nothing must fail")
	}
	if _, err := orderedKeys(json.RawMessage(`{1:2}`)); err == nil {
		t.Error("orderedKeys of a non-object must fail")
	}
}

func TestDoorCheckReadsThroughUnionsAndArrays(t *testing.T) {
	s := parse(t, `{"type":"object","additionalProperties":false,"properties":{
		"list":{"type":"array","items":{"oneOf":[
			{"type":"object","additionalProperties":false,"properties":{"op":{"const":"a"},"x":{"type":"string"}}},
			{"type":"object","additionalProperties":false,"properties":{"op":{"const":"b"}}}]}},
		"loose":{"type":"object","properties":{"k":{"type":"string"}}},
		"plain":{"type":"array"}}}`)
	for doc, want := range map[string]string{
		`{"list":[{"op":"a","y":1}]}`:   "no such field: list[0].y",
		`{"list":[{"op":"b","x":1}]}`:   "no such field: list[0].x",
		`{"list":[{"op":"c","z":1}]}`:   "",
		`{"list":[1]}`:                  "",
		`{"loose":{"other":1}}`:         "",
		`{"plain":[{"a":1}],"list":[]}`: "",
		`{"extra":1}`:                   "no such field: extra",
	} {
		var call map[string]any
		if err := json.Unmarshal([]byte(doc), &call); err != nil {
			t.Fatal(err)
		}
		if got := doorCheck(s, call); got != want {
			t.Errorf("doorCheck(%s) = %q, want %q", doc, got, want)
		}
	}
}
