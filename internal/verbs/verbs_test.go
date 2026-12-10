package verbs

import (
	"encoding/json"
	"slices"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"
	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/bus"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/tree"
	"git.notusmi.com/rob/stellar-core-go/star/verb"
)

func listed(t *testing.T, d Deps) []string {
	t.Helper()

	return All(d).Names()
}

// TestEveryVerbDeclaresWhatItDoesToState: each verb carries its own class, a
// read with a body stays POST, and every definition keeps its title.
func TestEveryVerbDeclaresWhatItDoesToState(t *testing.T) {
	t.Parallel()
	for name, def := range defs() {
		if def.title == "" {
			t.Errorf("%s has no title", name)
		}
		want := verb.Mutation
		switch {
		case def.readOnly:
			want = verb.Read
		case def.destructive:
			want = verb.Destroy
		}
		if def.class() != want {
			t.Errorf("%s class = %q, want %q", name, def.class(), want)
		}
	}
	if ops := defs()["read_containers"].ops(); ops[""] != verb.Mutation {
		t.Errorf("read_containers takes a body and is served over POST: ops = %v", ops)
	}
	if ops := defs()["read_container"].ops(); ops != nil {
		t.Errorf("read_container is a GET: ops = %v", ops)
	}
}

func TestRegistrationFollowsTheFacets(t *testing.T) {
	t.Parallel()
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
	if got := listed(t, full); len(got) != len(defs()) {
		t.Errorf("a full server serves %d verbs, want %d: %v", len(got), len(defs()), got)
	}
	noGC := full
	noGC.Containers = &tree.Facet{Blobs: prose, Dial: dial}
	if got := listed(t, noGC); slices.Contains(got, "blob_census") {
		t.Error("blob_census registers without a census store")
	}
}

func TestCheckCallSpellsTheFirstRuleBroken(t *testing.T) {
	t.Parallel()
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
			`{"container":"` + zeros + `","ops":[{"op":"remove","slot":"` + zeros +
				`","position":"a","blobId":"1","placements":"no"}]}`,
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
		wantFirstRule(t, client.verb, client.args, client.want)
	}
}

func wantFirstRule(t *testing.T, name, args, want string) {
	t.Helper()
	s, err := parseSchema(mustRead(inputSchemas, "inputschema/"+name+".schema.json"))
	asserts.NoErr(t, err)
	got := checkCall(s, json.RawMessage(args))
	switch {
	case want == "" && got != nil:
		t.Errorf("%s %s refused: %s", name, args, textOf(t, got))
	case want != "" && got == nil:
		t.Errorf("%s %s held, want %q", name, args, want)
	case got != nil:
		text := textOf(t, got)
		if text != "bad_args: "+want {
			t.Errorf("%s %s = %q, want %q", name, args, text, "bad_args: "+want)
		}
	}
}

const zeros = "0000000000000000000000000000000000000000000000000000000000000002"

func TestACallThatIsNotAnObjectPassesTheCheck(t *testing.T) {
	t.Parallel()
	s, err := parseSchema(mustRead(inputSchemas, "inputschema/search.schema.json"))
	asserts.NoErr(t, err)
	if checkCall(s, json.RawMessage(`[1]`)) != nil {
		t.Error("a non-object body is the handler's to refuse")
	}
}
