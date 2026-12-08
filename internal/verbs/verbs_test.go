package verbs

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/tree"
)

func listed(t *testing.T, d Deps) []string {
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
	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(res.Tools))
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)

	return names
}

func TestRegistrationFollowsTheFacets(t *testing.T) {
	if got := listed(t, Deps{}); !slices.Equal(got, []string{search2, "tag_seed_read"}) {
		t.Errorf("bare server serves %v", got)
	}
	dial := chaosdial.NewFixture()
	prose := blobs.NewFixtureStore()
	full := Deps{
		Revisions:  notes.NewFixtureRevisionStore(),
		Chaos:      &chaosdial.Facet{Dial: dial, Scope: testNotes},
		Tags:       notes.NewFixtureTagStore(),
		Focus:      &bus.FocusRegister{},
		Containers: &tree.Facet{Blobs: prose, Dial: dial, GC: blobs.NewFixtureGc(prose)},
		Telemetry:  &bus.MemoryProducer{},
	}
	if got := listed(t, full); len(got) != len(defs) {
		t.Errorf("a full server serves %d verbs, want %d: %v", len(got), len(defs), got)
	}
	noGC := full
	noGC.Containers = &tree.Facet{Blobs: prose, Dial: dial}
	if got := listed(t, noGC); slices.Contains(got, "blob_census") {
		t.Error("blob_census registers without a census store")
	}
}

func TestCheckCallSpellsTheFirstRuleBroken(t *testing.T) {
	cases := []struct{ verb, args, want string }{
		{createNote, `{}`, "required: title"},
		{createNote, `{"title":"a","bogus":1}`, "no such field: bogus"},
		{createNote, `{"title":5}`, "Invalid input: expected string, received number at title"},
		{createNote, `{"title":""}`, "Too small: expected string to have >=1 characters at title"},
		{createNote, `{"title":"a","parent":"x"}`, "Invalid string: must match pattern /^[0-9a-f]{64}$/ at parent"},
		{search2, `{"query":"a","k":0}`, "Too small: expected number to be >=1 at k"},
		{search2, `{"query":"a","k":101}`, "Too big: expected number to be <=100 at k"},
		{search2, `{"query":"a","k":1.5}`, "Invalid input: expected int, received number at k"},
		{writeContainer, `{"container":"` + zeros + `","tenant":"x","ops":[{"op":"add","text":"t","position":"a"}]}`,
			`Invalid option: expected one of "notes"|"documents"|"comments"|"governance"|"issues"|"threads" at tenant`},
		{
			writeContainer,
			`{"container":"` + zeros + `","ops":[{"op":"nope"}]}`,
			"Invalid discriminator value. Expected 'add' | 'update' | 'reorder' | 'remove' at ops[0].op",
		},
		{
			writeContainer,
			`{"container":"` + zeros + `","ops":[{"op":"add","text":"t"}]}`,
			"Invalid input: expected string, received undefined at ops[0].position",
		},
		{
			writeContainer,
			`{"container":"` + zeros + `","ops":[{"op":"add","text":"t","position":"a","extra":1}]}`,
			"no such field: ops[0].extra",
		},
		{writeContainer, `{"container":"` + zeros + `","ops":[]}`, "Too small: expected array to have >=1 items at ops"},
		{
			writeContainer,
			`{"container":"` + zeros + `","ops":[{"op":"remove","slot":"` + zeros + `","position":"a","blobId":"1","placements":"no"}]}`,
			`Invalid input: expected "orphan" at ops[0].placements`,
		},
		{
			"move_blocks",
			`{"from":"` + zeros + `","to":"` + zeros + `","slots":["` + zeros + `"],"position":"x"}`,
			"Invalid string: must match pattern /^[0-9a-f]{64}$/ at position",
		},
		{"writing_deltas_ingest", `{"events":[1]}`, "Invalid input: expected record, received number at events[0]"},
		{"writing_deltas_ingest", `{"events":"x"}`, "Invalid input: expected array, received string at events"},
		{
			"list_by_tag",
			`{"tag":"a","include_suppressed":"y"}`,
			"Invalid input: expected boolean, received string at include_suppressed",
		},
		{search2, `{"query":"a"}`, ""},
	}
	for _, client := range cases {
		s, err := parseSchema(mustRead(inputSchemas, "inputschema/"+client.verb+".schema.json"))
		if err != nil {
			t.Fatal(err)
		}
		got := checkCall(s, json.RawMessage(client.args))
		switch {
		case client.want == "" && got != nil:
			t.Errorf("%s %s refused: %v", client.verb, client.args, got.Content)
		case client.want != "" && got == nil:
			t.Errorf("%s %s held, want %q", client.verb, client.args, client.want)
		case got != nil:
			text := asserts.As[*mcp.TextContent](t, got.Content[0]).Text
			if text != "bad_args: "+client.want {
				t.Errorf("%s %s = %q, want %q", client.verb, client.args, text, "bad_args: "+client.want)
			}
		}
	}
}

const zeros = "0000000000000000000000000000000000000000000000000000000000000002"

func TestACallThatIsNotAnObjectPassesTheCheck(t *testing.T) {
	s, err := parseSchema(mustRead(inputSchemas, "inputschema/search.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	if checkCall(s, json.RawMessage(`[1]`)) != nil {
		t.Error("a non-object body is the handler's to refuse")
	}
}
