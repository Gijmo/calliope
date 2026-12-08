package notes

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/tree"
)

func bPurge(r *bRig, ids ...string) (DeleteNotesResult, error) {
	return DeleteNotes(bg(), r.fx, scope, r.tags, DeleteNotesInput{IDs: ids, DryRun: new(false)})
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
	miss := deleteMiss(t, err)
	if miss.Code != "batch_refused" {
		t.Fatalf("code = %q (%s), want batch_refused", miss.Code, miss.Detail)
	}

	return miss
}

func purgedRich(t *testing.T) (*bRig, bRichNote, DeleteNotesResult) {
	t.Helper()
	bRig := newBRig(t)
	bRich := bRig.rich(false)

	return bRig, bRich, bMustPurge(t, bRig, bRich.a)
}

func TestDeleteNotesRemovesEveryEdgeKind(t *testing.T) {
	t.Parallel()
	_, bRich, res := purgedRich(t)
	if res.DryRun {
		t.Error("dry_run = true on a real run")
	}
	noteDeletion := res.Notes[0]
	if noteDeletion.Status != deleted || noteDeletion.Tx == nil {
		t.Errorf("status = %q tx = %v", noteDeletion.Status, noteDeletion.Tx)
	}
	bEq(t, "edges_out", noteDeletion.EdgesOut, map[string]int{
		hasname: 1, hastype: 1, parent2: 1, testHastag: 2, treeMember: 1,
		"status": 1, testChildof: 1, "supersededBy": 1,
	})
	bEq(t, "edges_in", noteDeletion.EdgesIn, map[string]int{testRelated: 1, "hasMember": 1})
	bEq(t, "blocks", [2]int{noteDeletion.Blocks, noteDeletion.SharedBlocks}, [2]int{1, 0})
	bEq(t, "blobs", noteDeletion.Blobs, []string{bRich.blob})
	bEq(t, "tags", noteDeletion.Tags, []string{"#explicit/one", testInline2})
}

func TestDeleteNotesLeavesNoFactsOnTheNoteAndKeepsTheTarget(t *testing.T) {
	t.Parallel()
	bRig, bRich, _ := purgedRich(t)
	for _, id := range []string{bRich.a, bRich.slot, bRich.collection} {
		if bRig.live(id) {
			t.Errorf("%s still has edges", id)
		}
	}
	referrers, _ := bRig.fx.Referrers(bg(), bRich.a)
	bEq(t, "referrers", len(referrers), 0)
	related, _ := bRig.fx.Edges(bg(), bRich.referrer)
	if slices.ContainsFunc(related, func(e chaosdial.NodeEdge) bool { return e.Predicate == testRelated }) {
		t.Error("referrer keeps its related edge")
	}
	targetEdges, _ := bRig.fx.Edges(bg(), bRich.target)
	if !slices.ContainsFunc(targetEdges, func(e chaosdial.NodeEdge) bool { return e.Predicate == hastype }) {
		t.Error("target lost its hasType")
	}
	rows, _ := bRig.tags.ByNode(bg(), bRich.a)
	bEq(t, "mirror", rows, []TagRow{})
}

func TestDeleteNotesRemovesEveryFactInOneScopedBatch(t *testing.T) {
	t.Parallel()
	bRig, bRich, res := purgedRich(t)
	last := bRig.fx.Admits[len(bRig.fx.Admits)-1]
	bEq(t, "scope", last.Scope, scope)
	members := 0
	for _, op := range last.Ops {
		if op.Name() != removeedge || op["graph"] != chaosdial.ScopeHash(scope) {
			t.Errorf("op %v is not a removeEdge pinned to the notes scope", op)
		}
		if op["predicate"] == treeMember {
			members++
		}
	}
	bEq(t, "tree_member ops", members, 1)
	bEq(t, "totals", [7]int{
		res.Totals.Deleted, res.Totals.NotFound, res.Totals.Blocks, res.Totals.SharedBlocks,
		res.Totals.BlobsReferenced, res.Totals.BlobsDeleted, res.Totals.TagRows,
	}, [7]int{1, 0, 1, 0, 1, 0, 2})
	if !slices.ContainsFunc(bRig.fx.FactLog, func(f chaosdial.FactEntry) bool { return f.S == bRich.a && f.Added }) {
		t.Error("history lost the asserted facts")
	}
}

func TestDeleteNotesDryRunIsTheDefaultAndWritesNothing(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	bRich := bRig.rich(false)
	admits := len(bRig.fx.Admits)
	before, _ := bRig.fx.Edges(bg(), bRich.a)
	rows, _ := bRig.tags.ByNode(bg(), bRich.a)

	res, err := DeleteNotes(bg(), bRig.fx, scope, bRig.tags, DeleteNotesInput{IDs: []string{bRich.a}})
	asserts.NoErr(t, err)
	n := res.Notes[0]
	if !res.DryRun || n.Status != "would_delete" || n.Tx != nil {
		t.Errorf("dry = %v status = %q tx = %v", res.DryRun, n.Status, n.Tx)
	}
	bEq(t, "edges_in", n.EdgesIn, map[string]int{testRelated: 1, "hasMember": 1})
	bEq(t, "tags", n.Tags, []string{"#explicit/one", testInline2})
	bEq(t, "admits", len(bRig.fx.Admits), admits)
	after, _ := bRig.fx.Edges(bg(), bRich.a)
	bEq(t, "edges", after, before)
	rowsAfter, _ := bRig.tags.ByNode(bg(), bRich.a)
	bEq(t, "mirror", rowsAfter, rows)
}

func TestDeleteNotesDryReportIsWhatTheRealRunRemoves(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	x := bRig.rich(false)
	dry, err := DeleteNotes(bg(), bRig.fx, scope, bRig.tags, DeleteNotesInput{IDs: []string{x.a}, DryRun: new(true)})
	asserts.NoErr(t, err)
	purged := bMustPurge(t, bRig, x.a)
	strip := func(ns []NoteDeletion) []NoteDeletion {
		out := slices.Clone(ns)
		for i := range out {
			out[i].Status, out[i].Tx = "", nil
		}

		return out
	}
	bEq(t, testNotes, strip(purged.Notes), strip(dry.Notes))
	bEq(t, "totals", purged.Totals, dry.Totals)
}

func TestDeleteNotesTagMirrorFollows(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	a := bRig.note("A", []string{"shared", "only-a"}, nil)
	bRig.note("B", []string{"shared"}, nil)
	bMustPurge(t, bRig, a)
	rows, _ := bRig.tags.ByNode(bg(), a)
	bEq(t, "mirror", rows, []TagRow{})
	counts, _ := bRig.tags.Distinct(bg(), nil)
	bEq(t, "distinct", counts, []TagCount{{Tag: "#shared", Count: 1}})
}

func TestDeleteNotesSharedBlobSurvives(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	a, b := bRig.note("A", nil, nil), bRig.note("B", nil, nil)
	_, blobA := bRig.block(a, "the same prose")
	slotB, blobB := bRig.block(b, "the same prose")
	bEq(t, "shared blob", blobA, blobB)

	res := bMustPurge(t, bRig, a)
	bEq(t, "blobs_deleted", res.Totals.BlobsDeleted, 0)
	bEq(t, "blobs", res.Notes[0].Blobs, []string{blobA})
	edges, _ := bRig.fx.PlacedEdges(bg(), slotB)
	if !slices.ContainsFunc(edges, func(e chaosdial.PlacedEdge) bool {
		return e.Predicate == tree.PredContent && e.Value == blobB
	}) {
		t.Error("the other note's block lost its content")
	}
}

func TestDeleteNotesSharedSlotKeepsItsFacts(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	a, buf := bRig.note("A", nil, nil), bRig.note("B", nil, nil)
	slot, _ := bRig.block(a, "shared slot")
	bRig.edge(buf, tree.PredMember, chaosdial.Node(slot))

	res := bMustPurge(t, bRig, a)
	n := res.Notes[0]
	bEq(t, "blocks", [2]int{n.Blocks, n.SharedBlocks}, [2]int{0, 1})
	bEq(t, "blobs", n.Blobs, []string{})
	if !bRig.live(slot) {
		t.Error("the shared slot lost its facts")
	}
	referrers, _ := bRig.fx.Referrers(bg(), slot)
	if len(referrers) != 1 || referrers[0].Subject != buf {
		t.Errorf("slot referrers = %+v, want only the other note's membership", referrers)
	}
}

func TestDeleteNotesBatchTakesAParentWithItsChild(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	parent := bRig.note("Parent", nil, nil)
	child := bRig.note("Child", nil, &parent)
	other := bRig.note("Other", nil, nil)
	res := bMustPurge(t, bRig, parent, child, other)
	for i, n := range res.Notes {
		if n.Status != deleted {
			t.Errorf("notes[%d] = %q", i, n.Status)
		}
	}
	bEq(t, "parent edges_in", res.Notes[0].EdgesIn, map[string]int{parent2: 1})
	bEq(t, "child parent edges", res.Notes[1].EdgesOut[parent2], 1)
	if bRig.live(parent) || bRig.live(child) || bRig.live(other) {
		t.Error("a note kept its edges")
	}
	bEq(t, deleted, res.Totals.Deleted, 3)
}

func TestDeleteNotesParentWithChildOutsideRefuses(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	parent := bRig.note("Parent", nil, nil)
	child := bRig.note("Child", nil, &parent)
	admits := len(bRig.fx.Admits)
	_, err := bPurge(bRig, parent)
	miss := bRefusals(t, err)
	bEq(t, "detail", miss.Detail, "1 of 1 id(s) refused; nothing was written")
	bEq(t, "refused", miss.Refused, []DeleteRefusal{{
		NodeID: parent, Code: "has_children",
		Detail: fmt.Sprintf("%s is the parent of 1 note(s) outside this call (%s)", parent, child),
	}})
	bEq(t, "admits", len(bRig.fx.Admits), admits)
	bEq(t, "error", miss.Error(), "batch_refused: 1 of 1 id(s) refused; nothing was written")
}

func TestDeleteNotesNamesEveryStrayChild(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	parent := bRig.note("Parent", nil, nil)
	first := bRig.note("C1", nil, &parent)
	second := bRig.note("C2", nil, &parent)
	_, err := bPurge(bRig, parent, first)
	miss := bRefusals(t, err)
	bEq(t, "detail", miss.Detail, "1 of 2 id(s) refused; nothing was written")
	bEq(
		t,
		"refusal",
		miss.Refused[0].Detail,
		fmt.Sprintf("%s is the parent of 1 note(s) outside this call (%s)", parent, second),
	)
	_, err = bPurge(bRig, parent)
	bEq(
		t,
		"both",
		bRefusals(t, err).Refused[0].Detail,
		fmt.Sprintf("%s is the parent of 2 note(s) outside this call (%s, %s)", parent, first, second),
	)
}

func TestDeleteNotesReDeleteIsNotFoundAndAdmitsNothing(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	arg := bRig.note("A", nil, nil)
	bMustPurge(t, bRig, arg)
	admits := len(bRig.fx.Admits)
	err := bRig.tags.Upsert(bg(), arg, "#stale", SourceInline)
	asserts.NoErr(t, err)
	res := bMustPurge(t, bRig, arg)
	bEq(t, testNotes, res.Notes, []NoteDeletion{{
		NodeID: arg, Status: notFound, EdgesOut: map[string]int{}, EdgesIn: map[string]int{},
		Blobs: []string{}, Tags: []string{},
	}})
	bEq(t, "totals", [2]int{res.Totals.Deleted, res.Totals.NotFound}, [2]int{0, 1})
	bEq(t, "admits", len(bRig.fx.Admits), admits)
}

func TestDeleteNotesAnythingNotTypedNoteRefusesAndTakesItsBatch(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	arg := bRig.note("A", nil, nil)
	slot, _ := bRig.block(arg, "x")
	typed := bRig.mintNode("Task", "task")
	bRig.edge(typed, hastype, chaosdial.Literal("Task"))
	nodeTyped := bRig.mintNode("Thing", "thing")
	bRig.edge(nodeTyped, hastype, chaosdial.Node(arg))
	wrongPredicate := bRig.mintNode("Thing", "thing-2")
	bRig.edge(wrongPredicate, "kindOf", chaosdial.Literal(testNote))
	admits := len(bRig.fx.Admits)

	for _, id := range []string{slot, typed, nodeTyped, wrongPredicate} {
		_, err := bPurge(bRig, arg, id)
		miss := bRefusals(t, err)
		bEq(t, "detail", miss.Detail, "1 of 2 id(s) refused; nothing was written")
		bEq(t, "refused", miss.Refused, []DeleteRefusal{{
			NodeID: id, Code: notANote, Detail: id + " carries no hasType=Note edge",
		}})
	}
	bEq(t, "admits", len(bRig.fx.Admits), admits)
	if !bRig.live(arg) {
		t.Error("the batch's note was touched")
	}
}

func TestDeleteNotesProtection(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	archived := bRig.note("Archived", nil, nil)
	bRig.edge(archived, "isArchived", chaosdial.Literal("true"))
	_, err := bPurge(bRig, archived)
	bEq(t, "archived", bRefusals(t, err).Refused[0], DeleteRefusal{
		NodeID: archived, Code: protected, Detail: archived + " is in the frozen archive (isArchived=true)",
	})

	live := bRig.note("Live", nil, nil)
	bRig.edge(live, "isArchived", chaosdial.Literal("false"))
	nodeValued := bRig.note("NodeValued", nil, nil)
	bRig.edge(nodeValued, "isArchived", chaosdial.Node("true"))
	otherPredicate := bRig.note("Other", nil, nil)
	bRig.edge(otherPredicate, "done", chaosdial.Literal("true"))
	res := bMustPurge(t, bRig, live, nodeValued, otherPredicate)
	bEq(t, deleted, res.Totals.Deleted, 3)

	claimed := bRig.note("Claimed", nil, nil)
	bRig.fx.Seed("Owner", "Mnemosyne", hex64("c"))
	bRig.edge(claimed, ownedby, chaosdial.Node(hex64("c")))
	_, err = bPurge(bRig, claimed)
	bEq(t, "claimed", bRefusals(t, err).Refused[0].Detail, claimed+" is owned by mnemosyne, not calliope")

	mine := bRig.note("Mine", nil, nil)
	bRig.fx.Seed("Owner", " Unclaimed ", hex64("d"))
	bRig.edge(mine, ownedby, chaosdial.Node(hex64("d")))
	res = bMustPurge(t, bRig, mine)
	if _, ok := res.Notes[0].EdgesOut[ownedby]; ok {
		t.Error("the system edge was counted")
	}
	edges, _ := bRig.fx.Edges(bg(), mine)
	if len(edges) != 1 || edges[0].Predicate != ownedby {
		t.Errorf("edges = %+v, want only the owner edge", edges)
	}
	again := bMustPurge(t, bRig, mine)
	bEq(t, "again", again.Notes[0].Status, notFound)

	anon := bRig.note("Anon", nil, nil)
	bRig.edge(anon, ownedby, chaosdial.Node(hex64("e")))
	res = bMustPurge(t, bRig, anon)
	bEq(t, "unknown owner", res.Notes[0].Status, deleted)
}

func TestDeleteNotesAsksTheDictionaryOnlyForNodeOwners(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	arg := bRig.note("A", nil, nil)
	data := &scriptedDial{Fixture: bRig.fx}
	run := func() {
		_, err := DeleteNotes(bg(), data, scope, nil, DeleteNotesInput{IDs: []string{arg}})
		asserts.NoErr(t, err)
	}
	run()
	bEq(t, "plain", data.resolves, 0)
	bRig.edge(arg, ownedby, chaosdial.Literal("literal owner"))
	run()
	bEq(t, "literal owner", data.resolves, 0)
	bRig.edge(arg, ownedby, chaosdial.Node(hex64("f")))
	run()
	bEq(t, "node owner", data.resolves, 1)
}

func TestDeleteNotesArgumentValidation(t *testing.T) {
	t.Parallel()
	r := newBRig(t)
	call := func(ids []string) (DeleteNotesResult, error) {
		return DeleteNotes(bg(), r.fx, scope, nil, DeleteNotesInput{IDs: ids, DryRun: new(false)})
	}
	ident := hex64("a")
	many := make([]string, 0, DeleteNoteMax+1)
	for i := range DeleteNoteMax + 1 {
		many = append(many, fmt.Sprintf("%064x", i))
	}
	for _, client := range []struct {
		ids    []string
		detail string
	}{
		{nil, "ids is empty"},
		{many, fmt.Sprintf("%d ids; one call takes at most %d", DeleteNoteMax+1, DeleteNoteMax)},
		{[]string{"XYZ"}, "XYZ is not a 64-hex node token"},
		{[]string{ident, ident}, ident + " is repeated"},
	} {
		_, err := call(client.ids)
		miss := deleteMiss(t, err)
		bEq(t, "code", miss.Code, badArgs)
		bEq(t, "detail", miss.Detail, client.detail)
	}
	res, err := call(many[:DeleteNoteMax])
	asserts.NoErr(t, err)
	bEq(t, "at the cap", [2]int{res.Totals.Deleted, res.Totals.NotFound}, [2]int{0, DeleteNoteMax})
	bEq(t, "error text", (&DeleteNotesError{Code: badArgs, Detail: "ids is empty"}).Error(), "bad_args: ids is empty")
}

func TestDeleteNotesDialWithoutPlacedReadsRefuses(t *testing.T) {
	t.Parallel()
	r := newBRig(t)
	input := DeleteNotesInput{IDs: []string{hex64("a")}, DryRun: new(false)}
	_, err := DeleteNotes(bg(), bareDial{r.fx}, scope, nil, input)
	miss := deleteMiss(t, err)
	bEq(
		t,
		"unsupported",
		[2]string{miss.Code, miss.Detail},
		[2]string{"unsupported", "this backend's dial cannot read placed edges"},
	)
}

func TestDeleteNotesGateRefusalReportsWhatLanded(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	arg, buf := bRig.note("A", nil, nil), bRig.note("B", nil, nil)
	d := &scriptedDial{Fixture: bRig.fx, refuseFrom: 2, violations: []any{map[string]any{testRule: testNope}}}
	_, err := DeleteNotes(bg(), d, scope, bRig.tags, DeleteNotesInput{IDs: []string{arg, buf}, DryRun: new(false)})
	miss := deleteMiss(t, err)
	bEq(t, "code", miss.Code, admitRefused)
	bEq(t, "detail", miss.Detail, "the gate refused the retraction of "+buf)
	bEq(t, "violations", miss.Violations, []any{map[string]any{testRule: testNope}})
	if len(miss.Notes) != 1 || miss.Notes[0].NodeID != arg || miss.Notes[0].Status != deleted {
		t.Errorf("notes = %+v, want only a, deleted", miss.Notes)
	}
	if bRig.live(arg) || !bRig.live(buf) {
		t.Error("a should be gone and b kept")
	}
}

func TestDeleteNotesWithoutATagStoreReportsNoTagRows(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	arg := bRig.note("A", []string{"t"}, nil)
	res, err := DeleteNotes(bg(), bRig.fx, scope, nil, DeleteNotesInput{IDs: []string{arg}, DryRun: new(false)})
	asserts.NoErr(t, err)
	bEq(t, "tags", res.Notes[0].Tags, []string{})
	if bRig.live(arg) {
		t.Error("the note kept its edges")
	}
	rows, _ := bRig.tags.ByNode(bg(), arg)
	bEq(t, "mirror", rows, []TagRow{{Tag: "#t", Source: SourceExplicit}})
}

func TestDeleteNotesGateWithoutATransactionLeavesTxOff(t *testing.T) {
	t.Parallel()
	r := newBRig(t)
	a := r.note("A", nil, nil)
	d := &scriptedDial{Fixture: r.fx, noTx: true}
	res, err := DeleteNotes(bg(), d, scope, nil, DeleteNotesInput{IDs: []string{a}, DryRun: new(false)})
	asserts.NoErr(t, err)
	if res.Notes[0].Status != deleted || res.Notes[0].Tx != nil {
		t.Errorf("note = %+v", res.Notes[0])
	}
}

func TestDeleteNotesBlobIdsInNumericOrder(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	bRig.mint.preset("ten", "10")
	bRig.mint.preset("nine", "9")
	a := bRig.note("A", nil, nil)
	bRig.block(a, "ten")
	bRig.block(a, "nine")
	res, err := DeleteNotes(bg(), bRig.fx, scope, nil, DeleteNotesInput{IDs: []string{a}})
	asserts.NoErr(t, err)
	bEq(t, "blobs", res.Notes[0].Blobs, []string{"9", "10"})
}

func TestDeleteNotesEdgeOntoASlotGoesWithTheSlot(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	arg := bRig.note("A", nil, nil)
	slot, blob := bRig.block(arg, "commented")
	comment := bRig.mintNode("Comment", "comment")
	bRig.edge(comment, "annotates", chaosdial.Node(slot))
	bRig.edge(slot, "attachment", chaosdial.Blob("999"))
	bRig.edge(slot, tree.PredContent, chaosdial.Literal("77"))

	res := bMustPurge(t, bRig, arg)
	n := res.Notes[0]
	bEq(t, "blocks", [2]int{n.Blocks, n.SharedBlocks}, [2]int{1, 0})
	bEq(t, "blobs", n.Blobs, []string{blob})
	if bRig.live(comment) || bRig.live(slot) {
		t.Error("the slot or its annotation kept facts")
	}
	ops := bRig.fx.Admits[len(bRig.fx.Admits)-1].Ops
	if !slices.ContainsFunc(ops, removesSlotBlob(slot, blob)) {
		t.Error("no removeEdge of the slot's blob content")
	}
	if !slices.ContainsFunc(ops, removesAnnotation(comment, slot)) {
		t.Error("no removeEdge of the annotation")
	}
}

func removesSlotBlob(slot, blob string) func(chaosdial.Op) bool {
	return func(op chaosdial.Op) bool {
		return op["from_id"] == slot && op["predicate"] == tree.PredContent && op["to_blob"] == blob &&
			op["to_literal"] == nil && op["to_node"] == nil
	}
}

func removesAnnotation(comment, slot string) func(chaosdial.Op) bool {
	return func(op chaosdial.Op) bool {
		return op["from_id"] == comment && op["predicate"] == "annotates" && op["to_node"] == slot
	}
}

func TestDeleteNotesTotalsSumAndASharedFactIsRetractedOnce(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	parent := bRig.note("Parent", nil, nil)
	child := bRig.note("Child", nil, &parent)
	keeper := bRig.note("Keeper", nil, nil)
	for _, n := range []string{parent, child} {
		slot, _ := bRig.block(n, "shared of "+n)
		bRig.edge(keeper, tree.PredMember, chaosdial.Node(slot))
	}
	before := len(bRig.fx.Admits)
	res := bMustPurge(t, bRig, parent, child)
	bEq(t, "totals", res.Totals, DeleteTotals{
		Deleted: 2, EdgesOut: map[string]int{hasname: 2, hastype: 2, parent2: 2, treeMember: 2},
		EdgesIn: map[string]int{parent2: 1}, SharedBlocks: 2,
	})
	parentOps := 0
	for _, a := range bRig.fx.Admits[before:] {
		for _, op := range a.Ops {
			if op["from_id"] == child && op["predicate"] == parent2 {
				parentOps++
			}
		}
	}
	bEq(t, "parent ops", parentOps, 1)
}

func TestDeleteNotesPlacements(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	bPlaced := bRig.placedPair()

	_, err := bPurge(bRig, bPlaced.a)
	miss := bRefusals(t, err)
	bEq(t, "refused", miss.Refused, []DeleteRefusal{{
		NodeID: bPlaced.a, Code: "has_placements",
		Detail: fmt.Sprintf(
			"%s holds block %s, placed by %s; delete or remove those first, or send placements: \"orphan\"",
			bPlaced.a,
			bPlaced.origin,
			bPlaced.placement,
		),
	}})

	want := []tree.OrphanedPlacement{{Slot: bPlaced.placement, Container: bPlaced.b, Origin: bPlaced.origin}}
	input := DeleteNotesInput{IDs: []string{bPlaced.a}, Placements: orphan}
	dry, err := DeleteNotes(bg(), bRig.fx, scope, bRig.tags, input)
	asserts.NoErr(t, err)
	bEq(t, "dry orphaned", dry.Notes[0].Orphaned, want)

	res, err := DeleteNotes(
		bg(),
		bRig.fx,
		scope,
		bRig.tags,
		DeleteNotesInput{IDs: []string{bPlaced.a}, DryRun: new(false), Placements: orphan},
	)
	asserts.NoErr(t, err)
	bEq(t, "real orphaned", res.Notes[0].Orphaned, want)
	edges, _ := bRig.fx.PlacedEdges(bg(), bPlaced.placement)
	if !slices.ContainsFunc(edges, func(e chaosdial.PlacedEdge) bool {
		return e.Predicate == tree.PredRef &&
			e.Value == bPlaced.origin
	}) {
		t.Error("the placement lost its reference")
	}
	if bRig.live(bPlaced.origin) {
		t.Error("the origin kept facts")
	}
}

func TestDeleteNotesPlacementsInsideTheCallAreNotOrphans(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	bPlaced := bRig.placedPair()
	res := bMustPurge(t, bRig, bPlaced.a, bPlaced.b)
	for _, n := range res.Notes {
		if n.Status != deleted || n.Orphaned != nil {
			t.Errorf("note %s = %q orphaned %v", n.NodeID, n.Status, n.Orphaned)
		}
	}
	if bRig.live(bPlaced.origin) || bRig.live(bPlaced.placement) {
		t.Error("a slot kept facts")
	}
}

func TestDeleteNotesFaultsAtEveryDialCall(t *testing.T) {
	t.Parallel()
	var value bRichNote
	var tags TagStore
	build := func() *chaosdial.Fixture {
		r := newBRig(t)
		value = r.rich(true)
		r.placedPair()
		tags = r.tags

		return r.fx
	}
	for _, dry := range []bool{true, false} {
		sweepFaults(t, build, func(d *faultDial) error {
			_, err := DeleteNotes(
				bg(),
				d,
				scope,
				tags,
				DeleteNotesInput{IDs: []string{value.a}, DryRun: new(dry), Placements: orphan},
			)

			return err
		})
	}
}

func TestDeleteNotesFaultsInTheTagMirror(t *testing.T) {
	t.Parallel()
	for _, dry := range []bool{true, false} {
		for key := 1; ; key++ {
			r := newBRig(t)
			x := r.rich(false)
			ft := &faultTags{TagStore: r.tags, failAt: key}
			_, err := DeleteNotes(bg(), r.fx, scope, ft, DeleteNotesInput{IDs: []string{x.a}, DryRun: new(dry)})
			if ft.calls < key {
				break
			}
			if !errors.Is(err, errFault) {
				t.Fatalf("tag call %d: error = %v", key, err)
			}
		}
	}
}

func TestDeleteNotesPurgeNeverWidensTheTypes(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	gov := testGovernance
	g, err := CreateNote(bg(), bRig.fx, scope, CreateNoteInput{Title: "Rule", Type: &gov}, bRig.tags, nil)
	asserts.NoErr(t, err)
	_, err = bPurge(bRig, g.NodeID)
	bEq(t, "purge", bRefusals(t, err).Refused[0].Detail, g.NodeID+" carries no hasType=Note edge")
}

func TestCompareDecimalOrdersByMagnitude(t *testing.T) {
	t.Parallel()
	ids := []string{"10", "9", "100", "2"}
	slices.SortFunc(ids, compareDecimal)
	if want := []string{"2", "9", "10", "100"}; !slices.Equal(ids, want) {
		t.Fatalf("sorted = %v, want %v", ids, want)
	}
}

const testHastag = "hasTag"

const testInline2 = "#inline"

const testRule = "rule"

const testNope = "nope"

const testGovernance = "Governance"

const testNotes = "notes"
