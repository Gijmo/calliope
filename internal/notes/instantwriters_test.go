package notes

import (
	"slices"
	"testing"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

const (
	iwZ       = "2026-10-17T22:11:45.188Z"
	iwEastern = "2026-10-17T18:11:45.188000-04:00"
)

func iwValues(t *testing.T, dial chaosdial.Dial, id, predicate string) []string {
	t.Helper()
	edges, err := dial.Edges(bg, id)
	if err != nil {
		t.Fatal(err)
	}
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
	res, err := SinkNoteVersion(bg, newMemBodies(), f, scope, tags, in, dissolvedAt, SinkOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func iwNode(t *testing.T, f *chaosdial.Fixture, title string) string {
	t.Helper()
	res, err := CreateNote(bg, f, scope, CreateNoteInput{Title: title}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return res.NodeID
}

func TestTheNotesSinkWritesProvenanceTimesTyped(t *testing.T) {
	f := chaosdial.NewFixture()
	res := iwSink(t, f, NewFixtureTagStore(), WriteDocumentInput{
		SourcePath: "Notes/a.md", BodyText: "a", Mtime: ptr(iwZ), Ctime: ptr("2026-10-17T18:11:45"),
	}, ptr("2026-10-17T22:12:00+00:00"))
	for predicate, want := range map[string]string{
		"mtime": iwEastern, "ctime": "2026-10-17T18:11:45", "dissolved_at": "2026-10-17T18:12:00-04:00", "source_kind": "vault-note",
	} {
		if got := iwValues(t, f, res.NodeID, predicate); !slices.Equal(got, []string{want}) {
			t.Errorf("%s = %v, want [%s]", predicate, got, want)
		}
	}
	mint := iwOps(f, 0, "mtime")
	if len(mint) != 1 || mint[0]["to_literal"] != iwZ || mint[0]["dtype"] != "instant" {
		t.Errorf("mtime mint = %v", mint)
	}
	source := iwOps(f, 0, "source_path")
	if len(source) != 1 {
		t.Fatalf("source_path mint = %v", source)
	}
	if _, typed := source[0]["dtype"]; typed {
		t.Errorf("source_path mint = %v, want untyped", source)
	}
}

func TestAReSinkOfTheSameInstantSpelledDifferentlyWritesNothing(t *testing.T) {
	f := chaosdial.NewFixture()
	in := WriteDocumentInput{SourcePath: "Notes/b.md", BodyText: "b", Mtime: ptr(iwZ)}
	iwSink(t, f, NewFixtureTagStore(), in, nil)
	before := len(f.Admits)
	in.Mtime = ptr("2026-10-17T18:11:45.188-04:00")
	iwSink(t, f, NewFixtureTagStore(), in, nil)
	if ops := iwOps(f, before, "mtime"); len(ops) != 0 {
		t.Errorf("mtime ops = %v, want none", ops)
	}
}

func TestAChangedInstantRetractsTheOldOneInBothForms(t *testing.T) {
	f := chaosdial.NewFixture()
	in := WriteDocumentInput{SourcePath: "Notes/c.md", BodyText: "c", Mtime: ptr(iwZ)}
	first := iwSink(t, f, NewFixtureTagStore(), in, nil)
	before := len(f.Admits)
	in.Mtime = ptr("2026-10-18T01:00:00Z")
	iwSink(t, f, NewFixtureTagStore(), in, nil)
	removes := []chaosdial.Op{}
	for _, op := range iwOps(f, before, "mtime") {
		if op["op"] == "removeEdge" {
			removes = append(removes, op)
		}
	}
	if len(removes) != 2 || removes[0]["to_literal"] != iwEastern || removes[1]["to_literal"] != iwEastern || removes[1]["dtype"] != "instant" {
		t.Fatalf("removes = %v", removes)
	}
	if _, typed := removes[0]["dtype"]; typed {
		t.Errorf("first retract is typed: %v", removes[0])
	}
	if got := iwValues(t, f, first.NodeID, "mtime"); !slices.Equal(got, []string{"2026-10-17T21:00:00-04:00"}) {
		t.Errorf("mtime = %v", got)
	}
}

func TestALegacyUntypedFactIsReplacedNotOrphaned(t *testing.T) {
	f := chaosdial.NewFixture()
	in := WriteDocumentInput{SourcePath: "Notes/d.md", BodyText: "d"}
	first := iwSink(t, f, NewFixtureTagStore(), in, nil)
	if _, err := f.Admit(bg, []chaosdial.Op{chaosdial.OpAdd(first.NodeID, "mtime", chaosdial.Literal("2026-01-01T00:00:00Z"))}, scope, nil); err != nil {
		t.Fatal(err)
	}
	in.Mtime = ptr(iwZ)
	iwSink(t, f, NewFixtureTagStore(), in, nil)
	if got := iwValues(t, f, first.NodeID, "mtime"); !slices.Equal(got, []string{iwEastern}) {
		t.Errorf("mtime = %v, want [%s]", got, iwEastern)
	}
}

func TestAnInstantEqualToALegacyUntypedFactKeepsItWithoutChurn(t *testing.T) {
	f := chaosdial.NewFixture()
	in := WriteDocumentInput{SourcePath: "Notes/e.md", BodyText: "e"}
	first := iwSink(t, f, NewFixtureTagStore(), in, nil)
	if _, err := f.Admit(bg, []chaosdial.Op{chaosdial.OpAdd(first.NodeID, "mtime", chaosdial.Literal(iwZ))}, scope, nil); err != nil {
		t.Fatal(err)
	}
	before := len(f.Admits)
	in.Mtime = ptr(iwEastern)
	iwSink(t, f, NewFixtureTagStore(), in, nil)
	if ops := iwOps(f, before, "mtime"); len(ops) != 0 {
		t.Errorf("mtime ops = %v, want none", ops)
	}
}

func iwProps(t *testing.T, f *chaosdial.Fixture, id string, retract bool, props ...Property) SetPropertiesResult {
	t.Helper()
	res, err := SetProperties(bg, f, scope, nil, SetPropertiesInput{ContainerID: id, Properties: props, Retract: retract})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func iwLiteral(predicate string, values ...string) Property {
	p := Property{Predicate: predicate}
	for _, v := range values {
		p.Values = append(p.Values, PropertyValue{Literal: ptr(v)})
	}
	return p
}

func TestSetPropertiesTypesDateTimesAndLeavesTheRestAlone(t *testing.T) {
	f := chaosdial.NewFixture()
	id := iwNode(t, f, "P/a")
	iwProps(t, f, id, false,
		iwLiteral("created", "2026-10-17"), iwLiteral("updated", iwZ),
		iwLiteral("last_active", "2026-10-17T09:00:00"), iwLiteral("due", iwZ))
	for predicate, want := range map[string]string{
		"created": "2026-10-17", "updated": iwEastern, "last_active": "2026-10-17T09:00:00", "due": iwZ,
	} {
		if got := iwValues(t, f, id, predicate); !slices.Equal(got, []string{want}) {
			t.Errorf("%s = %v, want [%s]", predicate, got, want)
		}
	}
}

func TestReRunningWithAnotherSpellingOfTheSameInstantIsANoOp(t *testing.T) {
	f := chaosdial.NewFixture()
	id := iwNode(t, f, "P/b")
	iwProps(t, f, id, false, iwLiteral("updated", iwZ))
	before := len(f.Admits)
	again := iwProps(t, f, id, false, iwLiteral("updated", iwEastern))
	if len(f.Admits) != before || len(again.Added) != 0 || len(again.Removed) != 0 {
		t.Errorf("admits %d -> %d, result = %+v", before, len(f.Admits), again)
	}
}

func TestAChangedInstantRetractsTheHeldTypedAndLegacyFacts(t *testing.T) {
	f := chaosdial.NewFixture()
	id := iwNode(t, f, "P/c")
	if _, err := f.Admit(bg, []chaosdial.Op{
		chaosdial.OpAdd(id, "updated", chaosdial.Literal("2025-01-01T00:00:00Z")),
		chaosdial.OpAdd(id, "updated", chaosdial.TypedLiteral("2025-02-01T00:00:00Z", "instant")),
	}, scope, nil); err != nil {
		t.Fatal(err)
	}
	iwProps(t, f, id, false, iwLiteral("updated", iwZ))
	if got := iwValues(t, f, id, "updated"); !slices.Equal(got, []string{iwEastern}) {
		t.Errorf("updated = %v, want [%s]", got, iwEastern)
	}
}

func TestRetractRemovesAnInstantFactByTheValueReadBack(t *testing.T) {
	f := chaosdial.NewFixture()
	id := iwNode(t, f, "P/d")
	iwProps(t, f, id, false, iwLiteral("updated", iwZ))
	out := iwProps(t, f, id, true, iwLiteral("updated", iwEastern))
	if !slices.Equal(out.Removed, []string{"updated=" + iwEastern}) {
		t.Errorf("removed = %v", out.Removed)
	}
	if got := iwValues(t, f, id, "updated"); len(got) != 0 {
		t.Errorf("updated = %v, want none", got)
	}
}
