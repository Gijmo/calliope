package notes

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/tree"
)

func opNames(ops []chaosdial.Op) []string {
	out := []string{}
	for _, o := range ops {
		out = append(out, o.Name())
	}
	return out
}

func predicates(edges []chaosdial.NodeEdge) []string {
	out := []string{}
	for _, e := range edges {
		out = append(out, e.Predicate)
	}
	return out
}

func TestCreateNoteMintsInOneAdmit(t *testing.T) {
	d := chaosdial.NewFixture()
	r, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "My Note"}, nil, nil)
	if err != nil || !r.Created {
		t.Fatalf("r = %+v, err = %v", r, err)
	}
	if len(d.Admits) != 3 {
		t.Fatalf("admits = %d, want root mint, root edges, note mint", len(d.Admits))
	}
	mint := d.Admits[2]
	same(t, opNames(mint.Ops), []string{"createNode", "addEdge", "addEdge", "addEdge"})
	same(t, []any{mint.Ops[1]["predicate"], mint.Ops[2]["predicate"], mint.Ops[3]["predicate"]}, []any{"hasName", "hasType", "parent"})
	root, _ := d.FindByName(bg, chaosdial.NoteRootKind, chaosdial.NoteRootLabel)
	if mint.Ops[3]["to_node"] != root[0] || mint.Scope != scope {
		t.Fatalf("parent op = %v, scope %q", mint.Ops[3], mint.Scope)
	}
	edges, _ := d.Edges(bg, r.NodeID)
	same(t, predicates(edges), []string{"hasName", "hasType", "parent"})
	same(t, r.AttrOps, []chaosdial.Op{})
}

func TestCreateNoteIsIdempotent(t *testing.T) {
	d := chaosdial.NewFixture()
	first := mintNote(t, d, "Twice", nil)
	before := len(d.Admits)
	second, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "Twice"}, nil, nil)
	if err != nil || second.NodeID != first || second.Created || len(d.Admits) != before {
		t.Fatalf("second = %+v, err = %v, admits %d -> %d", second, err, before, len(d.Admits))
	}
	same(t, second.AttrOps, []chaosdial.Op{})
}

func TestCreateNoteHealsAnInterruptedMint(t *testing.T) {
	d := chaosdial.NewFixture()
	orphan := hex64("c")
	d.Seed("Note", "Broken", orphan)
	r, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "Broken"}, nil, nil)
	if err != nil || r.NodeID != orphan || r.Created {
		t.Fatalf("r = %+v, err = %v", r, err)
	}
	edges, _ := d.Edges(bg, orphan)
	same(t, predicates(edges), []string{"hasName", "hasType", "parent"})
}

func TestCreateNoteHonorsAParentOnTheDictionary(t *testing.T) {
	d := chaosdial.NewFixture()
	parent := hex64("e")
	d.Seed("Note", "The Parent", parent)
	r, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "Child", Parent: &parent}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	same(t, valuesOf(t, d, r.NodeID, "parent"), []string{parent})
	if len(d.Admits) != 1 {
		t.Fatalf("admits = %d", len(d.Admits))
	}
}

func TestCreateNoteRejectsBadParents(t *testing.T) {
	d := chaosdial.NewFixture()
	for parent, detail := range map[string]string{
		"not-hex":  "parent must be a 64-hex node token",
		hex64("a"): "parent " + hex64("a") + " is not on the node dictionary",
	} {
		_, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "X", Parent: ptr(parent)}, nil, nil)
		if miss := asCreateMiss(t, err); miss.Code != "bad_args" || miss.Detail != detail {
			t.Errorf("%s: %+v", parent, miss)
		}
	}
}

func TestCreateNoteRejectsBadTitlesAndTags(t *testing.T) {
	d := chaosdial.NewFixture()
	_, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "   "}, nil, nil)
	if miss := asCreateMiss(t, err); miss.Code != "bad_args" || miss.Detail != "title must be non-empty" {
		t.Errorf("title: %+v", miss)
	}
	_, err = CreateNote(bg, d, scope, CreateNoteInput{Title: "ok", Tags: []string{"a", " "}}, nil, nil)
	if miss := asCreateMiss(t, err); miss.Detail != "tags must be non-empty strings" {
		t.Errorf("tags: %+v", miss)
	}
	_, err = CreateNote(bg, d, scope, CreateNoteInput{Title: "Tagged note", Tags: []string{"#a6d189"}}, nil, nil)
	miss := asCreateMiss(t, err)
	if miss.Code != "bad_args" || miss.Detail != "tag #a6d189 is hex-color-shaped (rejected by the F11 hygiene rule)" {
		t.Errorf("junk: %+v", miss)
	}
	if miss.Error() != "bad_args: "+miss.Detail {
		t.Errorf("Error() = %q", miss.Error())
	}
}

func TestCreateNoteRefusesTheMintAndTheHeal(t *testing.T) {
	f := chaosdial.NewFixture()
	parent := mintNote(t, f, "P", nil)
	refuse := func([]chaosdial.Op) (chaosdial.AdmitResult, bool) {
		return chaosdial.AdmitResult{Admitted: false, Minted: []string{}, Violations: []any{"no"}}, true
	}
	d := &admitStub{Fixture: f, fn: refuse}
	_, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "M", Parent: &parent}, nil, nil)
	miss := asCreateMiss(t, err)
	same(t, *miss, CreateNoteError{Code: "admit_refused", Detail: "the gate refused the mint", Violations: []any{"no"}})

	for name, res := range map[string]chaosdial.AdmitResult{
		"refused with a token":  {Admitted: false, Minted: []string{strings.Repeat("t", 64)}},
		"admitted, none minted": {Admitted: true, Minted: []string{}},
		"admitted, two minted":  {Admitted: true, Minted: []string{hex64("a"), hex64("b")}},
	} {
		d.fn = func([]chaosdial.Op) (chaosdial.AdmitResult, bool) { return res, true }
		_, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "E", Parent: &parent}, nil, nil)
		if miss := asCreateMiss(t, err); miss.Code != "admit_refused" || miss.Detail != "the gate refused the mint" {
			t.Errorf("%s: %+v", name, miss)
		}
	}

	d.fn = func([]chaosdial.Op) (chaosdial.AdmitResult, bool) { return chaosdial.AdmitResult{}, false }
	if _, err := d.Admit(bg, []chaosdial.Op{chaosdial.OpCreate("Note", "H")}, scope, nil); err != nil {
		t.Fatal(err)
	}
	d.fn = refuse
	_, err = CreateNote(bg, d, scope, CreateNoteInput{Title: "H", Parent: &parent}, nil, nil)
	miss = asCreateMiss(t, err)
	if miss.Code != "admit_refused" || !strings.HasPrefix(miss.Detail, "the gate refused the healing edge batch for ") {
		t.Errorf("heal: %+v", miss)
	}
	same(t, miss.Violations, []any{"no"})
}

func TestCreateNoteSurfacesAGateRefusalVerbatim(t *testing.T) {
	d := chaosdial.NewFixture()
	violations := []any{map[string]any{"shape": "Note", "missing": []any{"hasName"}}}
	d.RefuseAll(violations)
	_, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "Refused"}, nil, nil)
	miss := asCreateMiss(t, err)
	if miss.Code != "admit_refused" {
		t.Fatalf("miss = %+v", miss)
	}
	same(t, miss.Violations, violations)
}

func TestCreateNoteHealRefusesWhenTheRootCannotBeMinted(t *testing.T) {
	d := chaosdial.NewFixture()
	d.Seed("Note", "Broken", hex64("c"))
	d.RefuseAll([]any{"no"})
	_, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "Broken"}, nil, nil)
	if miss := asCreateMiss(t, err); miss.Code != "admit_refused" || !strings.Contains(miss.Detail, "ensureNotesRoot") {
		t.Fatalf("miss = %+v", miss)
	}
	d.AcceptAll()
	_, err = CreateNote(bg, d, scope, CreateNoteInput{Title: "Broken", Parent: ptr("not-hex")}, nil, nil)
	if miss := asCreateMiss(t, err); miss.Code != "bad_args" {
		t.Fatalf("miss = %+v", miss)
	}
}

func TestCreateNoteWillNotMintATwinOfASuppressedNote(t *testing.T) {
	d := chaosdial.NewFixture()
	id := mintNote(t, d, "Hidden", nil)
	if _, err := d.Admit(bg, []chaosdial.Op{chaosdial.OpAdd(id, SuppressedPredicate, chaosdial.Literal(SuppressedValue))}, scope, nil); err != nil {
		t.Fatal(err)
	}
	_, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "Hidden"}, nil, nil)
	miss := asCreateMiss(t, err)
	if miss.Code != "suppressed_exists" || miss.NodeID != id || !strings.Contains(miss.Detail, "restore_note brings it back") {
		t.Fatalf("miss = %+v", miss)
	}
}

func TestCreateNoteBornBlockAndAttrs(t *testing.T) {
	d := chaosdial.NewFixture()
	attrs := []Attr{{"source_path", "a/b.md"}, {"mtime", "2026-01-01T00:00:00Z"}}
	r, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "Born", Attrs: attrs}, nil, &stubMinter{id: "7"})
	if err != nil || !r.Created || len(r.AttrOps) != 2 {
		t.Fatalf("r = %+v, err = %v", r, err)
	}
	mint := d.Admits[len(d.Admits)-1]
	same(t, opNames(mint.Ops), []string{
		"createNode", "addEdge", "addEdge", "addEdge", "addEdge", "addEdge",
		"createNode", "addEdge", "addEdge", "addEdge",
	})
	last := mint.Ops[len(mint.Ops)-1]
	if last["predicate"] != "tree_content" || last["to_blob"] != "7" {
		t.Fatalf("born block content = %v", last)
	}
	same(t, valuesOf(t, d, r.NodeID, "source_path"), []string{"a/b.md"})
	again, _ := CreateNote(bg, d, scope, CreateNoteInput{Title: "Born", Attrs: attrs}, nil, &stubMinter{id: "7"})
	if again.Created || len(again.AttrOps) != 0 {
		t.Fatalf("a reuse carries no attr ops: %+v", again)
	}
}

func TestCreateNoteMintFailureIsReturned(t *testing.T) {
	d := chaosdial.NewFixture()
	_, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "X"}, nil, &stubMinter{err: errFault})
	if !errors.Is(err, errFault) {
		t.Fatalf("error = %v", err)
	}
}

func typesOf(t *testing.T, d chaosdial.Dial, id string) []string {
	return valuesOf(t, d, id, "hasType")
}

func TestCreateNoteType(t *testing.T) {
	t.Run("defaults to Note", func(t *testing.T) {
		d := chaosdial.NewFixture()
		same(t, typesOf(t, d, mintNote(t, d, "Plain", nil)), []string{"Note"})
	})
	t.Run("writes the named type and keeps the kind Note", func(t *testing.T) {
		d := chaosdial.NewFixture()
		r, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "memory:m:x", Type: ptr("Memory")}, nil, nil)
		if err != nil || !r.Created {
			t.Fatalf("r = %+v, err = %v", r, err)
		}
		same(t, typesOf(t, d, r.NodeID), []string{"Memory"})
		kinds := []any{}
		for _, a := range d.Admits {
			for _, o := range a.Ops {
				if o.Name() == "createNode" && o["label"] == "memory:m:x" {
					kinds = append(kinds, o["kind"])
				}
			}
		}
		same(t, kinds, []any{"Note"})
		found, _ := d.FindByName(bg, "Note", "memory:m:x")
		same(t, found, []string{r.NodeID})
	})
	t.Run("a re-run reuses the one node", func(t *testing.T) {
		d := chaosdial.NewFixture()
		in := CreateNoteInput{Title: "memory:m:y", Type: ptr("Memory")}
		first, _ := CreateNote(bg, d, scope, in, nil, nil)
		before := len(d.Admits)
		again, err := CreateNote(bg, d, scope, in, nil, nil)
		if err != nil || again.NodeID != first.NodeID || again.Created || len(d.Admits) != before {
			t.Fatalf("again = %+v, err = %v", again, err)
		}
	})
	t.Run("the heal path re-asserts the named type", func(t *testing.T) {
		d := chaosdial.NewFixture()
		orphan := hex64("e")
		d.Seed("Note", "memory:m:z", orphan)
		if _, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "memory:m:z", Type: ptr("Memory")}, nil, nil); err != nil {
			t.Fatal(err)
		}
		same(t, typesOf(t, d, orphan), []string{"Memory"})
	})
}

func TestAMemoryTypedNodeIsNotANote(t *testing.T) {
	memory := func(d chaosdial.Dial, title string) string {
		r, err := CreateNote(bg, d, scope, CreateNoteInput{Title: title, Type: ptr("Memory")}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r.NodeID
	}
	t.Run("the inline-tag reconcile skips it", func(t *testing.T) {
		d := chaosdial.NewFixture()
		store := NewFixtureTagStore()
		id := memory(d, "memory:m:t")
		bodies := newMemBodies()
		_ = bodies.SaveBody(bg, id, []tree.SectionInput{{Text: "has #inline tags"}})
		got, err := MaybeReconcileInlineTags(bg, bodies, d, scope, store, id)
		if err != nil || got != nil {
			t.Fatalf("got %+v, err %v", got, err)
		}
		rows, _ := store.ByNode(bg, id)
		same(t, rows, []TagRow{})
	})
	t.Run("set_properties accepts it but lands no tags", func(t *testing.T) {
		d := chaosdial.NewFixture()
		store := NewFixtureTagStore()
		id := memory(d, "memory:m:p")
		r := setProps(t, d, store, SetPropertiesInput{
			ContainerID: id,
			Properties:  []Property{prop("status", lit("x"))},
			Tags:        []string{"Interest/Health"},
		})
		same(t, r.Added, []string{"status=x"})
		same(t, r.TagsAdded, []string{})
		same(t, r.TagsSkipped, []string{"#interest/health"})
		rows, _ := store.ByNode(bg, id)
		same(t, rows, []TagRow{})
	})
	t.Run("the hasType=Note extent leaves it out", func(t *testing.T) {
		d := chaosdial.NewFixture()
		note := mintNote(t, d, "A note", nil)
		mem := memory(d, "memory:m:l")
		extent, _ := d.FindByValue(bg, scope, "hasType", "Note")
		if !slices.Contains(extent, note) || slices.Contains(extent, mem) {
			t.Fatalf("extent = %v", extent)
		}
	})
}

func TestTheTagPath(t *testing.T) {
	t.Run("create_note writes explicit tags as edges and mirror rows", func(t *testing.T) {
		d := chaosdial.NewFixture()
		store := NewFixtureTagStore()
		r, err := CreateNote(bg, d, scope, CreateNoteInput{Title: "Tagged", Tags: []string{"#Journal", "brain-soup"}}, store, nil)
		if err != nil {
			t.Fatal(err)
		}
		same(t, valuesOf(t, d, r.NodeID, HasTag), []string{"#brain-soup", "#journal"})
		rows, _ := store.ByNode(bg, r.NodeID)
		same(t, rows, []TagRow{{"#brain-soup", SourceExplicit}, {"#journal", SourceExplicit}})
	})
	t.Run("inline reconcile adds, removes, never touches explicit", func(t *testing.T) {
		d := chaosdial.NewFixture()
		store := NewFixtureTagStore()
		r, _ := CreateNote(bg, d, scope, CreateNoteInput{Title: "R", Tags: []string{"#journal"}}, store, nil)
		for _, inline := range [][]string{{"#a", "#b"}, {"#b", "#c"}} {
			if _, err := ReconcileNoteTags(bg, d, scope, store, r.NodeID, TagNext{Inline: inline}); err != nil {
				t.Fatal(err)
			}
		}
		same(t, valuesOf(t, d, r.NodeID, HasTag), []string{"#b", "#c", "#journal"})
	})
	t.Run("a no-op reconcile answers empty sets and admits nothing", func(t *testing.T) {
		d := chaosdial.NewFixture()
		store := NewFixtureTagStore()
		id := mintNote(t, d, "N", store)
		before := len(d.Admits)
		got, err := ReconcileNoteTags(bg, d, scope, store, id, TagNext{Inline: []string{}})
		if err != nil || len(d.Admits) != before {
			t.Fatalf("err = %v", err)
		}
		same(t, got, TagReconcile{Added: []string{}, Removed: []string{}})
	})
	t.Run("a refused tag batch is a chaosdial.Error", func(t *testing.T) {
		d := chaosdial.NewFixture()
		store := NewFixtureTagStore()
		id := mintNote(t, d, "N", store)
		d.RefuseAll([]any{"no"})
		_, err := ReconcileNoteTags(bg, d, scope, store, id, TagNext{Explicit: []string{"#a"}})
		var ce *chaosdial.Error
		if !errors.As(err, &ce) || ce.Code != chaosdial.CodeAdmitRefused || !strings.Contains(ce.Msg, "refused the tag batch") {
			t.Fatalf("err = %v", err)
		}
		same(t, ce.Violations, []any{"no"})
		rows, _ := store.ByNode(bg, id)
		same(t, rows, []TagRow{})
	})
	t.Run("the body-write hook is kind-gated", func(t *testing.T) {
		d := chaosdial.NewFixture()
		store := NewFixtureTagStore()
		bodies := newMemBodies()
		id := mintNote(t, d, "N", store)
		_ = bodies.SaveBody(bg, id, []tree.SectionInput{{Text: "hello #tagme"}})
		got, err := MaybeReconcileInlineTags(bg, bodies, d, scope, store, id)
		if err != nil {
			t.Fatal(err)
		}
		same(t, got.Added, []string{"#tagme"})
		same(t, valuesOf(t, d, id, HasTag), []string{"#tagme"})
		work := hex64("a")
		_ = bodies.SaveBody(bg, work, []tree.SectionInput{{Text: "work prose #never"}})
		got, err = MaybeReconcileInlineTags(bg, bodies, d, scope, store, work)
		edges, _ := d.Edges(bg, work)
		if got != nil || err != nil || len(edges) != 0 {
			t.Fatalf("got %+v, err %v, edges %v", got, err, edges)
		}
	})
	t.Run("list_by_tag and list_tags serve the read half", func(t *testing.T) {
		d := chaosdial.NewFixture()
		store := NewFixtureTagStore()
		a, _ := CreateNote(bg, d, scope, CreateNoteInput{Title: "A", Tags: []string{"#x"}}, store, nil)
		b, _ := CreateNote(bg, d, scope, CreateNoteInput{Title: "B", Tags: []string{"#x", "#y"}}, store, nil)
		got, err := ListByTag(bg, d, scope, "X", false)
		if err != nil {
			t.Fatal(err)
		}
		same(t, got, TaggedNotes{Tag: "#x", NodeIDs: []string{a.NodeID, b.NodeID}})
		tags, err := ListTags(bg, store, nil)
		if err != nil {
			t.Fatal(err)
		}
		same(t, tags, TagList{Tags: []TagCount{{"#x", 2}, {"#y", 1}}})
	})
	t.Run("list_by_tag hides suppressed notes unless asked", func(t *testing.T) {
		d := chaosdial.NewFixture()
		store := NewFixtureTagStore()
		a, _ := CreateNote(bg, d, scope, CreateNoteInput{Title: "A", Tags: []string{"#x"}}, store, nil)
		b, _ := CreateNote(bg, d, scope, CreateNoteInput{Title: "B", Tags: []string{"#x"}}, store, nil)
		if _, err := d.Admit(bg, []chaosdial.Op{chaosdial.OpAdd(b.NodeID, SuppressedPredicate, chaosdial.Literal(SuppressedValue))}, scope, nil); err != nil {
			t.Fatal(err)
		}
		hidden, _ := ListByTag(bg, d, scope, "#x", false)
		same(t, hidden.NodeIDs, []string{a.NodeID})
		all, _ := ListByTag(bg, d, scope, "#x", true)
		same(t, all.NodeIDs, []string{a.NodeID, b.NodeID})
		counts, _ := ListTags(bg, store, IDSet{b.NodeID: {}})
		same(t, counts.Tags, []TagCount{{"#x", 1}})
	})
	t.Run("list_tags returns the store's failure", func(t *testing.T) {
		if _, err := ListTags(bg, distinctErrStore{NewFixtureTagStore()}, nil); !errors.Is(err, errFault) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestAnArchivedNoteGetsNoInlineTags(t *testing.T) {
	d := chaosdial.NewFixture()
	store := NewFixtureTagStore()
	bodies := newMemBodies()
	mint := func(label string, archived bool) string {
		ops := []chaosdial.Op{
			chaosdial.OpCreate("Note", label),
			chaosdial.OpAdd(label, "hasType", chaosdial.Literal("Note")),
		}
		if archived {
			ops = append(ops, chaosdial.OpAdd(label, "isArchived", chaosdial.Literal("true")))
		}
		res, err := d.Admit(bg, ops, scope, nil)
		if err != nil || len(res.Minted) == 0 {
			t.Fatalf("mint %q: %v", label, err)
		}
		return res.Minted[0]
	}
	archived := mint(`F:\OneDrive :: unchroot.c.txt`, true)
	live := mint("Brain Soup/Idea.md", false)
	_ = bodies.SaveBody(bg, archived, []tree.SectionInput{{Text: "#include <stdio.h>\n#ifdef X\n#endif"}})
	_ = bodies.SaveBody(bg, live, []tree.SectionInput{{Text: "prose #brain-soup"}})
	for _, id := range []string{archived, live} {
		if _, err := MaybeReconcileInlineTags(bg, bodies, d, scope, store, id); err != nil {
			t.Fatal(err)
		}
	}
	rows, _ := store.ByNode(bg, archived)
	same(t, rows, []TagRow{})
	same(t, valuesOf(t, d, archived, HasTag), []string{})
	rows, _ = store.ByNode(bg, live)
	same(t, rows, []TagRow{{"#brain-soup", SourceInline}})
}

func TestArchivedEdges(t *testing.T) {
	edge := func(p, v string, isNode bool) []chaosdial.NodeEdge {
		return []chaosdial.NodeEdge{{Predicate: p, Value: v, IsNode: isNode}}
	}
	if !ArchivedEdges(edge("isArchived", "true", false)) {
		t.Error("the literal true archives")
	}
	for name, edges := range map[string][]chaosdial.NodeEdge{
		"false":       edge("isArchived", "false", false),
		"node-valued": edge("isArchived", "true", true),
		"other":       edge("published", "true", false),
		"none":        nil,
	} {
		if ArchivedEdges(edges) {
			t.Errorf("%s does not archive", name)
		}
	}
}

func TestMaybeReconcileInlineTagsFailures(t *testing.T) {
	var id string
	var bodies *memBodies
	build := func() *chaosdial.Fixture {
		f := chaosdial.NewFixture()
		id = mintNote(t, f, "N", nil)
		bodies = newMemBodies()
		_ = bodies.SaveBody(bg, id, []tree.SectionInput{{Text: "#a"}})
		return f
	}
	sweepFaults(t, build, func(d *faultDial) error {
		_, err := MaybeReconcileInlineTags(bg, bodies, d, scope, NewFixtureTagStore(), id)
		return err
	})
	f := build()
	bodies.failRead = true
	if _, err := MaybeReconcileInlineTags(bg, bodies, f, scope, NewFixtureTagStore(), id); !errors.Is(err, errFault) {
		t.Fatalf("a body read failure is returned: %v", err)
	}
	f = build()
	sweepTagFaults(t, func() TagStore { return NewFixtureTagStore() }, func(ts TagStore) error {
		_, err := MaybeReconcileInlineTags(bg, bodies, f, scope, ts, id)
		return err
	})
}

func TestReconcileNoteTagsFaults(t *testing.T) {
	var id string
	var store *FixtureTagStore
	build := func() *chaosdial.Fixture {
		f := chaosdial.NewFixture()
		store = NewFixtureTagStore()
		id = mintNote(t, f, "N", store)
		if _, err := ReconcileNoteTags(bg, f, scope, store, id, TagNext{Inline: []string{"#old"}}); err != nil {
			t.Fatal(err)
		}
		return f
	}
	sweepFaults(t, build, func(d *faultDial) error {
		_, err := ReconcileNoteTags(bg, d, scope, store, id, TagNext{Inline: []string{"#new"}})
		return err
	})
	var d *chaosdial.Fixture
	setup := func() TagStore {
		d = build()
		return store
	}
	sweepTagFaults(t, setup, func(ts TagStore) error {
		_, err := ReconcileNoteTags(bg, d, scope, ts, id, TagNext{Inline: []string{"#new"}})
		return err
	})
}

func TestCreateNoteDialFaults(t *testing.T) {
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
				f.Seed("Note", "P", hex64("e"))
				return f
			},
			in: func() CreateNoteInput { return CreateNoteInput{Title: "N", Parent: ptr(hex64("e"))} },
		},
		"a heal": {
			build: func() *chaosdial.Fixture {
				f := chaosdial.NewFixture()
				f.Seed("Note", "Broken", hex64("c"))
				return f
			},
			in: func() CreateNoteInput { return CreateNoteInput{Title: "Broken", Tags: []string{"a"}} },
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
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			sweepFaults(t, c.build, func(d *faultDial) error {
				_, err := CreateNote(bg, d, scope, c.in(), NewFixtureTagStore(), nil)
				return err
			})
			var d *chaosdial.Fixture
			sweepTagFaults(t, func() TagStore { d = c.build(); return NewFixtureTagStore() }, func(ts TagStore) error {
				_, err := CreateNote(bg, d, scope, c.in(), ts, nil)
				return err
			})
		})
	}
}

func TestListByTagDialFaults(t *testing.T) {
	build := func() *chaosdial.Fixture {
		f := chaosdial.NewFixture()
		mintNote(t, f, "A", nil)
		return f
	}
	sweepFaults(t, build, func(d *faultDial) error {
		_, err := ListByTag(bg, d, scope, "#x", false)
		return err
	})
}
