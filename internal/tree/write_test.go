package tree

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func predicatesOf(ops []chaosdial.Op) []string {
	out := []string{}
	for _, o := range ops {
		out = append(out, o["predicate"].(string))
	}
	return out
}

func TestSavesAThreeBlockDocumentThenEditsOneBlock(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	first := r.write(doc, []Op{add("alpha", "a0"), add("beta", "a1"), add("gamma", "a2")})
	if first.Noop || len(first.Minted) != 3 || r.blobs.Size() != 3 {
		t.Fatalf("first = %+v with %d blobs", first, r.blobs.Size())
	}
	tree := r.tree(doc)
	admits := len(r.dial.Admits)
	edit := r.write(doc, []Op{update(tree[1].Slot, blobOf(t, tree[1]), "beta, revised")})
	if edit.Noop || r.blobs.Size() != 4 || len(r.dial.Admits) != admits+1 {
		t.Fatalf("edit = %+v, %d blobs, %d admits", edit, r.blobs.Size(), len(r.dial.Admits)-admits)
	}
	after := r.tree(doc)
	eq(t, []string{blobOf(t, after[0]), blobOf(t, after[1]), blobOf(t, after[2])},
		[]string{blobOf(t, tree[0]), edit.BlobIDs[0], blobOf(t, tree[2])}, "blobs after the edit")
	for i := range tree {
		if after[i].Slot != tree[i].Slot {
			t.Fatal("an edit changed a slot's identity")
		}
	}
}

func TestNetsIdenticalContentToNothing(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("stable prose", "a0")})
	slot := r.tree(doc)[0]
	blobs, admits := r.blobs.Size(), len(r.dial.Admits)
	res := r.write(doc, []Op{update(slot.Slot, blobOf(t, slot), "stable prose")})
	if !res.Noop || len(res.Applied) != 0 || r.blobs.Size() != blobs || len(r.dial.Admits) != admits {
		t.Fatalf("res = %+v", res)
	}
	eq(t, res, WriteResult{Noop: true, Applied: []int{}, Minted: map[int]string{}, BlobIDs: map[int]string{0: blobOf(t, slot)}}, "a netted-out save")
}

func TestCarriesOnlyTheRealOpsOfAMixedBatch(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("one", "a0"), add("two", "a1")})
	tree := r.tree(doc)
	admits := len(r.dial.Admits)
	res := r.write(doc, []Op{update(tree[0].Slot, blobOf(t, tree[0]), "one"), update(tree[1].Slot, blobOf(t, tree[1]), "two'")})
	if res.Noop || !slices.Equal(res.Applied, []int{1}) || len(r.dial.Admits) != admits+1 {
		t.Fatalf("res = %+v", res)
	}
	eq(t, predicatesOf(r.dial.lastOps()), []string{PredContent, PredContent}, "ops of the batch")
}

func TestARefusalIsSurfacedLeavesOrphansAndChangesNoTree(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("kept", "a0")})
	before := r.tree(doc)
	r.dial.RefuseAll([]any{map[string]any{"check": "shape", "detail": "fixture says no"}})
	_, err := WriteContainer(bg, r.facet, doc, []Op{add("refused prose", "a1")}, "")
	ce := asCode(t, err, chaosdial.CodeAdmitRefused)
	eq(t, ce.Violations, []any{map[string]any{"check": "shape", "detail": "fixture says no"}}, "violations")
	eq(t, ce.Msg, "write_container: the gate refused the batch (minted blobs remain as orphans for the census; no tree change landed)", "message")
	r.dial.AcceptAll()
	if _, ok, _ := r.blobs.FindByContent(bg, "refused prose"); !ok {
		t.Fatal("the minted blob was not left as an orphan")
	}
	eq(t, r.tree(doc), before, "tree")
}

type casRig struct {
	*rig
	doc    string
	s0, s1 Slot
}

func twoBlocks(t *testing.T) casRig {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("one", "a0"), add("two", "a1")})
	tree := r.tree(doc)
	return casRig{rig: r, doc: doc, s0: tree[0], s1: tree[1]}
}

func contentOf(t *testing.T, r *rig, slot string) []string {
	t.Helper()
	out := []string{}
	edges, err := r.dial.Edges(bg, slot)
	noErr(t, err)
	for _, e := range edges {
		if e.Predicate == PredContent {
			out = append(out, e.Value)
		}
	}
	return out
}

func TestEveryUpdateCarriesAHeldExpectationOfItsOldBlob(t *testing.T) {
	c := twoBlocks(t)
	b0 := blobOf(t, c.s0)
	c.write(c.doc, []Op{update(c.s0.Slot, b0, "one'")})
	eq(t, c.dial.lastExpects(), []chaosdial.Expect{heldBlobExpect(c.s0.Slot, PredContent, b0)}, "expects")
}

func TestAMatchingOldBlobIDSucceedsAndLeavesOneContentFact(t *testing.T) {
	c := twoBlocks(t)
	res := c.write(c.doc, []Op{update(c.s0.Slot, blobOf(t, c.s0), "one'")})
	if res.Noop {
		t.Fatal("noop")
	}
	eq(t, contentOf(t, c.rig, c.s0.Slot), []string{res.BlobIDs[0]}, "content facts")
}

func TestAStaleOldBlobIDRefusesAsConflictNamingTheSlotWritingNothing(t *testing.T) {
	c := twoBlocks(t)
	b0 := blobOf(t, c.s0)
	other := c.write(c.doc, []Op{update(c.s0.Slot, b0, "one, theirs")})
	before := c.tree(c.doc)
	_, err := WriteContainer(bg, c.facet, c.doc, []Op{update(c.s0.Slot, b0, "one, mine")}, "")
	ce := asCode(t, err, chaosdial.CodeConflict)
	hasSub(t, ce, c.s0.Slot)
	eq(t, c.tree(c.doc), before, "tree")
	eq(t, contentOf(t, c.rig, c.s0.Slot), []string{other.BlobIDs[0]}, "content facts")
}

func TestAMultiOpBatchIsAllOrNothingWhenOneUpdateIsStale(t *testing.T) {
	c := twoBlocks(t)
	b0, b1 := blobOf(t, c.s0), blobOf(t, c.s1)
	c.write(c.doc, []Op{update(c.s1.Slot, b1, "two, theirs")})
	before := c.tree(c.doc)
	_, err := WriteContainer(bg, c.facet, c.doc, []Op{update(c.s0.Slot, b0, "one, mine"), update(c.s1.Slot, b1, "two, mine")}, "")
	ce := asCode(t, err, chaosdial.CodeConflict)
	hasSub(t, ce, c.s1.Slot)
	if strings.Contains(ce.Msg, "slot "+c.s0.Slot) {
		t.Fatal("the conflict names the slot that held")
	}
	eq(t, c.tree(c.doc), before, "tree")
	eq(t, contentOf(t, c.rig, c.s0.Slot), []string{b0}, "content facts")
}

func TestAStaleRemoveRefusesConflictAndAFreshOneSucceeds(t *testing.T) {
	c := twoBlocks(t)
	b0 := blobOf(t, c.s0)
	c.write(c.doc, []Op{update(c.s0.Slot, b0, "one, theirs")})
	before := c.tree(c.doc)
	_, err := WriteContainer(bg, c.facet, c.doc, []Op{remove(c.s0.Slot, "a0", b0)}, "")
	hasSub(t, asCode(t, err, chaosdial.CodeConflict), c.s0.Slot)
	eq(t, c.tree(c.doc), before, "tree")

	fresh := blobOf(t, c.tree(c.doc)[0])
	c.write(c.doc, []Op{remove(c.s0.Slot, "a0", fresh)})
	for _, s := range c.tree(c.doc) {
		if s.Slot == c.s0.Slot {
			t.Fatal("a fresh remove did not remove")
		}
	}
}

func TestASlotAlreadyHoldingTwoContentsRefusesBecauseHeldIsExact(t *testing.T) {
	c := twoBlocks(t)
	admit(t, c.dial, []chaosdial.Op{chaosdial.OpAdd(c.s0.Slot, PredContent, chaosdial.Blob("999"))}, "notes")
	_, err := WriteContainer(bg, c.facet, c.doc, []Op{update(c.s0.Slot, blobOf(t, c.s0), "one'")}, "")
	asCode(t, err, chaosdial.CodeConflict)
}

func TestSavesUnsplittableProseAsOneBlock(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	res := r.write(doc, []Op{add("the whole document, one block", "a0")})
	tree := r.tree(doc)
	if res.Noop || len(tree) != 1 || blobOf(t, tree[0]) != res.BlobIDs[0] {
		t.Fatalf("res = %+v, tree = %+v", res, tree)
	}
}

func TestReordersAndRemovesWithoutMinting(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("x", "a0"), add("y", "a1")})
	s := r.tree(doc)
	blobs := r.blobs.Size()
	r.write(doc, []Op{reorder(s[0].Slot, "a0", "a2")})
	r.write(doc, []Op{remove(s[1].Slot, "a1", blobOf(t, s[1]))})
	after := r.tree(doc)
	if r.blobs.Size() != blobs || len(after) != 1 || after[0].Slot != s[0].Slot || after[0].Position != "a2" {
		t.Fatalf("after = %+v with %d blobs", after, r.blobs.Size())
	}
}

func TestTwoAddsInOneSaveGetDistinctBatchLabels(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	res := r.write(doc, []Op{add("p", "a0"), add("q", "a1")})
	if res.Minted[0] == res.Minted[1] {
		t.Fatal("two adds minted one token")
	}
	eq(t, positions(r.read(doc, ReadOpts{}).Blocks), []string{"a0", "a1"}, "positions")
}

func TestCarriesTheAdmitsTxAndNoneWhenTheGateAnswersNone(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	first := r.write(doc, []Op{add("with tx", "a0")})
	if first.Tx == nil {
		t.Fatal("no tx")
	}
	r.dial.admit = withoutTx(r.dial.realAdmit)
	second := r.write(doc, []Op{add("without tx", "a1")})
	if second.Noop || second.Tx != nil {
		t.Fatalf("second = %+v", second)
	}
}

func TestAResultShapeCarriesNoRoutedOrOrphanedKeysAndMintedKeysTheOriginalOpIndex(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("x", "a0")})
	s0 := r.tree(doc)[0]
	res := r.write(doc, []Op{reorder(s0.Slot, "a0", "a5"), add("y", "a9")})
	if res.Noop || !slices.Equal(res.Applied, []int{0, 1}) || len(res.Minted) != 1 || res.Minted[1] == "" || len(res.BlobIDs) != 1 || res.Routed != nil || res.Orphaned != nil {
		t.Fatalf("res = %+v", res)
	}
}

func TestTheSaveLandsAtTheNamedTenantsScope(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc", "documents")
	r.write(doc, []Op{add("x", "a0")}, "documents")
	eq(t, r.dial.lastScope(t), "documents", "scope")
	r.write(doc, []Op{add("y", "a1")})
	eq(t, r.dial.lastScope(t), "notes", "default scope")
	r.facet.Scope = func(tenant string) string { return "env-" + tenant }
	r.write(doc, []Op{add("z", "a2")}, "issues")
	eq(t, r.dial.lastScope(t), "env-issues", "scope through the facet's mapping")
}

func TestFactsAreValidatedBeforeAnythingIsMinted(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	admits := len(r.dial.Admits)
	_, err := WriteContainer(bg, r.facet, doc, []Op{add("ok", "a0"), addFacts("bad", "a1", lit("madeUp", "v"))}, "")
	var fe *SlotFactError
	if !errors.As(err, &fe) || r.blobs.Size() != 0 || len(r.dial.Admits) != admits {
		t.Fatalf("err = %v, %d blobs, %d admits", err, r.blobs.Size(), len(r.dial.Admits)-admits)
	}
}

func TestAnAddMayCarryFactsThatRideTheSameBatch(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	admits := len(r.dial.Admits)
	r.write(doc, []Op{addFacts("born", "a0", lit("authorKind", "agent"))})
	if len(r.dial.Admits) != admits+1 {
		t.Fatal("the facts took their own batch")
	}
	eq(t, factsOf(t, r, doc), []BlockFact{{Predicate: "authorKind", Form: "literal", Value: "agent"}}, "facts")
}

func TestAnUnknownOpKindIsRefusedBeforeAnythingIsMinted(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	_, err := WriteContainer(bg, r.facet, doc, []Op{add("ok", "a0"), {Kind: "frob"}}, "")
	hasSub(t, placementCode(t, err, CodeBadArgs), `write_container: ops[1]: unknown op "frob"`)
	if r.blobs.Size() != 0 {
		t.Fatal("a refused save minted")
	}
}

func TestAPlacementAddIsBornUnderItsPositionHoldsTheOriginsBlobAndMintsOneTokenPerOp(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "shared")
	b := r.note("b")
	w := r.write(b, []Op{addRef(origin, "b7"), add("plain", "b8"), addRef(origin, "b9")})
	eq(t, r.dial.lastOps()[:4], BirthOps(b, "b:b7", "b7", RefFact(origin)), "placement birth ops")
	originBlob := deref(r.block(a, origin).BlobID)
	eq(t, r.dial.lastExpects()[0], heldBlobExpect(origin, PredContent, originBlob), "origin expectation")
	if len(map[string]bool{w.Minted[0]: true, w.Minted[1]: true, w.Minted[2]: true}) != 3 {
		t.Fatal("tokens are not distinct")
	}
	byPos := map[string]Slot{}
	for _, s := range r.tree(b) {
		byPos[s.Position] = s
	}
	if byPos["b7"].Slot != w.Minted[0] || byPos["b8"].Slot != w.Minted[1] || byPos["b9"].Slot != w.Minted[2] ||
		byPos["b7"].Ref != origin || byPos["b8"].BlobID == nil || byPos["b9"].Ref != origin {
		t.Fatalf("tree = %+v", byPos)
	}
	eq(t, r.block(b, w.Minted[0]).Position, "b7", "position")
}

func TestAPlainTextAddLandsExactlyTheSlotsBirthOps(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	w := r.write(c, []Op{add("solo", "a0")})
	slot := r.tree(c)[0]
	eq(t, w.Minted[0], slot.Slot, "minted")
	eq(t, r.dial.lastOps(), BirthOps(c, "b:a0", "a0", ContentFact(blobOf(t, slot))), "ops")
}

func TestAnEditThroughAPlacementHoldsTheReferenceAndTheOriginsBlobAndReportsRouted(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "v1")
	b := r.note("b")
	p := r.place(b, origin, "b0")
	oldBlob := deref(r.block(a, origin).BlobID)
	w := r.write(b, []Op{update(p, oldBlob, "v2")})
	eq(t, r.dial.lastExpects(), []chaosdial.Expect{heldNodeExpect(p, PredRef, origin), heldBlobExpect(origin, PredContent, oldBlob)}, "expects")
	eq(t, w.Routed, map[int]string{0: origin}, "routed")
	next := deref(r.block(a, origin).BlobID)
	w2 := r.write(a, []Op{update(origin, next, "v3")})
	if w2.Orphaned != nil || w2.Routed != nil {
		t.Fatalf("a direct edit = %+v", w2)
	}
	if len(r.dial.lastExpects()) != 1 || r.dial.lastExpects()[0].Predicate != PredContent {
		t.Fatalf("expects = %+v", r.dial.lastExpects())
	}
}

func TestAFactsOnlyEditThroughAPlacementStillHoldsTheReferenceNotTheContent(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "same")
	b := r.note("b")
	p := r.place(b, origin, "b0")
	blob := deref(r.block(a, origin).BlobID)
	r.write(b, []Op{update(p, blob, "same", SlotFact{Predicate: "contentHash"})})
	eq(t, r.dial.lastExpects(), []chaosdial.Expect{heldNodeExpect(p, PredRef, origin)}, "expects")
}

func TestRemovingAPlacementHoldsItsReferenceAndTheOriginsContentADanglingOneOnlyTheReference(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "going")
	b := r.note("b")
	p := r.place(b, origin, "b0")
	src := r.block(a, origin)
	r.write(b, []Op{remove(p, "b0", deref(src.BlobID))})
	eq(t, r.dial.lastExpects(), []chaosdial.Expect{heldNodeExpect(p, PredRef, origin), heldBlobExpect(origin, PredContent, deref(src.BlobID))}, "expects")
	q := r.place(b, origin, "b1")
	r.write(a, []Op{{Kind: KindRemove, Slot: origin, Position: src.Position, BlobID: deref(src.BlobID), Placements: PlacementsOrphan}})
	r.write(b, []Op{remove(q, "b1", "")})
	eq(t, r.dial.lastExpects(), []chaosdial.Expect{heldNodeExpect(q, PredRef, origin)}, "expects of a dangling placement")
}

func TestFactsOnAnOpThatTakesNoneAreNotValidated(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	r.write(c, []Op{add("x", "a0")})
	s := r.tree(c)[0]
	bogus := []SlotFact{lit("madeUp", "v")}
	res := r.write(c, []Op{{Kind: KindReorder, Slot: s.Slot, OldPosition: "a0", Position: "a1", Facts: bogus}})
	if res.Noop {
		t.Fatal("reorder noop")
	}
	res = r.write(c, []Op{{Kind: KindRemove, Slot: s.Slot, Position: "a1", BlobID: blobOf(t, s), Facts: bogus}})
	if res.Noop {
		t.Fatal("remove noop")
	}
}

func TestAFactsOnlyUpdateLeavesTheHeldContentHashAlone(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	r.write(c, []Op{addFacts("v1", "a0", SlotFact{Predicate: "contentHash"})})
	s := r.tree(c)[0]
	r.write(c, []Op{update(s.Slot, blobOf(t, s), "v1", lit("turnsDigest", "0123456789abcdef"))})
	eq(t, predicatesOf(r.dial.lastOps()), []string{"turnsDigest"}, "ops")
}

func seededWindow(t *testing.T, facts ...SlotFact) (*rig, string, Slot) {
	r := newRig(t)
	c := r.note("t", "threads")
	r.write(c, []Op{addFacts("v1", "a0", facts...)})
	return r, c, r.tree(c)[0]
}

func updateWindow(t *testing.T, r *rig, c string, s Slot, facts ...SlotFact) WriteResult {
	t.Helper()
	return r.write(c, []Op{update(s.Slot, blobOf(t, s), "v1", facts...)})
}

func span(from, to, digest string) []SlotFact {
	out := []SlotFact{lit("spanFrom", from), lit("spanTo", to)}
	if digest != "" {
		out = append(out, lit("turnsDigest", digest))
	}
	return out
}

func TestRewritingATurnWindowReplacesTheHeldWindowInsteadOfAddingASecond(t *testing.T) {
	r, c, s := seededWindow(t, span("0", "1116", "aaaaaaaaaaaaaaaa")...)
	updateWindow(t, r, c, s, span("0", "267", "bbbbbbbbbbbbbbbb")...)
	eq(t, factsOf(t, r, c), []BlockFact{
		{Predicate: "spanFrom", Form: "literal", Value: "0"},
		{Predicate: "spanTo", Form: "literal", Value: "267"},
		{Predicate: "turnsDigest", Form: "literal", Value: "bbbbbbbbbbbbbbbb"},
	}, "facts")
}

func TestAnEmptyNewWindowDropsTheHeldDigest(t *testing.T) {
	r, c, s := seededWindow(t, span("0", "9", "aaaaaaaaaaaaaaaa")...)
	updateWindow(t, r, c, s, span("10", "9", "")...)
	eq(t, factsOf(t, r, c), []BlockFact{
		{Predicate: "spanFrom", Form: "literal", Value: "10"},
		{Predicate: "spanTo", Form: "literal", Value: "9"},
	}, "facts")
}

func TestTheSameWindowWrittenAgainIsAnEmptyNoop(t *testing.T) {
	r, c, s := seededWindow(t, span("3", "7", "cccccccccccccccc")...)
	res := updateWindow(t, r, c, s, span("3", "7", "cccccccccccccccc")...)
	if !res.Noop || len(res.Applied) != 0 || len(res.Minted) != 0 {
		t.Fatalf("res = %+v", res)
	}
	eq(t, factsOf(t, r, c), []BlockFact{
		{Predicate: "spanFrom", Form: "literal", Value: "3"},
		{Predicate: "spanTo", Form: "literal", Value: "7"},
		{Predicate: "turnsDigest", Form: "literal", Value: "cccccccccccccccc"},
	}, "facts")
}

func TestAnUpdateCarryingNoSpanLeavesTheWindowAlone(t *testing.T) {
	r, c, s := seededWindow(t, span("3", "7", "cccccccccccccccc")...)
	updateWindow(t, r, c, s, lit("links", "a.md"))
	eq(t, factsOf(t, r, c), []BlockFact{
		{Predicate: "links", Form: "literal", Value: "a.md"},
		{Predicate: "spanFrom", Form: "literal", Value: "3"},
		{Predicate: "spanTo", Form: "literal", Value: "7"},
		{Predicate: "turnsDigest", Form: "literal", Value: "cccccccccccccccc"},
	}, "facts")
}

func TestEitherBoundAloneReplacesItsHeldBound(t *testing.T) {
	r, c, s := seededWindow(t, lit("spanFrom", "0"), lit("spanTo", "5"))
	updateWindow(t, r, c, s, lit("spanFrom", "2"))
	eq(t, factsOf(t, r, c), []BlockFact{{Predicate: "spanFrom", Form: "literal", Value: "2"}, {Predicate: "spanTo", Form: "literal", Value: "5"}}, "after spanFrom")
	s = r.tree(c)[0]
	updateWindow(t, r, c, s, lit("spanTo", "9"))
	eq(t, factsOf(t, r, c), []BlockFact{{Predicate: "spanFrom", Form: "literal", Value: "2"}, {Predicate: "spanTo", Form: "literal", Value: "9"}}, "after spanTo")
}

func TestARewriteReplacesTheSlotsContentHash(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{addFacts("v1", "a0", SlotFact{Predicate: "contentHash"})})
	s := r.tree(doc)[0]
	eq(t, factsOf(t, r, doc), []BlockFact{{Predicate: "contentHash", Form: "literal", Value: TextHash("v1")}}, "born hash")
	r.write(doc, []Op{update(s.Slot, blobOf(t, s), "v2")})
	eq(t, factsOf(t, r, doc), []BlockFact{{Predicate: "contentHash", Form: "literal", Value: TextHash("v2")}}, "rewritten hash")
}

func TestASlotThatCarriesNoHashIsNotGivenOneByAnEdit(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("v1", "a0")})
	s := r.tree(doc)[0]
	r.write(doc, []Op{update(s.Slot, blobOf(t, s), "v2")})
	eq(t, factsOf(t, r, doc), []BlockFact{}, "facts")
}

func TestAHashSentWithTheUpdateReplacesTheHeldOne(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{addFacts("v1", "a0", SlotFact{Predicate: "contentHash"})})
	s := r.tree(doc)[0]
	r.write(doc, []Op{update(s.Slot, blobOf(t, s), "v2", lit("contentHash", TextHash("v2")))})
	eq(t, factsOf(t, r, doc), []BlockFact{{Predicate: "contentHash", Form: "literal", Value: TextHash("v2")}}, "facts")
}

func TestAHashSentWithAnUnchangedTextRelaysTheSameHash(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{addFacts("v1", "a0", SlotFact{Predicate: "contentHash"})})
	s := r.tree(doc)[0]
	res := r.write(doc, []Op{update(s.Slot, blobOf(t, s), "v1", SlotFact{Predicate: "contentHash"})})
	eq(t, factsOf(t, r, doc), []BlockFact{{Predicate: "contentHash", Form: "literal", Value: TextHash("v1")}}, "facts")
	eq(t, res.Applied, []int{0}, "applied")
}

func TestAnUpdateThatSendsNoHashAlsoReplacesItWhenCarryingOtherFacts(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{addFacts("v1", "a0", SlotFact{Predicate: "contentHash"}, lit("authorKind", "ai"))})
	s := r.tree(doc)[0]
	r.write(doc, []Op{update(s.Slot, blobOf(t, s), "v2", lit("quotes", "s#1"))})
	eq(t, factsOf(t, r, doc), []BlockFact{
		{Predicate: "quotes", Form: "literal", Value: "s#1"},
		{Predicate: "authorKind", Form: "literal", Value: "ai"},
		{Predicate: "contentHash", Form: "literal", Value: TextHash("v2")},
	}, "facts")
	_, err := WriteContainer(bg, r.facet, doc, []Op{update(s.Slot, deref(r.block(doc, s.Slot).BlobID), "v3", lit("contentHash", strings.Repeat("0", 64)))}, "")
	var fe *SlotFactError
	if !errors.As(err, &fe) {
		t.Fatalf("err = %v, want a mismatch refusal", err)
	}
}

func TestAnUpdateWhoseTextIsUnchangedButCarriesFactsLandsOnlyTheFacts(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("v1", "a0")})
	s := r.tree(doc)[0]
	blob := blobOf(t, s)
	res := r.write(doc, []Op{update(s.Slot, blob, "v1", lit("turnsDigest", "0123456789abcdef"))})
	if res.Noop || !slices.Equal(res.Applied, []int{0}) || res.BlobIDs[0] != blob {
		t.Fatalf("res = %+v", res)
	}
	eq(t, r.dial.lastExpects(), []chaosdial.Expect{}, "no content CAS")
	for _, o := range r.dial.lastOps() {
		if o["predicate"] == PredContent {
			t.Fatal("a facts-only update repointed")
		}
	}
	eq(t, blobOf(t, r.tree(doc)[0]), blob, "blob")
	eq(t, factsOf(t, r, doc), []BlockFact{{Predicate: "turnsDigest", Form: "literal", Value: "0123456789abcdef"}}, "facts")
	r.write(doc, []Op{update(s.Slot, blob, "v2")})
	eq(t, r.dial.lastExpects(), []chaosdial.Expect{heldBlobExpect(s.Slot, PredContent, blob)}, "a real rewrite holds the old blob")
}

func TestAGuardedReorderHoldsThePositionAsReadAndAnUnguardedOneHoldsNothing(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("one", "a0")})
	slot := r.tree(doc)[0].Slot
	r.write(doc, []Op{{Kind: KindReorder, Slot: slot, OldPosition: "a0", Position: "a1", Guard: true}})
	eq(t, r.dial.lastExpects(), []chaosdial.Expect{heldLiteralExpect(slot, PredPosition, "a0")}, "guarded")
	r.write(doc, []Op{reorder(slot, "a1", "a2")})
	eq(t, r.dial.lastExpects(), []chaosdial.Expect{}, "unguarded")
}

func TestAGuardThatNoLongerHoldsRefusesAsAConflictNamingTheSlot(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("one", "a0")})
	slot := r.tree(doc)[0].Slot
	r.write(doc, []Op{reorder(slot, "a0", "a1")})
	_, err := WriteContainer(bg, r.facet, doc, []Op{{Kind: KindReorder, Slot: slot, OldPosition: "a0", Position: "a2", Guard: true}}, "")
	hasSub(t, asCode(t, err, chaosdial.CodeConflict), slot)
}

func failingWrite(t *testing.T, fail error) (casRig, error) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("a", "a0"), add("b", "a1")})
	tree := r.tree(doc)
	r.dial.admit = func(context.Context, []chaosdial.Op, string, []chaosdial.Expect) (chaosdial.AdmitResult, error) {
		return chaosdial.AdmitResult{}, fail
	}
	_, err := WriteContainer(bg, r.facet, doc, []Op{
		update(tree[0].Slot, blobOf(t, tree[0]), "a2"),
		update(tree[1].Slot, blobOf(t, tree[1]), "b2"),
	}, "")
	return casRig{rig: r, doc: doc, s0: tree[0], s1: tree[1]}, err
}

func TestAConflictNamesTheSlotTheStorePointedAtInCalliopesWords(t *testing.T) {
	c, err := failingWrite(t, &chaosdial.Error{Code: chaosdial.CodeConflict, Msg: "expect[1] s=zz held mismatch"})
	ce := asCode(t, err, chaosdial.CodeConflict)
	if !strings.Contains(ce.Msg, "write_container: conflict — slot "+c.s1.Slot+" no longer holds") || strings.Contains(ce.Msg, c.s0.Slot) ||
		!strings.Contains(ce.Msg, "Nothing was written") || !strings.HasSuffix(ce.Msg, "[expect[1] s=zz held mismatch]") {
		t.Fatalf("message = %s", ce.Msg)
	}
}

func TestAnUnreadableConflictDetailNamesEveryConditionalSlot(t *testing.T) {
	for _, detail := range []string{"something odd", "expect[9] s=q"} {
		c, err := failingWrite(t, &chaosdial.Error{Code: chaosdial.CodeConflict, Msg: detail})
		hasSub(t, err, "slot "+c.s0.Slot+", "+c.s1.Slot+" no longer holds")
	}
}

func TestAMultiDigitExpectationIndexIsRead(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	ops := []Op{}
	for i := range 12 {
		ops = append(ops, add("t"+string(rune('a'+i)), "a"+string(rune('a'+i))))
	}
	r.write(c, ops)
	tree := r.tree(c)
	r.dial.admit = func(context.Context, []chaosdial.Op, string, []chaosdial.Expect) (chaosdial.AdmitResult, error) {
		return chaosdial.AdmitResult{}, &chaosdial.Error{Code: chaosdial.CodeConflict, Msg: "expect[10] s=zz"}
	}
	ups := []Op{}
	for _, s := range tree {
		ups = append(ups, update(s.Slot, blobOf(t, s), s.Slot[:4]+"x"))
	}
	_, err := WriteContainer(bg, r.facet, c, ups, "")
	hasSub(t, err, "slot "+tree[10].Slot+" no longer holds")
}

func TestAnyOtherFailurePassesThroughUntouched(t *testing.T) {
	wire := &chaosdial.Error{Code: chaosdial.CodeWireError, Msg: "boom"}
	_, err := failingWrite(t, wire)
	if err != error(wire) {
		t.Fatalf("err = %v, want the wire error itself", err)
	}
	plain := errors.New("plain")
	if _, err := failingWrite(t, plain); err != plain {
		t.Fatalf("err = %v, want the plain error itself", err)
	}
}

func TestAnAddWhoseTokenTheGateDidNotAnswerIsAbsentFromMinted(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	r.dial.admit = func(context.Context, []chaosdial.Op, string, []chaosdial.Expect) (chaosdial.AdmitResult, error) {
		return chaosdial.AdmitResult{Admitted: true, Minted: []string{}, Violations: []any{}}, nil
	}
	w := r.write(c, []Op{add("x", "a0")})
	if len(w.Minted) != 0 || !slices.Equal(w.Applied, []int{0}) {
		t.Fatalf("w = %+v", w)
	}
}

func TestADefaultTenantIsNotesAndAnEmptyBatchNetsToNothing(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	res := r.write(doc, nil)
	if !res.Noop || len(r.dial.Admits) != 1 {
		t.Fatalf("res = %+v with %d admits", res, len(r.dial.Admits))
	}
}

func TestContainerOpsNarrowsWireOpsAndRefusesAnAddWithBothOrNeither(t *testing.T) {
	text, ref := Str("prose"), Str(strings.Repeat("c", 64))
	got, detail := ContainerOps([]WireOp{
		{Op: KindAdd, Text: text, Position: "a0", Facts: []SlotFact{lit("authorKind", "ai")}},
		{Op: KindAdd, Ref: ref, Position: "a1"},
		{Op: KindUpdate, Slot: "s", OldBlobID: "7", Text: text},
		{Op: KindReorder, Slot: "s", OldPosition: "a0", Position: "a1"},
		{Op: KindRemove, Slot: "s", Position: "a1", BlobID: "7", Placements: PlacementsOrphan},
	})
	eq(t, detail, "", "detail")
	eq(t, got, []Op{
		{Kind: KindAdd, Text: "prose", Position: "a0", Facts: []SlotFact{lit("authorKind", "ai")}},
		{Kind: KindAdd, Ref: ref, Position: "a1"},
		{Kind: KindUpdate, Slot: "s", OldBlobID: "7", Text: "prose"},
		{Kind: KindReorder, Slot: "s", OldPosition: "a0", Position: "a1"},
		{Kind: KindRemove, Slot: "s", Position: "a1", BlobID: "7", Placements: PlacementsOrphan},
	}, "ops")
	for _, bad := range []WireOp{{Op: KindAdd, Position: "a0"}, {Op: KindAdd, Text: text, Ref: ref, Position: "a0"}} {
		got, detail := ContainerOps([]WireOp{{Op: KindReorder, Slot: "s"}, bad})
		if got != nil || detail != "ops[1]: an add sends exactly one of text or ref" {
			t.Fatalf("got %v, %q", got, detail)
		}
	}
}

func TestTheCensusReapsAnOrphanAndNeverTouchesTheReferenced(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("referenced prose", "a0")})
	orphan, err := r.blobs.Mint(bg, "orphaned by a crashed save")
	noErr(t, err)
	gc := newGc(r.blobs)
	deps := censusDeps(gc, r.dial)
	round1 := census(t, deps, false)
	eq(t, round1.Marked, []string{orphan}, "marked")
	if !round1.Complete || len(round1.Reaped) != 0 || r.blobs.Size() != 2 {
		t.Fatalf("round 1 = %+v", round1)
	}
	round2 := census(t, deps, true)
	eq(t, round2.Reaped, []string{orphan}, "reaped")
	if !round2.Executed || r.blobs.Size() != 1 {
		t.Fatalf("round 2 = %+v", round2)
	}
	if _, ok, _ := r.blobs.FindByContent(bg, "referenced prose"); !ok {
		t.Fatal("the referenced blob was reaped")
	}
}

func TestAMarkedBlobLaterReferencedIsSpared(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	pending, err := r.blobs.Mint(bg, "minted for a save in flight")
	noErr(t, err)
	deps := censusDeps(newGc(r.blobs), r.dial)
	eq(t, census(t, deps, false).Marked, []string{pending}, "round 1")
	r.write(doc, []Op{add("minted for a save in flight", "a0")})
	round2 := census(t, deps, true)
	if len(round2.Reaped) != 0 || len(round2.Marked) != 0 {
		t.Fatalf("round 2 = %+v", round2)
	}
}

func TestAnIncompleteCensusMarksAndReapsNothing(t *testing.T) {
	r := newRig(t)
	if _, err := r.blobs.Mint(bg, "orphan under a broken reporter"); err != nil {
		t.Fatal(err)
	}
	gc := newGc(r.blobs)
	r.dial.FailHeldBlobs = true
	report := census(t, censusDeps(gc, r.dial), true)
	if report.Complete || report.Executed || len(report.Marked) != 0 || len(report.Reaped) != 0 {
		t.Fatalf("report = %+v", report)
	}
	for _, rp := range report.Reporters {
		if rp.OK {
			t.Fatalf("reporter %+v answered", rp)
		}
	}
	marks, _ := gc.ReadMarks(bg)
	eq(t, len(marks), 0, "marks")
}

func TestTheCensusReportsDanglingReferencesAndNeverFixesThem(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	admit(t, r.dial, BirthOps(doc, "b:a0", "a0", ContentFact("424242")), "notes")
	report := census(t, censusDeps(newGc(r.blobs), r.dial), false)
	eq(t, report.Dangling, []string{"424242"}, "dangling")
	if !report.Complete {
		t.Fatal("incomplete")
	}
}
