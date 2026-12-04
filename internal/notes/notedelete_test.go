package notes

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/tree"
)

func bPurge(r *bRig, ids ...string) (DeleteNotesResult, error) {
	return DeleteNotes(bg, r.fx, scope, r.tags, DeleteNotesInput{IDs: ids, DryRun: ptr(false)})
}

func bMustPurge(t *testing.T, r *bRig, ids ...string) DeleteNotesResult {
	t.Helper()
	res, err := bPurge(r, ids...)
	if err != nil {
		t.Fatalf("purge: %v", err)
	}
	return res
}

func bRefusals(t *testing.T, err error) *DeleteNotesError {
	t.Helper()
	miss := asMiss[*DeleteNotesError](t, err)
	if miss.Code != "batch_refused" {
		t.Fatalf("code = %q (%s), want batch_refused", miss.Code, miss.Detail)
	}
	return miss
}

func TestDeleteNotesRemovesEveryEdgeKind(t *testing.T) {
	r := newBRig(t)
	x := r.rich(false)

	res := bMustPurge(t, r, x.a)
	if res.DryRun {
		t.Error("dry_run = true on a real run")
	}
	n := res.Notes[0]
	if n.Status != "deleted" || n.Tx == nil {
		t.Errorf("status = %q tx = %v", n.Status, n.Tx)
	}
	bEq(t, "edges_out", n.EdgesOut, map[string]int{
		"hasName": 1, "hasType": 1, "parent": 1, "hasTag": 2, "tree_member": 1,
		"status": 1, "childOf": 1, "supersededBy": 1,
	})
	bEq(t, "edges_in", n.EdgesIn, map[string]int{"related": 1, "hasMember": 1})
	bEq(t, "blocks", [2]int{n.Blocks, n.SharedBlocks}, [2]int{1, 0})
	bEq(t, "blobs", n.Blobs, []string{x.blob})
	bEq(t, "tags", n.Tags, []string{"#explicit/one", "#inline"})

	for _, id := range []string{x.a, x.slot, x.collection} {
		if r.live(id) {
			t.Errorf("%s still has edges", id)
		}
	}
	referrers, _ := r.fx.Referrers(bg, x.a)
	bEq(t, "referrers", len(referrers), 0)
	related, _ := r.fx.Edges(bg, x.referrer)
	if slices.ContainsFunc(related, func(e chaosdial.NodeEdge) bool { return e.Predicate == "related" }) {
		t.Error("referrer keeps its related edge")
	}
	targetEdges, _ := r.fx.Edges(bg, x.target)
	if !slices.ContainsFunc(targetEdges, func(e chaosdial.NodeEdge) bool { return e.Predicate == "hasType" }) {
		t.Error("target lost its hasType")
	}
	rows, _ := r.tags.ByNode(bg, x.a)
	bEq(t, "mirror", rows, []TagRow{})

	last := r.fx.Admits[len(r.fx.Admits)-1]
	bEq(t, "scope", last.Scope, scope)
	members := 0
	for _, op := range last.Ops {
		if op.Name() != "removeEdge" || op["graph"] != chaosdial.ScopeHash(scope) {
			t.Errorf("op %v is not a removeEdge pinned to the notes scope", op)
		}
		if op["predicate"] == "tree_member" {
			members++
		}
	}
	bEq(t, "tree_member ops", members, 1)
	bEq(t, "totals", [7]int{
		res.Totals.Deleted, res.Totals.NotFound, res.Totals.Blocks, res.Totals.SharedBlocks,
		res.Totals.BlobsReferenced, res.Totals.BlobsDeleted, res.Totals.TagRows,
	}, [7]int{1, 0, 1, 0, 1, 0, 2})
	if !slices.ContainsFunc(r.fx.FactLog, func(f chaosdial.FactEntry) bool { return f.S == x.a && f.Added }) {
		t.Error("history lost the asserted facts")
	}
}

func TestDeleteNotesDryRunIsTheDefaultAndWritesNothing(t *testing.T) {
	r := newBRig(t)
	x := r.rich(false)
	admits := len(r.fx.Admits)
	before, _ := r.fx.Edges(bg, x.a)
	rows, _ := r.tags.ByNode(bg, x.a)

	res, err := DeleteNotes(bg, r.fx, scope, r.tags, DeleteNotesInput{IDs: []string{x.a}})
	if err != nil {
		t.Fatal(err)
	}
	n := res.Notes[0]
	if !res.DryRun || n.Status != "would_delete" || n.Tx != nil {
		t.Errorf("dry = %v status = %q tx = %v", res.DryRun, n.Status, n.Tx)
	}
	bEq(t, "edges_in", n.EdgesIn, map[string]int{"related": 1, "hasMember": 1})
	bEq(t, "tags", n.Tags, []string{"#explicit/one", "#inline"})
	bEq(t, "admits", len(r.fx.Admits), admits)
	after, _ := r.fx.Edges(bg, x.a)
	bEq(t, "edges", after, before)
	rowsAfter, _ := r.tags.ByNode(bg, x.a)
	bEq(t, "mirror", rowsAfter, rows)
}

func TestDeleteNotesDryReportIsWhatTheRealRunRemoves(t *testing.T) {
	r := newBRig(t)
	x := r.rich(false)
	dry, err := DeleteNotes(bg, r.fx, scope, r.tags, DeleteNotesInput{IDs: []string{x.a}, DryRun: ptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	real := bMustPurge(t, r, x.a)
	strip := func(ns []NoteDeletion) []NoteDeletion {
		out := slices.Clone(ns)
		for i := range out {
			out[i].Status, out[i].Tx = "", nil
		}
		return out
	}
	bEq(t, "notes", strip(real.Notes), strip(dry.Notes))
	bEq(t, "totals", real.Totals, dry.Totals)
}

func TestDeleteNotesTagMirrorFollows(t *testing.T) {
	r := newBRig(t)
	a := r.note("A", []string{"shared", "only-a"}, nil)
	r.note("B", []string{"shared"}, nil)
	bMustPurge(t, r, a)
	rows, _ := r.tags.ByNode(bg, a)
	bEq(t, "mirror", rows, []TagRow{})
	counts, _ := r.tags.Distinct(bg, nil)
	bEq(t, "distinct", counts, []TagCount{{Tag: "#shared", Count: 1}})
}

func TestDeleteNotesSharedBlobSurvives(t *testing.T) {
	r := newBRig(t)
	a, b := r.note("A", nil, nil), r.note("B", nil, nil)
	_, blobA := r.block(a, "the same prose")
	slotB, blobB := r.block(b, "the same prose")
	bEq(t, "shared blob", blobA, blobB)

	res := bMustPurge(t, r, a)
	bEq(t, "blobs_deleted", res.Totals.BlobsDeleted, 0)
	bEq(t, "blobs", res.Notes[0].Blobs, []string{blobA})
	edges, _ := r.fx.PlacedEdges(bg, slotB)
	if !slices.ContainsFunc(edges, func(e chaosdial.PlacedEdge) bool {
		return e.Predicate == tree.PredContent && e.Value == blobB
	}) {
		t.Error("the other note's block lost its content")
	}
}

func TestDeleteNotesSharedSlotKeepsItsFacts(t *testing.T) {
	r := newBRig(t)
	a, b := r.note("A", nil, nil), r.note("B", nil, nil)
	slot, _ := r.block(a, "shared slot")
	r.edge(b, tree.PredMember, chaosdial.Node(slot))

	res := bMustPurge(t, r, a)
	n := res.Notes[0]
	bEq(t, "blocks", [2]int{n.Blocks, n.SharedBlocks}, [2]int{0, 1})
	bEq(t, "blobs", n.Blobs, []string{})
	if !r.live(slot) {
		t.Error("the shared slot lost its facts")
	}
	referrers, _ := r.fx.Referrers(bg, slot)
	if len(referrers) != 1 || referrers[0].Subject != b {
		t.Errorf("slot referrers = %+v, want only the other note's membership", referrers)
	}
}

func TestDeleteNotesBatchTakesAParentWithItsChild(t *testing.T) {
	r := newBRig(t)
	parent := r.note("Parent", nil, nil)
	child := r.note("Child", nil, &parent)
	other := r.note("Other", nil, nil)
	res := bMustPurge(t, r, parent, child, other)
	for i, n := range res.Notes {
		if n.Status != "deleted" {
			t.Errorf("notes[%d] = %q", i, n.Status)
		}
	}
	bEq(t, "parent edges_in", res.Notes[0].EdgesIn, map[string]int{"parent": 1})
	bEq(t, "child parent edges", res.Notes[1].EdgesOut["parent"], 1)
	if r.live(parent) || r.live(child) || r.live(other) {
		t.Error("a note kept its edges")
	}
	bEq(t, "deleted", res.Totals.Deleted, 3)
}

func TestDeleteNotesParentWithChildOutsideRefuses(t *testing.T) {
	r := newBRig(t)
	parent := r.note("Parent", nil, nil)
	child := r.note("Child", nil, &parent)
	admits := len(r.fx.Admits)
	_, err := bPurge(r, parent)
	miss := bRefusals(t, err)
	bEq(t, "detail", miss.Detail, "1 of 1 id(s) refused; nothing was written")
	bEq(t, "refused", miss.Refused, []DeleteRefusal{{
		NodeID: parent, Code: "has_children",
		Detail: fmt.Sprintf("%s is the parent of 1 note(s) outside this call (%s)", parent, child),
	}})
	bEq(t, "admits", len(r.fx.Admits), admits)
	bEq(t, "error", miss.Error(), "batch_refused: 1 of 1 id(s) refused; nothing was written")
}

func TestDeleteNotesNamesEveryStrayChild(t *testing.T) {
	r := newBRig(t)
	parent := r.note("Parent", nil, nil)
	c1 := r.note("C1", nil, &parent)
	c2 := r.note("C2", nil, &parent)
	_, err := bPurge(r, parent, c1)
	miss := bRefusals(t, err)
	bEq(t, "detail", miss.Detail, "1 of 2 id(s) refused; nothing was written")
	bEq(t, "refusal", miss.Refused[0].Detail, fmt.Sprintf("%s is the parent of 1 note(s) outside this call (%s)", parent, c2))
	_, err = bPurge(r, parent)
	bEq(t, "both", bRefusals(t, err).Refused[0].Detail, fmt.Sprintf("%s is the parent of 2 note(s) outside this call (%s, %s)", parent, c1, c2))
}

func TestDeleteNotesReDeleteIsNotFoundAndAdmitsNothing(t *testing.T) {
	r := newBRig(t)
	a := r.note("A", nil, nil)
	bMustPurge(t, r, a)
	admits := len(r.fx.Admits)
	if err := r.tags.Upsert(bg, a, "#stale", SourceInline); err != nil {
		t.Fatal(err)
	}
	res := bMustPurge(t, r, a)
	bEq(t, "notes", res.Notes, []NoteDeletion{{
		NodeID: a, Status: "not_found", EdgesOut: map[string]int{}, EdgesIn: map[string]int{},
		Blobs: []string{}, Tags: []string{},
	}})
	bEq(t, "totals", [2]int{res.Totals.Deleted, res.Totals.NotFound}, [2]int{0, 1})
	bEq(t, "admits", len(r.fx.Admits), admits)
}

func TestDeleteNotesAnythingNotTypedNoteRefusesAndTakesItsBatch(t *testing.T) {
	r := newBRig(t)
	a := r.note("A", nil, nil)
	slot, _ := r.block(a, "x")
	typed := r.mintNode("Task", "task")
	r.edge(typed, "hasType", chaosdial.Literal("Task"))
	nodeTyped := r.mintNode("Thing", "thing")
	r.edge(nodeTyped, "hasType", chaosdial.Node(a))
	wrongPredicate := r.mintNode("Thing", "thing-2")
	r.edge(wrongPredicate, "kindOf", chaosdial.Literal("Note"))
	admits := len(r.fx.Admits)

	for _, id := range []string{slot, typed, nodeTyped, wrongPredicate} {
		_, err := bPurge(r, a, id)
		miss := bRefusals(t, err)
		bEq(t, "detail", miss.Detail, "1 of 2 id(s) refused; nothing was written")
		bEq(t, "refused", miss.Refused, []DeleteRefusal{{
			NodeID: id, Code: "not_a_note", Detail: id + " carries no hasType=Note edge",
		}})
	}
	bEq(t, "admits", len(r.fx.Admits), admits)
	if !r.live(a) {
		t.Error("the batch's note was touched")
	}
}

func TestDeleteNotesProtection(t *testing.T) {
	r := newBRig(t)
	archived := r.note("Archived", nil, nil)
	r.edge(archived, "isArchived", chaosdial.Literal("true"))
	_, err := bPurge(r, archived)
	bEq(t, "archived", bRefusals(t, err).Refused[0], DeleteRefusal{
		NodeID: archived, Code: "protected", Detail: archived + " is in the frozen archive (isArchived=true)",
	})

	live := r.note("Live", nil, nil)
	r.edge(live, "isArchived", chaosdial.Literal("false"))
	nodeValued := r.note("NodeValued", nil, nil)
	r.edge(nodeValued, "isArchived", chaosdial.Node("true"))
	otherPredicate := r.note("Other", nil, nil)
	r.edge(otherPredicate, "done", chaosdial.Literal("true"))
	res := bMustPurge(t, r, live, nodeValued, otherPredicate)
	bEq(t, "deleted", res.Totals.Deleted, 3)

	claimed := r.note("Claimed", nil, nil)
	r.fx.Seed("Owner", "Mnemosyne", hex64("c"))
	r.edge(claimed, "ownedBy", chaosdial.Node(hex64("c")))
	_, err = bPurge(r, claimed)
	bEq(t, "claimed", bRefusals(t, err).Refused[0].Detail, claimed+" is owned by mnemosyne, not calliope")

	mine := r.note("Mine", nil, nil)
	r.fx.Seed("Owner", " Unclaimed ", hex64("d"))
	r.edge(mine, "ownedBy", chaosdial.Node(hex64("d")))
	res = bMustPurge(t, r, mine)
	if _, ok := res.Notes[0].EdgesOut["ownedBy"]; ok {
		t.Error("the system edge was counted")
	}
	edges, _ := r.fx.Edges(bg, mine)
	if len(edges) != 1 || edges[0].Predicate != "ownedBy" {
		t.Errorf("edges = %+v, want only the owner edge", edges)
	}
	again := bMustPurge(t, r, mine)
	bEq(t, "again", again.Notes[0].Status, "not_found")

	anon := r.note("Anon", nil, nil)
	r.edge(anon, "ownedBy", chaosdial.Node(hex64("e")))
	res = bMustPurge(t, r, anon)
	bEq(t, "unknown owner", res.Notes[0].Status, "deleted")
}

func TestDeleteNotesAsksTheDictionaryOnlyForNodeOwners(t *testing.T) {
	r := newBRig(t)
	a := r.note("A", nil, nil)
	d := &scriptedDial{Fixture: r.fx}
	run := func() {
		if _, err := DeleteNotes(bg, d, scope, nil, DeleteNotesInput{IDs: []string{a}}); err != nil {
			t.Fatal(err)
		}
	}
	run()
	bEq(t, "plain", d.resolves, 0)
	r.edge(a, "ownedBy", chaosdial.Literal("literal owner"))
	run()
	bEq(t, "literal owner", d.resolves, 0)
	r.edge(a, "ownedBy", chaosdial.Node(hex64("f")))
	run()
	bEq(t, "node owner", d.resolves, 1)
}

func TestDeleteNotesArgumentValidation(t *testing.T) {
	r := newBRig(t)
	call := func(ids []string) (DeleteNotesResult, error) {
		return DeleteNotes(bg, r.fx, scope, nil, DeleteNotesInput{IDs: ids, DryRun: ptr(false)})
	}
	id := hex64("a")
	many := make([]string, 0, DeleteNoteMax+1)
	for i := range DeleteNoteMax + 1 {
		many = append(many, fmt.Sprintf("%064x", i))
	}
	for _, c := range []struct {
		ids    []string
		detail string
	}{
		{nil, "ids is empty"},
		{many, fmt.Sprintf("%d ids; one call takes at most %d", DeleteNoteMax+1, DeleteNoteMax)},
		{[]string{"XYZ"}, "XYZ is not a 64-hex node token"},
		{[]string{id, id}, id + " is repeated"},
	} {
		_, err := call(c.ids)
		miss := asMiss[*DeleteNotesError](t, err)
		bEq(t, "code", miss.Code, "bad_args")
		bEq(t, "detail", miss.Detail, c.detail)
	}
	res, err := call(many[:DeleteNoteMax])
	if err != nil {
		t.Fatal(err)
	}
	bEq(t, "at the cap", [2]int{res.Totals.Deleted, res.Totals.NotFound}, [2]int{0, DeleteNoteMax})
	bEq(t, "error text", (&DeleteNotesError{Code: "bad_args", Detail: "ids is empty"}).Error(), "bad_args: ids is empty")
}

func TestDeleteNotesDialWithoutPlacedReadsRefuses(t *testing.T) {
	r := newBRig(t)
	_, err := DeleteNotes(bg, bareDial{r.fx}, scope, nil, DeleteNotesInput{IDs: []string{hex64("a")}, DryRun: ptr(false)})
	miss := asMiss[*DeleteNotesError](t, err)
	bEq(t, "unsupported", [2]string{miss.Code, miss.Detail}, [2]string{"unsupported", "this backend's dial cannot read placed edges"})
}

func TestDeleteNotesGateRefusalReportsWhatLanded(t *testing.T) {
	r := newBRig(t)
	a, b := r.note("A", nil, nil), r.note("B", nil, nil)
	d := &scriptedDial{Fixture: r.fx, refuseFrom: 2, violations: []any{map[string]any{"rule": "nope"}}}
	_, err := DeleteNotes(bg, d, scope, r.tags, DeleteNotesInput{IDs: []string{a, b}, DryRun: ptr(false)})
	miss := asMiss[*DeleteNotesError](t, err)
	bEq(t, "code", miss.Code, "admit_refused")
	bEq(t, "detail", miss.Detail, "the gate refused the retraction of "+b)
	bEq(t, "violations", miss.Violations, []any{map[string]any{"rule": "nope"}})
	if len(miss.Notes) != 1 || miss.Notes[0].NodeID != a || miss.Notes[0].Status != "deleted" {
		t.Errorf("notes = %+v, want only a, deleted", miss.Notes)
	}
	if r.live(a) || !r.live(b) {
		t.Error("a should be gone and b kept")
	}
}

func TestDeleteNotesWithoutATagStoreReportsNoTagRows(t *testing.T) {
	r := newBRig(t)
	a := r.note("A", []string{"t"}, nil)
	res, err := DeleteNotes(bg, r.fx, scope, nil, DeleteNotesInput{IDs: []string{a}, DryRun: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}
	bEq(t, "tags", res.Notes[0].Tags, []string{})
	if r.live(a) {
		t.Error("the note kept its edges")
	}
	rows, _ := r.tags.ByNode(bg, a)
	bEq(t, "mirror", rows, []TagRow{{Tag: "#t", Source: SourceExplicit}})
}

func TestDeleteNotesGateWithoutATransactionLeavesTxOff(t *testing.T) {
	r := newBRig(t)
	a := r.note("A", nil, nil)
	d := &scriptedDial{Fixture: r.fx, noTx: true}
	res, err := DeleteNotes(bg, d, scope, nil, DeleteNotesInput{IDs: []string{a}, DryRun: ptr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Notes[0].Status != "deleted" || res.Notes[0].Tx != nil {
		t.Errorf("note = %+v", res.Notes[0])
	}
}

func TestDeleteNotesBlobIdsInNumericOrder(t *testing.T) {
	r := newBRig(t)
	r.mint.preset("ten", "10")
	r.mint.preset("nine", "9")
	a := r.note("A", nil, nil)
	r.block(a, "ten")
	r.block(a, "nine")
	res, err := DeleteNotes(bg, r.fx, scope, nil, DeleteNotesInput{IDs: []string{a}})
	if err != nil {
		t.Fatal(err)
	}
	bEq(t, "blobs", res.Notes[0].Blobs, []string{"9", "10"})
}

func TestDeleteNotesEdgeOntoASlotGoesWithTheSlot(t *testing.T) {
	r := newBRig(t)
	a := r.note("A", nil, nil)
	slot, blob := r.block(a, "commented")
	comment := r.mintNode("Comment", "comment")
	r.edge(comment, "annotates", chaosdial.Node(slot))
	r.edge(slot, "attachment", chaosdial.Blob("999"))
	r.edge(slot, tree.PredContent, chaosdial.Literal("77"))

	res := bMustPurge(t, r, a)
	n := res.Notes[0]
	bEq(t, "blocks", [2]int{n.Blocks, n.SharedBlocks}, [2]int{1, 0})
	bEq(t, "blobs", n.Blobs, []string{blob})
	if r.live(comment) || r.live(slot) {
		t.Error("the slot or its annotation kept facts")
	}
	ops := r.fx.Admits[len(r.fx.Admits)-1].Ops
	if !slices.ContainsFunc(ops, func(op chaosdial.Op) bool {
		return op["from_id"] == slot && op["predicate"] == tree.PredContent && op["to_blob"] == blob && op["to_literal"] == nil && op["to_node"] == nil
	}) {
		t.Error("no removeEdge of the slot's blob content")
	}
	if !slices.ContainsFunc(ops, func(op chaosdial.Op) bool {
		return op["from_id"] == comment && op["predicate"] == "annotates" && op["to_node"] == slot
	}) {
		t.Error("no removeEdge of the annotation")
	}
}

func TestDeleteNotesTotalsSumAndASharedFactIsRetractedOnce(t *testing.T) {
	r := newBRig(t)
	parent := r.note("Parent", nil, nil)
	child := r.note("Child", nil, &parent)
	keeper := r.note("Keeper", nil, nil)
	for _, n := range []string{parent, child} {
		slot, _ := r.block(n, "shared of "+n)
		r.edge(keeper, tree.PredMember, chaosdial.Node(slot))
	}
	before := len(r.fx.Admits)
	res := bMustPurge(t, r, parent, child)
	bEq(t, "totals", res.Totals, DeleteTotals{
		Deleted: 2, EdgesOut: map[string]int{"hasName": 2, "hasType": 2, "parent": 2, "tree_member": 2},
		EdgesIn: map[string]int{"parent": 1}, SharedBlocks: 2,
	})
	parentOps := 0
	for _, a := range r.fx.Admits[before:] {
		for _, op := range a.Ops {
			if op["from_id"] == child && op["predicate"] == "parent" {
				parentOps++
			}
		}
	}
	bEq(t, "parent ops", parentOps, 1)
}

func TestDeleteNotesPlacements(t *testing.T) {
	r := newBRig(t)
	p := r.placedPair()

	_, err := bPurge(r, p.a)
	miss := bRefusals(t, err)
	bEq(t, "refused", miss.Refused, []DeleteRefusal{{
		NodeID: p.a, Code: "has_placements",
		Detail: fmt.Sprintf("%s holds block %s, placed by %s; delete or remove those first, or send placements: \"orphan\"", p.a, p.origin, p.placement),
	}})

	want := []tree.OrphanedPlacement{{Placement: tree.Placement{Slot: p.placement, Container: p.b}, Origin: p.origin}}
	dry, err := DeleteNotes(bg, r.fx, scope, r.tags, DeleteNotesInput{IDs: []string{p.a}, Placements: "orphan"})
	if err != nil {
		t.Fatal(err)
	}
	bEq(t, "dry orphaned", dry.Notes[0].Orphaned, want)

	res, err := DeleteNotes(bg, r.fx, scope, r.tags, DeleteNotesInput{IDs: []string{p.a}, DryRun: ptr(false), Placements: "orphan"})
	if err != nil {
		t.Fatal(err)
	}
	bEq(t, "real orphaned", res.Notes[0].Orphaned, want)
	edges, _ := r.fx.PlacedEdges(bg, p.placement)
	if !slices.ContainsFunc(edges, func(e chaosdial.PlacedEdge) bool { return e.Predicate == tree.PredRef && e.Value == p.origin }) {
		t.Error("the placement lost its reference")
	}
	if r.live(p.origin) {
		t.Error("the origin kept facts")
	}
}

func TestDeleteNotesPlacementsInsideTheCallAreNotOrphans(t *testing.T) {
	r := newBRig(t)
	p := r.placedPair()
	res := bMustPurge(t, r, p.a, p.b)
	for _, n := range res.Notes {
		if n.Status != "deleted" || n.Orphaned != nil {
			t.Errorf("note %s = %q orphaned %v", n.NodeID, n.Status, n.Orphaned)
		}
	}
	if r.live(p.origin) || r.live(p.placement) {
		t.Error("a slot kept facts")
	}
}

func TestDeleteNotesFaultsAtEveryDialCall(t *testing.T) {
	var x bRich
	var tags TagStore
	build := func() *chaosdial.Fixture {
		r := newBRig(t)
		x = r.rich(true)
		r.placedPair()
		tags = r.tags
		return r.fx
	}
	for _, dry := range []bool{true, false} {
		sweepFaults(t, build, func(d *faultDial) error {
			_, err := DeleteNotes(bg, d, scope, tags, DeleteNotesInput{IDs: []string{x.a}, DryRun: ptr(dry), Placements: "orphan"})
			return err
		})
	}
}

func TestDeleteNotesFaultsInTheTagMirror(t *testing.T) {
	for _, dry := range []bool{true, false} {
		for k := 1; ; k++ {
			r := newBRig(t)
			x := r.rich(false)
			ft := &faultTags{TagStore: r.tags, failAt: k}
			_, err := DeleteNotes(bg, r.fx, scope, ft, DeleteNotesInput{IDs: []string{x.a}, DryRun: ptr(dry)})
			if ft.calls < k {
				break
			}
			if !errors.Is(err, errFault) {
				t.Fatalf("tag call %d: error = %v", k, err)
			}
		}
	}
}

func TestDeleteNotesPurgeNeverWidensTheTypes(t *testing.T) {
	r := newBRig(t)
	gov := "Governance"
	g, err := CreateNote(bg, r.fx, scope, CreateNoteInput{Title: "Rule", Type: &gov}, r.tags, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = bPurge(r, g.NodeID)
	bEq(t, "purge", bRefusals(t, err).Refused[0].Detail, g.NodeID+" carries no hasType=Note edge")
}

func TestCompareDecimalOrdersByMagnitude(t *testing.T) {
	ids := []string{"10", "9", "100", "2"}
	slices.SortFunc(ids, compareDecimal)
	if want := []string{"2", "9", "10", "100"}; !slices.Equal(ids, want) {
		t.Fatalf("sorted = %v, want %v", ids, want)
	}
}
