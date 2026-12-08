package notes

import (
	"slices"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

const (
	iwZ       = "2026-10-17T22:11:45.188Z"
	iwEastern = "2026-10-17T18:11:45.188000-04:00"
)

func iwValues(t *testing.T, dial chaosdial.Dial, id, predicate string) []string {
	t.Helper()
	edges, err := dial.Edges(bg(), id)
	asserts.NoErr(t, err)
	out := []string{}
	for _, e := range edges {
		if e.Predicate == predicate {
			out = append(out, e.Value)
		}
	}
	slices.Sort(out)

	return out
}

func iwOps(f *chaosdial.Fixture, from int, predicate string) []chaosdial.Op {
	out := []chaosdial.Op{}
	for _, a := range f.Admits[from:] {
		for _, op := range a.Ops {
			if op["predicate"] == predicate {
				out = append(out, op)
			}
		}
	}

	return out
}

func iwSink(t *testing.T, f *chaosdial.Fixture, tags TagStore, in WriteDocumentInput, dissolvedAt *string) SinkResult {
	t.Helper()
	res, err := SinkNoteVersion(bg(), newMemBodies(), f, scope, tags, in, dissolvedAt, SinkOptions{})
	asserts.NoErr(t, err)

	return res
}

func iwNode(t *testing.T, f *chaosdial.Fixture, title string) string {
	t.Helper()
	res, err := CreateNote(bg(), f, scope, CreateNoteInput{Title: title}, nil, nil)
	asserts.NoErr(t, err)

	return res.NodeID
}

func TestTheNotesSinkWritesProvenanceTimesTyped(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	res := iwSink(t, fixture, NewFixtureTagStore(), WriteDocumentInput{
		SourcePath: "Notes/a.md", BodyText: "a", Mtime: new(iwZ), Ctime: new("2026-10-17T18:11:45"),
	}, new("2026-10-17T22:12:00+00:00"))
	for predicate, want := range map[string]string{
		mtime: iwEastern, ctime: "2026-10-17T18:11:45", "dissolved_at": "2026-10-17T18:12:00-04:00", sourceKind: "vault-note",
	} {
		if got := iwValues(t, fixture, res.NodeID, predicate); !slices.Equal(got, []string{want}) {
			t.Errorf("%s = %v, want [%s]", predicate, got, want)
		}
	}
	mint := iwOps(fixture, 0, mtime)
	if len(mint) != 1 || mint[0]["to_literal"] != iwZ || mint[0]["dtype"] != "instant" {
		t.Errorf("mtime mint = %v", mint)
	}
	source := iwOps(fixture, 0, sourcePath)
	if len(source) != 1 {
		t.Fatalf("source_path mint = %v", source)
	}
	if _, typed := source[0]["dtype"]; typed {
		t.Errorf("source_path mint = %v, want untyped", source)
	}
}

func TestAReSinkOfTheSameInstantSpelledDifferentlyWritesNothing(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	in := WriteDocumentInput{SourcePath: "Notes/b.md", BodyText: "b", Mtime: new(iwZ)}
	iwSink(t, fixture, NewFixtureTagStore(), in, nil)
	before := len(fixture.Admits)
	in.Mtime = new("2026-10-17T18:11:45.188-04:00")
	iwSink(t, fixture, NewFixtureTagStore(), in, nil)
	if ops := iwOps(fixture, before, mtime); len(ops) != 0 {
		t.Errorf("mtime ops = %v, want none", ops)
	}
}

func TestAChangedInstantRetractsTheOldOneInBothForms(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	in := WriteDocumentInput{SourcePath: "Notes/c.md", BodyText: "c", Mtime: new(iwZ)}
	first := iwSink(t, fixture, NewFixtureTagStore(), in, nil)
	before := len(fixture.Admits)
	in.Mtime = new("2026-10-18T01:00:00Z")
	iwSink(t, fixture, NewFixtureTagStore(), in, nil)
	removes := []chaosdial.Op{}
	for _, op := range iwOps(fixture, before, mtime) {
		if op["op"] == removeedge {
			removes = append(removes, op)
		}
	}
	if len(removes) != 2 || removes[0]["to_literal"] != iwEastern || removes[1]["to_literal"] != iwEastern ||
		removes[1]["dtype"] != "instant" {
		t.Fatalf("removes = %v", removes)
	}
	if _, typed := removes[0]["dtype"]; typed {
		t.Errorf("first retract is typed: %v", removes[0])
	}
	if got := iwValues(t, fixture, first.NodeID, mtime); !slices.Equal(got, []string{"2026-10-17T21:00:00-04:00"}) {
		t.Errorf("mtime = %v", got)
	}
}

func TestALegacyUntypedFactIsReplacedNotOrphaned(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	writeDocumentInput := WriteDocumentInput{SourcePath: "Notes/d.md", BodyText: "d"}
	first := iwSink(t, fixture, NewFixtureTagStore(), writeDocumentInput, nil)
	_, err := fixture.Admit(
		bg(),
		[]chaosdial.Op{chaosdial.OpAdd(first.NodeID, mtime, chaosdial.Literal("2026-01-01T00:00:00Z"))},
		scope,
		nil,
	)
	asserts.NoErr(t, err)
	writeDocumentInput.Mtime = new(iwZ)
	iwSink(t, fixture, NewFixtureTagStore(), writeDocumentInput, nil)
	if got := iwValues(t, fixture, first.NodeID, mtime); !slices.Equal(got, []string{iwEastern}) {
		t.Errorf("mtime = %v, want [%s]", got, iwEastern)
	}
}

func TestAnInstantEqualToALegacyUntypedFactKeepsItWithoutChurn(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	writeDocumentInput := WriteDocumentInput{SourcePath: "Notes/e.md", BodyText: "e"}
	first := iwSink(t, fixture, NewFixtureTagStore(), writeDocumentInput, nil)
	_, err := fixture.Admit(bg(), []chaosdial.Op{chaosdial.OpAdd(first.NodeID, mtime, chaosdial.Literal(iwZ))}, scope, nil)
	asserts.NoErr(t, err)
	before := len(fixture.Admits)
	writeDocumentInput.Mtime = new(iwEastern)
	iwSink(t, fixture, NewFixtureTagStore(), writeDocumentInput, nil)
	if ops := iwOps(fixture, before, mtime); len(ops) != 0 {
		t.Errorf("mtime ops = %v, want none", ops)
	}
}

func iwProps(t *testing.T, f *chaosdial.Fixture, id string, retract bool, props ...Property) SetPropertiesResult {
	t.Helper()
	input := SetPropertiesInput{ContainerID: id, Properties: props, Retract: retract}
	res, err := SetProperties(bg(), f, scope, nil, input)
	asserts.NoErr(t, err)

	return res
}

func iwLiteral(predicate string, values ...string) Property {
	p := Property{Predicate: predicate}
	for _, v := range values {
		p.Values = append(p.Values, PropertyValue{Literal: new(v)})
	}

	return p
}

func TestSetPropertiesTypesDateTimesAndLeavesTheRestAlone(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	ident := iwNode(t, fixture, "P/a")
	iwProps(t, fixture, ident, false,
		iwLiteral("created", "2026-10-17"), iwLiteral(updated2, iwZ),
		iwLiteral("last_active", "2026-10-17T09:00:00"), iwLiteral("due", iwZ))
	for predicate, want := range map[string]string{
		"created": "2026-10-17", updated2: iwEastern, "last_active": "2026-10-17T09:00:00", "due": iwZ,
	} {
		if got := iwValues(t, fixture, ident, predicate); !slices.Equal(got, []string{want}) {
			t.Errorf("%s = %v, want [%s]", predicate, got, want)
		}
	}
}

func TestReRunningWithAnotherSpellingOfTheSameInstantIsANoOp(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	id := iwNode(t, fixture, "P/b")
	iwProps(t, fixture, id, false, iwLiteral(updated2, iwZ))
	before := len(fixture.Admits)
	again := iwProps(t, fixture, id, false, iwLiteral(updated2, iwEastern))
	if len(fixture.Admits) != before || len(again.Added) != 0 || len(again.Removed) != 0 {
		t.Errorf("admits %d -> %d, result = %+v", before, len(fixture.Admits), again)
	}
}

func TestAChangedInstantRetractsTheHeldTypedAndLegacyFacts(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	ident := iwNode(t, fixture, "P/c")
	_, err := fixture.Admit(bg(), []chaosdial.Op{
		chaosdial.OpAdd(ident, updated2, chaosdial.Literal("2025-01-01T00:00:00Z")),
		chaosdial.OpAdd(ident, updated2, chaosdial.TypedLiteral("2025-02-01T00:00:00Z", "instant")),
	}, scope, nil)
	asserts.NoErr(t, err)
	iwProps(t, fixture, ident, false, iwLiteral(updated2, iwZ))
	if got := iwValues(t, fixture, ident, updated2); !slices.Equal(got, []string{iwEastern}) {
		t.Errorf("updated = %v, want [%s]", got, iwEastern)
	}
}

func TestRetractRemovesAnInstantFactByTheValueReadBack(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	ident := iwNode(t, fixture, "P/d")
	iwProps(t, fixture, ident, false, iwLiteral(updated2, iwZ))
	out := iwProps(t, fixture, ident, true, iwLiteral(updated2, iwEastern))
	if !slices.Equal(out.Removed, []string{"updated=" + iwEastern}) {
		t.Errorf("removed = %v", out.Removed)
	}
	if got := iwValues(t, fixture, ident, updated2); len(got) != 0 {
		t.Errorf("updated = %v, want none", got)
	}
}
