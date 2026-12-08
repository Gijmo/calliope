package notes

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/tree"
)

func opNames(ops []chaosdial.Op) []string {
	out := make([]string, 0, len(ops))
	for _, o := range ops {
		out = append(out, o.Name())
	}

	return out
}

func predicates(edges []chaosdial.NodeEdge) []string {
	out := make([]string, 0, len(edges))
	for _, e := range edges {
		out = append(out, e.Predicate)
	}

	return out
}

func TestCreateNoteMintsInOneAdmit(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	createNoteResult, err := CreateNote(bg(), fixture, scope, CreateNoteInput{Title: "My Note"}, nil, nil)
	if err != nil || !createNoteResult.Created {
		t.Fatalf("r = %+v, err = %v", createNoteResult, err)
	}
	if len(fixture.Admits) != 3 {
		t.Fatalf("admits = %d, want root mint, root edges, note mint", len(fixture.Admits))
	}
	mint := fixture.Admits[2]
	same(t, opNames(mint.Ops), []string{testCreatenode, addedge, addedge, addedge})
	same(
		t,
		[]any{mint.Ops[1]["predicate"], mint.Ops[2]["predicate"], mint.Ops[3]["predicate"]},
		[]any{hasname, hastype, parent2},
	)
	root, _ := fixture.FindByName(bg(), chaosdial.NoteRootKind, chaosdial.NoteRootLabel)
	if mint.Ops[3]["to_node"] != root[0] || mint.Scope != scope {
		t.Fatalf("parent op = %v, scope %q", mint.Ops[3], mint.Scope)
	}
	edges, _ := fixture.Edges(bg(), createNoteResult.NodeID)
	same(t, predicates(edges), []string{hasname, hastype, parent2})
	same(t, createNoteResult.AttrOps, []chaosdial.Op{})
}

func TestCreateNoteIsIdempotent(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	first := mintNote(t, d, "Twice", nil)
	before := len(d.Admits)
	second, err := CreateNote(bg(), d, scope, CreateNoteInput{Title: "Twice"}, nil, nil)
	if err != nil || second.NodeID != first || second.Created || len(d.Admits) != before {
		t.Fatalf("second = %+v, err = %v, admits %d -> %d", second, err, before, len(d.Admits))
	}
	same(t, second.AttrOps, []chaosdial.Op{})
}

func TestCreateNoteHealsAnInterruptedMint(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	orphan := hex64("c")
	fixture.Seed(testNote, testBroken, orphan)
	r, err := CreateNote(bg(), fixture, scope, CreateNoteInput{Title: testBroken}, nil, nil)
	if err != nil || r.NodeID != orphan || r.Created {
		t.Fatalf("r = %+v, err = %v", r, err)
	}
	edges, _ := fixture.Edges(bg(), orphan)
	same(t, predicates(edges), []string{hasname, hastype, parent2})
}

func TestCreateNoteHonorsAParentOnTheDictionary(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	parent := hex64("e")
	fixture.Seed(testNote, "The Parent", parent)
	r, err := CreateNote(bg(), fixture, scope, CreateNoteInput{Title: "Child", Parent: &parent}, nil, nil)
	asserts.NoErr(t, err)
	same(t, valuesOf(t, fixture, r.NodeID, parent2), []string{parent})
	if len(fixture.Admits) != 1 {
		t.Fatalf("admits = %d", len(fixture.Admits))
	}
}

func TestCreateNoteRejectsBadParents(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	for parent, detail := range map[string]string{
		"not-hex":  "parent must be a 64-hex node token",
		hex64("a"): "parent " + hex64("a") + " is not on the node dictionary",
	} {
		_, err := CreateNote(bg(), d, scope, CreateNoteInput{Title: "X", Parent: new(parent)}, nil, nil)
		miss := asCreateMiss(t, err)
		if miss.Code != badArgs || miss.Detail != detail {
			t.Errorf("%s: %+v", parent, miss)
		}
	}
}

func TestCreateNoteRejectsBadTitlesAndTags(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	_, err := CreateNote(bg(), fixture, scope, CreateNoteInput{Title: "   "}, nil, nil)
	miss := asCreateMiss(t, err)
	if miss.Code != badArgs || miss.Detail != "title must be non-empty" {
		t.Errorf("title: %+v", miss)
	}
	_, err = CreateNote(bg(), fixture, scope, CreateNoteInput{Title: "ok", Tags: []string{"a", " "}}, nil, nil)
	miss = asCreateMiss(t, err)
	if miss.Detail != "tags must be non-empty strings" {
		t.Errorf("tags: %+v", miss)
	}
	_, err = CreateNote(bg(), fixture, scope, CreateNoteInput{Title: "Tagged note", Tags: []string{testA6d189}}, nil, nil)
	miss = asCreateMiss(t, err)
	if miss.Code != badArgs || miss.Detail != "tag #a6d189 is hex-color-shaped (rejected by the F11 hygiene rule)" {
		t.Errorf("junk: %+v", miss)
	}
	if miss.Error() != "bad_args: "+miss.Detail {
		t.Errorf("Error() = %q", miss.Error())
	}
}

func TestCreateNoteRefusesTheMintAndTheHeal(t *testing.T) {
	t.Parallel()
	f := chaosdial.NewFixture()
	parent := mintNote(t, f, "P", nil)
	refuse := func([]chaosdial.Op) (chaosdial.AdmitResult, bool) {
		return chaosdial.AdmitResult{Admitted: false, Minted: []string{}, Violations: []any{"no"}}, true
	}
	data := &admitStub{Fixture: f, fn: refuse}
	_, err := CreateNote(bg(), data, scope, CreateNoteInput{Title: "M", Parent: &parent}, nil, nil)
	miss := asCreateMiss(t, err)
	same(t, *miss, CreateNoteError{Code: admitRefused, Detail: "the gate refused the mint", Violations: []any{"no"}})

	for name, res := range map[string]chaosdial.AdmitResult{
		"refused with a token":  {Admitted: false, Minted: []string{strings.Repeat("t", 64)}},
		"admitted, none minted": {Admitted: true, Minted: []string{}},
		"admitted, two minted":  {Admitted: true, Minted: []string{hex64("a"), hex64("b")}},
	} {
		data.fn = func([]chaosdial.Op) (chaosdial.AdmitResult, bool) { return res, true }
		_, err = CreateNote(bg(), data, scope, CreateNoteInput{Title: "E", Parent: &parent}, nil, nil)
		refusal := asCreateMiss(t, err)
		if refusal.Code != admitRefused || refusal.Detail != "the gate refused the mint" {
			t.Errorf("%s: %+v", name, refusal)
		}
	}

	data.fn = func([]chaosdial.Op) (chaosdial.AdmitResult, bool) { return chaosdial.AdmitResult{}, false }
	_, err = data.Admit(bg(), []chaosdial.Op{chaosdial.OpCreate(testNote, "H")}, scope, nil)
	asserts.NoErr(t, err)
	data.fn = refuse
	_, err = CreateNote(bg(), data, scope, CreateNoteInput{Title: "H", Parent: &parent}, nil, nil)
	miss = asCreateMiss(t, err)
	if miss.Code != admitRefused || !strings.HasPrefix(miss.Detail, "the gate refused the healing edge batch for ") {
		t.Errorf("heal: %+v", miss)
	}
	same(t, miss.Violations, []any{"no"})
}

func TestCreateNoteSurfacesAGateRefusalVerbatim(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	violations := []any{map[string]any{testShape: testNote, "missing": []any{hasname}}}
	d.RefuseAll(violations)
	_, err := CreateNote(bg(), d, scope, CreateNoteInput{Title: "Refused"}, nil, nil)
	miss := asCreateMiss(t, err)
	if miss.Code != admitRefused {
		t.Fatalf("miss = %+v", miss)
	}
	same(t, miss.Violations, violations)
}

func TestCreateNoteHealRefusesWhenTheRootCannotBeMinted(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	fixture.Seed(testNote, testBroken, hex64("c"))
	fixture.RefuseAll([]any{"no"})
	_, err := CreateNote(bg(), fixture, scope, CreateNoteInput{Title: testBroken}, nil, nil)
	miss := asCreateMiss(t, err)
	if miss.Code != admitRefused || !strings.Contains(miss.Detail, "ensureNotesRoot") {
		t.Fatalf("miss = %+v", miss)
	}
	fixture.AcceptAll()
	_, err = CreateNote(bg(), fixture, scope, CreateNoteInput{Title: testBroken, Parent: new("not-hex")}, nil, nil)
	miss = asCreateMiss(t, err)
	if miss.Code != badArgs {
		t.Fatalf("miss = %+v", miss)
	}
}

func TestCreateNoteWillNotMintATwinOfASuppressedNote(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	ident := mintNote(t, fixture, "Hidden", nil)
	_, err := fixture.Admit(
		bg(),
		[]chaosdial.Op{chaosdial.OpAdd(ident, SuppressedPredicate, chaosdial.Literal(SuppressedValue))},
		scope,
		nil,
	)
	asserts.NoErr(t, err)
	_, err = CreateNote(bg(), fixture, scope, CreateNoteInput{Title: "Hidden"}, nil, nil)
	miss := asCreateMiss(t, err)
	if miss.Code != "suppressed_exists" || miss.NodeID != ident ||
		!strings.Contains(miss.Detail, "restore_note brings it back") {
		t.Fatalf("miss = %+v", miss)
	}
}

func TestCreateNoteBornBlockAndAttrs(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	attrs := []Attr{{sourcePath, "a/b.md"}, {mtime, "2026-01-01T00:00:00Z"}}
	createNoteResult, err := CreateNote(
		bg(),
		fixture,
		scope,
		CreateNoteInput{Title: "Born", Attrs: attrs},
		nil,
		&stubMinter{id: "7"},
	)
	if err != nil || !createNoteResult.Created || len(createNoteResult.AttrOps) != 2 {
		t.Fatalf("r = %+v, err = %v", createNoteResult, err)
	}
	mint := fixture.Admits[len(fixture.Admits)-1]
	same(t, opNames(mint.Ops), []string{
		testCreatenode, addedge, addedge, addedge, addedge, addedge,
		testCreatenode, addedge, addedge, addedge,
	})
	last := mint.Ops[len(mint.Ops)-1]
	if last["predicate"] != "tree_content" || last["to_blob"] != "7" {
		t.Fatalf("born block content = %v", last)
	}
	same(t, valuesOf(t, fixture, createNoteResult.NodeID, sourcePath), []string{"a/b.md"})
	again, _ := CreateNote(bg(), fixture, scope, CreateNoteInput{Title: "Born", Attrs: attrs}, nil, &stubMinter{id: "7"})
	if again.Created || len(again.AttrOps) != 0 {
		t.Fatalf("a reuse carries no attr ops: %+v", again)
	}
}

func TestCreateNoteMintFailureIsReturned(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	_, err := CreateNote(bg(), d, scope, CreateNoteInput{Title: "X"}, nil, &stubMinter{err: errFault})
	if !errors.Is(err, errFault) {
		t.Fatalf("error = %v", err)
	}
}

func typesOf(t *testing.T, d chaosdial.Dial, id string) []string {
	t.Helper()

	return valuesOf(t, d, id, hastype)
}

func TestCreateNoteType(t *testing.T) {
	t.Parallel()
	t.Run("defaults to Note", createTypeDefaultsToNote)
	t.Run("writes the named type and keeps the kind Note", createTypeWritesTheNamedType)
	t.Run("a re-run reuses the one node", createTypeAReRunReuses)
	t.Run("the heal path re-asserts the named type", createTypeTheHealPathRe)
}

func createTypeDefaultsToNote(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	same(t, typesOf(t, d, mintNote(t, d, "Plain", nil)), []string{testNote})
}

func createTypeWritesTheNamedType(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	createNoteResult, err := CreateNote(
		bg(),
		fixture,
		scope,
		CreateNoteInput{Title: "memory:m:x", Type: new("Memory")},
		nil,
		nil,
	)
	if err != nil || !createNoteResult.Created {
		t.Fatalf("r = %+v, err = %v", createNoteResult, err)
	}
	same(t, typesOf(t, fixture, createNoteResult.NodeID), []string{"Memory"})
	kinds := []any{}
	for _, a := range fixture.Admits {
		for _, o := range a.Ops {
			if o.Name() == testCreatenode && o["label"] == "memory:m:x" {
				kinds = append(kinds, o["kind"])
			}
		}
	}
	same(t, kinds, []any{testNote})
	found, _ := fixture.FindByName(bg(), testNote, "memory:m:x")
	same(t, found, []string{createNoteResult.NodeID})
}

func createTypeAReRunReuses(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	in := CreateNoteInput{Title: "memory:m:y", Type: new("Memory")}
	first, _ := CreateNote(bg(), d, scope, in, nil, nil)
	before := len(d.Admits)
	again, err := CreateNote(bg(), d, scope, in, nil, nil)
	if err != nil || again.NodeID != first.NodeID || again.Created || len(d.Admits) != before {
		t.Fatalf("again = %+v, err = %v", again, err)
	}
}

func createTypeTheHealPathRe(t *testing.T) {
	t.Parallel()
	data := chaosdial.NewFixture()
	orphan := hex64("e")
	data.Seed(testNote, "memory:m:z", orphan)
	_, err := CreateNote(bg(), data, scope, CreateNoteInput{Title: "memory:m:z", Type: new("Memory")}, nil, nil)
	asserts.NoErr(t, err)
	same(t, typesOf(t, data, orphan), []string{"Memory"})
}

func TestAMemoryTypedNodeIsNotANote(t *testing.T) {
	t.Parallel()
	memory := func(d chaosdial.Dial, title string) string {
		r, err := CreateNote(bg(), d, scope, CreateNoteInput{Title: title, Type: new("Memory")}, nil, nil)
		asserts.NoErr(t, err)

		return r.NodeID
	}
	t.Run("the inline-tag reconcile skips it", func(t *testing.T) {
		t.Parallel()
		d := chaosdial.NewFixture()
		store := NewFixtureTagStore()
		ident := memory(d, "memory:m:t")
		bodies := newMemBodies()
		_ = bodies.SaveBody(bg(), ident, []tree.SectionInput{{Text: "has #inline tags"}})
		got, ran, err := MaybeReconcileInlineTags(bg(), bodies, d, scope, store, ident)
		if err != nil || ran {
			t.Fatalf("got %+v, ran %v, err %v", got, ran, err)
		}
		rows, _ := store.ByNode(bg(), ident)
		same(t, rows, []TagRow{})
	})
	t.Run("set_properties accepts it but lands no tags", func(t *testing.T) {
		t.Parallel()
		d := chaosdial.NewFixture()
		store := NewFixtureTagStore()
		ident := memory(d, "memory:m:p")
		setPropertiesResult := setProps(t, d, store, SetPropertiesInput{
			ContainerID: ident,
			Properties:  []Property{prop("status", lit("x"))},
			Tags:        []string{"Interest/Health"},
		})
		same(t, setPropertiesResult.Added, []string{"status=x"})
		same(t, setPropertiesResult.TagsAdded, []string{})
		same(t, setPropertiesResult.TagsSkipped, []string{testInterestHealth})
		rows, _ := store.ByNode(bg(), ident)
		same(t, rows, []TagRow{})
	})
	t.Run("the hasType=Note extent leaves it out", func(t *testing.T) {
		t.Parallel()
		d := chaosdial.NewFixture()
		note := mintNote(t, d, "A note", nil)
		mem := memory(d, "memory:m:l")
		extent, _ := d.FindByValue(bg(), scope, hastype, testNote)
		if !slices.Contains(extent, note) || slices.Contains(extent, mem) {
			t.Fatalf("extent = %v", extent)
		}
	})
}

func TestTheTagPath(t *testing.T) {
	t.Parallel()
	t.Run("create_note writes explicit tags as edges and mirror rows", tagPathCreateNoteWritesExplicit)
	t.Run("inline reconcile adds, removes, never touches explicit", tagPathInlineReconcileAddsRemoves)
	t.Run("a no-op reconcile answers empty sets and admits nothing", tagPathANoOpReconcile)
	t.Run("a refused tag batch is a chaosdial.Error", tagPathARefusedTagBatch)
	t.Run("the body-write hook is kind-gated", tagPathTheBodyWriteHook)
	t.Run("list_by_tag and list_tags serve the read half", tagPathListByTagAnd)
	t.Run("list_by_tag hides suppressed notes unless asked", tagPathListByTagHides)
	t.Run("list_tags returns the store's failure", tagPathListTagsReturnsThe)
}

func tagPathCreateNoteWritesExplicit(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	createNoteResult, err := CreateNote(
		bg(),
		fixture,
		scope,
		CreateNoteInput{Title: "Tagged", Tags: []string{"#Journal", "brain-soup"}},
		store,
		nil,
	)
	asserts.NoErr(t, err)
	same(t, valuesOf(t, fixture, createNoteResult.NodeID, HasTag), []string{testBrainSoup, testJournal})
	rows, _ := store.ByNode(bg(), createNoteResult.NodeID)
	same(t, rows, []TagRow{{testBrainSoup, SourceExplicit}, {testJournal, SourceExplicit}})
}

func tagPathInlineReconcileAddsRemoves(t *testing.T) {
	t.Parallel()
	data := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	createNoteResult, _ := CreateNote(
		bg(),
		data,
		scope,
		CreateNoteInput{Title: "R", Tags: []string{testJournal}},
		store,
		nil,
	)
	for _, inline := range [][]string{{"#a", "#b"}, {"#b", "#c"}} {
		_, err := ReconcileNoteTags(bg(), data, scope, store, createNoteResult.NodeID, TagNext{Inline: inline})
		asserts.NoErr(t, err)
	}
	same(t, valuesOf(t, data, createNoteResult.NodeID, HasTag), []string{"#b", "#c", testJournal})
}

func tagPathANoOpReconcile(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	id := mintNote(t, d, "N", store)
	before := len(d.Admits)
	got, err := ReconcileNoteTags(bg(), d, scope, store, id, TagNext{Inline: []string{}})
	if err != nil || len(d.Admits) != before {
		t.Fatalf("err = %v", err)
	}
	same(t, got, TagReconcile{Added: []string{}, Removed: []string{}})
}

func tagPathARefusedTagBatch(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	ident := mintNote(t, d, "N", store)
	d.RefuseAll([]any{"no"})
	_, err := ReconcileNoteTags(bg(), d, scope, store, ident, TagNext{Explicit: []string{"#a"}})
	var ce *chaosdial.Error
	if !errors.As(err, &ce) || ce.Code != chaosdial.CodeAdmitRefused ||
		!strings.Contains(ce.Msg, "refused the tag batch") {
		t.Fatalf("err = %v", err)
	}
	same(t, ce.Violations, []any{"no"})
	rows, _ := store.ByNode(bg(), ident)
	same(t, rows, []TagRow{})
}

func tagPathTheBodyWriteHook(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	bodies := newMemBodies()
	ident := mintNote(t, fixture, "N", store)
	_ = bodies.SaveBody(bg(), ident, []tree.SectionInput{{Text: "hello #tagme"}})
	got, _, err := MaybeReconcileInlineTags(bg(), bodies, fixture, scope, store, ident)
	asserts.NoErr(t, err)
	same(t, got.Added, []string{"#tagme"})
	same(t, valuesOf(t, fixture, ident, HasTag), []string{"#tagme"})
	work := hex64("a")
	_ = bodies.SaveBody(bg(), work, []tree.SectionInput{{Text: "work prose #never"}})
	got, ran, err := MaybeReconcileInlineTags(bg(), bodies, fixture, scope, store, work)
	edges, _ := fixture.Edges(bg(), work)
	if ran || err != nil || len(edges) != 0 {
		t.Fatalf("got %+v, ran %v, err %v, edges %v", got, ran, err, edges)
	}
}

func tagPathListByTagAnd(t *testing.T) {
	t.Parallel()
	d := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	arg, _ := CreateNote(bg(), d, scope, CreateNoteInput{Title: "A", Tags: []string{"#x"}}, store, nil)
	b, _ := CreateNote(bg(), d, scope, CreateNoteInput{Title: "B", Tags: []string{"#x", "#y"}}, store, nil)
	got, err := ListByTag(bg(), d, scope, "X", false)
	asserts.NoErr(t, err)
	same(t, got, TaggedNotes{Tag: "#x", NodeIDs: []string{arg.NodeID, b.NodeID}})
	tags, err := ListTags(bg(), store, nil)
	asserts.NoErr(t, err)
	same(t, tags, TagList{Tags: []TagCount{{"#x", 2}, {"#y", 1}}})
}

func tagPathListByTagHides(t *testing.T) {
	t.Parallel()
	data := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	arg, _ := CreateNote(bg(), data, scope, CreateNoteInput{Title: "A", Tags: []string{"#x"}}, store, nil)
	buf, _ := CreateNote(bg(), data, scope, CreateNoteInput{Title: "B", Tags: []string{"#x"}}, store, nil)
	_, err := data.Admit(
		bg(),
		[]chaosdial.Op{chaosdial.OpAdd(buf.NodeID, SuppressedPredicate, chaosdial.Literal(SuppressedValue))},
		scope,
		nil,
	)
	asserts.NoErr(t, err)
	hidden, _ := ListByTag(bg(), data, scope, "#x", false)
	same(t, hidden.NodeIDs, []string{arg.NodeID})
	all, _ := ListByTag(bg(), data, scope, "#x", true)
	same(t, all.NodeIDs, []string{arg.NodeID, buf.NodeID})
	counts, _ := ListTags(bg(), store, IDSet{buf.NodeID: {}})
	same(t, counts.Tags, []TagCount{{"#x", 1}})
}

func tagPathListTagsReturnsThe(t *testing.T) {
	t.Parallel()
	_, err := ListTags(bg(), distinctErrStore{NewFixtureTagStore()}, nil)
	if !errors.Is(err, errFault) {
		t.Fatalf("err = %v", err)
	}
}

func TestAnArchivedNoteGetsNoInlineTags(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	bodies := newMemBodies()
	mint := func(label string, archived bool) string {
		ops := []chaosdial.Op{
			chaosdial.OpCreate(testNote, label),
			chaosdial.OpAdd(label, hastype, chaosdial.Literal(testNote)),
		}
		if archived {
			ops = append(ops, chaosdial.OpAdd(label, "isArchived", chaosdial.Literal("true")))
		}
		res, err := fixture.Admit(bg(), ops, scope, nil)
		if err != nil || len(res.Minted) == 0 {
			t.Fatalf("mint %q: %v", label, err)
		}

		return res.Minted[0]
	}
	archived := mint(`F:\OneDrive :: unchroot.c.txt`, true)
	live := mint("Brain Soup/Idea.md", false)
	_ = bodies.SaveBody(bg(), archived, []tree.SectionInput{{Text: "#include <stdio.h>\n#ifdef X\n#endif"}})
	_ = bodies.SaveBody(bg(), live, []tree.SectionInput{{Text: "prose #brain-soup"}})
	for _, id := range []string{archived, live} {
		_, _, err := MaybeReconcileInlineTags(bg(), bodies, fixture, scope, store, id)
		asserts.NoErr(t, err)
	}
	rows, _ := store.ByNode(bg(), archived)
	same(t, rows, []TagRow{})
	same(t, valuesOf(t, fixture, archived, HasTag), []string{})
	rows, _ = store.ByNode(bg(), live)
	same(t, rows, []TagRow{{testBrainSoup, SourceInline}})
}

func TestArchivedEdges(t *testing.T) {
	t.Parallel()
	edge := func(p, v string, isNode bool) []chaosdial.NodeEdge {
		return []chaosdial.NodeEdge{{Predicate: p, Value: v, IsNode: isNode}}
	}
	if !ArchivedEdges(edge("isArchived", "true", false)) {
		t.Error("the literal true archives")
	}
	for name, edges := range map[string][]chaosdial.NodeEdge{
		"false":       edge("isArchived", "false", false),
		"node-valued": edge("isArchived", "true", true),
		testOther:     edge("published", "true", false),
		"none":        nil,
	} {
		if ArchivedEdges(edges) {
			t.Errorf("%s does not archive", name)
		}
	}
}

func TestMaybeReconcileInlineTagsFailures(t *testing.T) {
	t.Parallel()
	var ident string
	var bodies *memBodies
	build := func() *chaosdial.Fixture {
		f := chaosdial.NewFixture()
		ident = mintNote(t, f, "N", nil)
		bodies = newMemBodies()
		_ = bodies.SaveBody(bg(), ident, []tree.SectionInput{{Text: "#a"}})

		return f
	}
	sweepFaults(t, build, func(d *faultDial) error {
		_, _, err := MaybeReconcileInlineTags(bg(), bodies, d, scope, NewFixtureTagStore(), ident)

		return err
	})
	fixture := build()
	bodies.failRead = true
	_, _, err := MaybeReconcileInlineTags(bg(), bodies, fixture, scope, NewFixtureTagStore(), ident)
	if !errors.Is(err, errFault) {
		t.Fatalf("a body read failure is returned: %v", err)
	}
	fixture = build()
	sweepTagFaults(t, func() TagStore { return NewFixtureTagStore() }, func(ts TagStore) error {
		_, _, err := MaybeReconcileInlineTags(bg(), bodies, fixture, scope, ts, ident)

		return err
	})
}

func TestReconcileNoteTagsFaults(t *testing.T) {
	t.Parallel()
	var ident string
	var store *FixtureTagStore
	build := func() *chaosdial.Fixture {
		fixture := chaosdial.NewFixture()
		store = NewFixtureTagStore()
		ident = mintNote(t, fixture, "N", store)
		_, err := ReconcileNoteTags(bg(), fixture, scope, store, ident, TagNext{Inline: []string{"#old"}})
		asserts.NoErr(t, err)

		return fixture
	}
	sweepFaults(t, build, func(d *faultDial) error {
		_, err := ReconcileNoteTags(bg(), d, scope, store, ident, TagNext{Inline: []string{"#new"}})

		return err
	})
	var data *chaosdial.Fixture
	setup := func() TagStore {
		data = build()

		return store
	}
	sweepTagFaults(t, setup, func(ts TagStore) error {
		_, err := ReconcileNoteTags(bg(), data, scope, ts, ident, TagNext{Inline: []string{"#new"}})

		return err
	})
}

func TestCreateNoteDialFaults(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		build func() *chaosdial.Fixture
		in    func() CreateNoteInput
	}{
		"a fresh mint": {
			build: chaosdial.NewFixture,
			in: func() CreateNoteInput {
				return CreateNoteInput{Title: "N", Tags: []string{"a"}, Attrs: []Attr{{"p", "v"}}}
			},
		},
		"a mint under a parent": {
			build: func() *chaosdial.Fixture {
				f := chaosdial.NewFixture()
				f.Seed(testNote, "P", hex64("e"))

				return f
			},
			in: func() CreateNoteInput { return CreateNoteInput{Title: "N", Parent: new(hex64("e"))} },
		},
		"a heal": {
			build: func() *chaosdial.Fixture {
				f := chaosdial.NewFixture()
				f.Seed(testNote, testBroken, hex64("c"))

				return f
			},
			in: func() CreateNoteInput { return CreateNoteInput{Title: testBroken, Tags: []string{"a"}} },
		},
		"a reuse": {
			build: func() *chaosdial.Fixture {
				f := chaosdial.NewFixture()
				mintNote(t, f, "Here", nil)

				return f
			},
			in: func() CreateNoteInput { return CreateNoteInput{Title: "Here", Tags: []string{"a"}} },
		},
	}
	for name, client := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sweepFaults(t, client.build, func(d *faultDial) error {
				_, err := CreateNote(bg(), d, scope, client.in(), NewFixtureTagStore(), nil)

				return err
			})
			var fixture *chaosdial.Fixture
			sweepTagFaults(t, func() TagStore {
				fixture = client.build()

				return NewFixtureTagStore()
			}, func(ts TagStore) error {
				_, err := CreateNote(bg(), fixture, scope, client.in(), ts, nil)

				return err
			})
		})
	}
}

func TestListByTagDialFaults(t *testing.T) {
	t.Parallel()
	build := func() *chaosdial.Fixture {
		f := chaosdial.NewFixture()
		mintNote(t, f, "A", nil)

		return f
	}
	sweepFaults(t, build, func(d *faultDial) error {
		_, err := ListByTag(bg(), d, scope, "#x", false)

		return err
	})
}

const testCreatenode = "createNode"

const testBroken = "Broken"

const testA6d189 = "#a6d189"

const testShape = "shape"

const testInterestHealth = "#interest/health"

const testBrainSoup = "#brain-soup"

const testJournal = "#journal"

const testOther = "other"
