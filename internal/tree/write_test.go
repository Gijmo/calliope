package tree

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func predicatesOf(t *testing.T, ops []chaosdial.Op) []string {
	t.Helper()
	out := make([]string, 0, len(ops))
	for _, o := range ops {
		out = append(out, asserts.As[string](t, o["predicate"]))
	}

	return out
}

func TestSavesAThreeBlockDocumentThenEditsOneBlock(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	first := rig.write(doc, []Op{add("alpha", "a0"), add("beta", "a1"), add("gamma", "a2")})
	if first.Noop || len(first.Minted) != 3 || rig.blobs.Size() != 3 {
		t.Fatalf("first = %+v with %d blobs", first, rig.blobs.Size())
	}
	tree := rig.tree(doc)
	admits := len(rig.dial.Admits)
	edit := rig.write(doc, []Op{update(tree[1].Slot, blobOf(t, tree[1]), "beta, revised")})
	if edit.Noop || rig.blobs.Size() != 4 || len(rig.dial.Admits) != admits+1 {
		t.Fatalf("edit = %+v, %d blobs, %d admits", edit, rig.blobs.Size(), len(rig.dial.Admits)-admits)
	}
	after := rig.tree(doc)
	eq(t, []string{blobOf(t, after[0]), blobOf(t, after[1]), blobOf(t, after[2])},
		[]string{blobOf(t, tree[0]), edit.BlobIDs[0], blobOf(t, tree[2])}, "blobs after the edit")
	for i := range tree {
		if after[i].Slot != tree[i].Slot {
			t.Fatal("an edit changed a slot's identity")
		}
	}
}

func TestNetsIdenticalContentToNothing(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{add("stable prose", "a0")})
	slot := rig.tree(doc)[0]
	blobs, admits := rig.blobs.Size(), len(rig.dial.Admits)
	res := rig.write(doc, []Op{update(slot.Slot, blobOf(t, slot), "stable prose")})
	if !res.Noop || len(res.Applied) != 0 || rig.blobs.Size() != blobs || len(rig.dial.Admits) != admits {
		t.Fatalf("res = %+v", res)
	}
	eq(
		t,
		res,
		WriteResult{Noop: true, Applied: []int{}, Minted: map[int]string{}, BlobIDs: map[int]string{0: blobOf(t, slot)}},
		"a netted-out save",
	)
}

func TestCarriesOnlyTheRealOpsOfAMixedBatch(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{add(testOne, "a0"), add("two", "a1")})
	tree := rig.tree(doc)
	admits := len(rig.dial.Admits)
	res := rig.write(
		doc,
		[]Op{update(tree[0].Slot, blobOf(t, tree[0]), testOne), update(tree[1].Slot, blobOf(t, tree[1]), "two'")},
	)
	if res.Noop || !slices.Equal(res.Applied, []int{1}) || len(rig.dial.Admits) != admits+1 {
		t.Fatalf("res = %+v", res)
	}
	eq(t, predicatesOf(t, rig.dial.lastOps()), []string{PredContent, PredContent}, "ops of the batch")
}

func TestARefusalIsSurfacedLeavesOrphansAndChangesNoTree(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{add("kept", "a0")})
	before := rig.tree(doc)
	rig.dial.RefuseAll([]any{map[string]any{"check": "shape", "detail": "fixture says no"}})
	_, err := WriteContainer(bg, rig.facet, doc, []Op{add("refused prose", "a1")}, "")
	ce := asCode(t, err, chaosdial.CodeAdmitRefused)
	eq(t, ce.Violations, []any{map[string]any{"check": "shape", "detail": "fixture says no"}}, "violations")
	eq(
		t,
		ce.Msg,
		"write_container: the gate refused the batch (minted blobs remain as orphans for the census; no tree change landed)",
		"message",
	)
	rig.dial.AcceptAll()
	if _, ok, _ := rig.blobs.FindByContent(bg, "refused prose"); !ok {
		t.Fatal("the minted blob was not left as an orphan")
	}
	eq(t, rig.tree(doc), before, "tree")
}

type casRig struct {
	*rig

	doc    string
	s0, s1 Slot
}

func twoBlocks(t *testing.T) casRig {
	t.Helper()
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add(testOne, "a0"), add("two", "a1")})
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
	t.Parallel()
	c := twoBlocks(t)
	b0 := blobOf(t, c.s0)
	c.write(c.doc, []Op{update(c.s0.Slot, b0, "one'")})
	eq(t, c.dial.lastExpects(), []chaosdial.Expect{heldBlobExpect(c.s0.Slot, PredContent, b0)}, "expects")
}

func TestAMatchingOldBlobIDSucceedsAndLeavesOneContentFact(t *testing.T) {
	t.Parallel()
	c := twoBlocks(t)
	res := c.write(c.doc, []Op{update(c.s0.Slot, blobOf(t, c.s0), "one'")})
	if res.Noop {
		t.Fatal("noop")
	}
	eq(t, contentOf(t, c.rig, c.s0.Slot), []string{res.BlobIDs[0]}, "content facts")
}

func TestAStaleOldBlobIDRefusesAsConflictNamingTheSlotWritingNothing(t *testing.T) {
	t.Parallel()
	casRig := twoBlocks(t)
	b0 := blobOf(t, casRig.s0)
	other := casRig.write(casRig.doc, []Op{update(casRig.s0.Slot, b0, "one, theirs")})
	before := casRig.tree(casRig.doc)
	_, err := WriteContainer(bg, casRig.facet, casRig.doc, []Op{update(casRig.s0.Slot, b0, "one, mine")}, "")
	ce := asCode(t, err, chaosdial.CodeConflict)
	hasSub(t, ce, casRig.s0.Slot)
	eq(t, casRig.tree(casRig.doc), before, "tree")
	eq(t, contentOf(t, casRig.rig, casRig.s0.Slot), []string{other.BlobIDs[0]}, "content facts")
}

func TestAMultiOpBatchIsAllOrNothingWhenOneUpdateIsStale(t *testing.T) {
	t.Parallel()
	casRig := twoBlocks(t)
	b0, b1 := blobOf(t, casRig.s0), blobOf(t, casRig.s1)
	casRig.write(casRig.doc, []Op{update(casRig.s1.Slot, b1, "two, theirs")})
	before := casRig.tree(casRig.doc)
	_, err := WriteContainer(
		bg,
		casRig.facet,
		casRig.doc,
		[]Op{update(casRig.s0.Slot, b0, "one, mine"), update(casRig.s1.Slot, b1, "two, mine")},
		"",
	)
	ce := asCode(t, err, chaosdial.CodeConflict)
	hasSub(t, ce, casRig.s1.Slot)
	if strings.Contains(ce.Msg, "slot "+casRig.s0.Slot) {
		t.Fatal("the conflict names the slot that held")
	}
	eq(t, casRig.tree(casRig.doc), before, "tree")
	eq(t, contentOf(t, casRig.rig, casRig.s0.Slot), []string{b0}, "content facts")
}

func TestAStaleRemoveRefusesConflictAndAFreshOneSucceeds(t *testing.T) {
	t.Parallel()
	casRig := twoBlocks(t)
	b0 := blobOf(t, casRig.s0)
	casRig.write(casRig.doc, []Op{update(casRig.s0.Slot, b0, "one, theirs")})
	before := casRig.tree(casRig.doc)
	_, err := WriteContainer(bg, casRig.facet, casRig.doc, []Op{remove(casRig.s0.Slot, "a0", b0)}, "")
	hasSub(t, asCode(t, err, chaosdial.CodeConflict), casRig.s0.Slot)
	eq(t, casRig.tree(casRig.doc), before, "tree")

	fresh := blobOf(t, casRig.tree(casRig.doc)[0])
	casRig.write(casRig.doc, []Op{remove(casRig.s0.Slot, "a0", fresh)})
	for _, s := range casRig.tree(casRig.doc) {
		if s.Slot == casRig.s0.Slot {
			t.Fatal("a fresh remove did not remove")
		}
	}
}

func TestASlotAlreadyHoldingTwoContentsRefusesBecauseHeldIsExact(t *testing.T) {
	t.Parallel()
	c := twoBlocks(t)
	admit(t, c.dial, []chaosdial.Op{chaosdial.OpAdd(c.s0.Slot, PredContent, chaosdial.Blob("999"))}, testNotes)
	_, err := WriteContainer(bg, c.facet, c.doc, []Op{update(c.s0.Slot, blobOf(t, c.s0), "one'")}, "")
	_ = asCode(t, err, chaosdial.CodeConflict)
}

func TestSavesUnsplittableProseAsOneBlock(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	doc := r.note("doc")
	res := r.write(doc, []Op{add("the whole document, one block", "a0")})
	tree := r.tree(doc)
	if res.Noop || len(tree) != 1 || blobOf(t, tree[0]) != res.BlobIDs[0] {
		t.Fatalf("res = %+v, tree = %+v", res, tree)
	}
}

func TestReordersAndRemovesWithoutMinting(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{add("x", "a0"), add("y", "a1")})
	s := rig.tree(doc)
	blobs := rig.blobs.Size()
	rig.write(doc, []Op{reorder(s[0].Slot, "a0", "a2")})
	rig.write(doc, []Op{remove(s[1].Slot, "a1", blobOf(t, s[1]))})
	after := rig.tree(doc)
	if rig.blobs.Size() != blobs || len(after) != 1 || after[0].Slot != s[0].Slot || after[0].Position != "a2" {
		t.Fatalf("after = %+v with %d blobs", after, rig.blobs.Size())
	}
}

func TestTwoAddsInOneSaveGetDistinctBatchLabels(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	res := rig.write(doc, []Op{add("p", "a0"), add("q", "a1")})
	if res.Minted[0] == res.Minted[1] {
		t.Fatal("two adds minted one token")
	}
	eq(t, positions(rig.read(doc, ReadOpts{}).Blocks), []string{"a0", "a1"}, "positions")
}

func TestCarriesTheAdmitsTxAndNoneWhenTheGateAnswersNone(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	first := rig.write(doc, []Op{add("with tx", "a0")})
	if first.Tx == nil {
		t.Fatal("no tx")
	}
	rig.dial.admit = withoutTx(rig.dial.realAdmit)
	second := rig.write(doc, []Op{add("without tx", "a1")})
	if second.Noop || second.Tx != nil {
		t.Fatalf("second = %+v", second)
	}
}

func TestAResultShapeCarriesNoRoutedOrOrphanedKeysAndMintedKeysTheOriginalOpIndex(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("x", "a0")})
	s0 := r.tree(doc)[0]
	res := r.write(doc, []Op{reorder(s0.Slot, "a0", "a5"), add("y", "a9")})
	if res.Noop || !slices.Equal(res.Applied, []int{0, 1}) || len(res.Minted) != 1 || res.Minted[1] == "" ||
		len(res.BlobIDs) != 1 ||
		res.Routed != nil ||
		res.Orphaned != nil {
		t.Fatalf("res = %+v", res)
	}
}

func TestTheSaveLandsAtTheNamedTenantsScope(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc", "documents")
	rig.write(doc, []Op{add("x", "a0")}, "documents")
	eq(t, rig.dial.lastScope(t), "documents", "scope")
	rig.write(doc, []Op{add("y", "a1")})
	eq(t, rig.dial.lastScope(t), testNotes, "default scope")
	rig.facet.Scope = func(tenant string) string { return "env-" + tenant }
	rig.write(doc, []Op{add("z", "a2")}, "issues")
	eq(t, rig.dial.lastScope(t), "env-issues", "scope through the facet's mapping")
}

func TestFactsAreValidatedBeforeAnythingIsMinted(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	admits := len(rig.dial.Admits)
	_, err := WriteContainer(bg, rig.facet, doc, []Op{add("ok", "a0"), addFacts("bad", "a1", lit("madeUp", "v"))}, "")
	var fe *SlotFactError
	if !errors.As(err, &fe) || rig.blobs.Size() != 0 || len(rig.dial.Admits) != admits {
		t.Fatalf("err = %v, %d blobs, %d admits", err, rig.blobs.Size(), len(rig.dial.Admits)-admits)
	}
}

func TestAnAddMayCarryFactsThatRideTheSameBatch(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	admits := len(rig.dial.Admits)
	rig.write(doc, []Op{addFacts("born", "a0", lit(authorkind, "agent"))})
	if len(rig.dial.Admits) != admits+1 {
		t.Fatal("the facts took their own batch")
	}
	eq(t, factsOf(t, rig, doc), []BlockFact{{Predicate: authorkind, Form: literal2, Value: "agent"}}, "facts")
}

func TestAnUnknownOpKindIsRefusedBeforeAnythingIsMinted(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	doc := r.note("doc")
	_, err := WriteContainer(bg, r.facet, doc, []Op{add("ok", "a0"), {Kind: "frob"}}, "")
	hasSub(t, placementCode(t, err, CodeBadArgs), `write_container: ops[1]: unknown op "frob"`)
	if r.blobs.Size() != 0 {
		t.Fatal("a refused save minted")
	}
}

func TestAPlacementAddIsBornUnderItsPositionHoldsTheOriginsBlobAndMintsOneTokenPerOp(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	a, origin := rig.withBlock("a", "shared")
	buf := rig.note("b")
	writeResult := rig.write(buf, []Op{addRef(origin, "b7"), add("plain", "b8"), addRef(origin, "b9")})
	eq(t, rig.dial.lastOps()[:4], BirthOps(buf, "b:b7", "b7", RefFact(origin)), "placement birth ops")
	originBlob := deref(rig.block(a, origin).BlobID)
	eq(t, rig.dial.lastExpects()[0], heldBlobExpect(origin, PredContent, originBlob), "origin expectation")
	if len(map[string]bool{writeResult.Minted[0]: true, writeResult.Minted[1]: true, writeResult.Minted[2]: true}) != 3 {
		t.Fatal("tokens are not distinct")
	}
	byPos := map[string]Slot{}
	for _, s := range rig.tree(buf) {
		byPos[s.Position] = s
	}
	if byPos["b7"].Slot != writeResult.Minted[0] || byPos["b8"].Slot != writeResult.Minted[1] ||
		byPos["b9"].Slot != writeResult.Minted[2] ||
		byPos["b7"].Ref != origin || byPos["b8"].BlobID == nil || byPos["b9"].Ref != origin {
		t.Fatalf("tree = %+v", byPos)
	}
	eq(t, rig.block(buf, writeResult.Minted[0]).Position, "b7", "position")
}

func TestAPlainTextAddLandsExactlyTheSlotsBirthOps(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.note("c")
	w := r.write(c, []Op{add("solo", "a0")})
	slot := r.tree(c)[0]
	eq(t, w.Minted[0], slot.Slot, "minted")
	eq(t, r.dial.lastOps(), BirthOps(c, "b:a0", "a0", ContentFact(blobOf(t, slot))), "ops")
}

func TestAnEditThroughAPlacementHoldsTheReferenceAndTheOriginsBlobAndReportsRouted(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	arg, origin := rig.withBlock("a", "v1")
	b := rig.note("b")
	pool := rig.place(b, origin, "b0")
	oldBlob := deref(rig.block(arg, origin).BlobID)
	writeResult := rig.write(b, []Op{update(pool, oldBlob, "v2")})
	eq(
		t,
		rig.dial.lastExpects(),
		[]chaosdial.Expect{heldNodeExpect(pool, PredRef, origin), heldBlobExpect(origin, PredContent, oldBlob)},
		"expects",
	)
	eq(t, writeResult.Routed, map[int]string{0: origin}, "routed")
	next := deref(rig.block(arg, origin).BlobID)
	w2 := rig.write(arg, []Op{update(origin, next, "v3")})
	if w2.Orphaned != nil || w2.Routed != nil {
		t.Fatalf("a direct edit = %+v", w2)
	}
	if len(rig.dial.lastExpects()) != 1 || rig.dial.lastExpects()[0].Predicate != PredContent {
		t.Fatalf("expects = %+v", rig.dial.lastExpects())
	}
}

func TestAFactsOnlyEditThroughAPlacementStillHoldsTheReferenceNotTheContent(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	a, origin := rig.withBlock("a", "same")
	b := rig.note("b")
	p := rig.place(b, origin, "b0")
	blob := deref(rig.block(a, origin).BlobID)
	rig.write(b, []Op{update(p, blob, "same", SlotFact{Predicate: contenthash})})
	eq(t, rig.dial.lastExpects(), []chaosdial.Expect{heldNodeExpect(p, PredRef, origin)}, "expects")
}

func TestRemovingAPlacementHoldsItsReferenceAndTheOriginsContentADanglingOneOnlyTheReference(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	arg, origin := rig.withBlock("a", "going")
	buf := rig.note("b")
	pool := rig.place(buf, origin, "b0")
	src := rig.block(arg, origin)
	rig.write(buf, []Op{remove(pool, "b0", deref(src.BlobID))})
	eq(
		t,
		rig.dial.lastExpects(),
		[]chaosdial.Expect{heldNodeExpect(pool, PredRef, origin), heldBlobExpect(origin, PredContent, deref(src.BlobID))},
		"expects",
	)
	queue := rig.place(buf, origin, "b1")
	rig.write(
		arg,
		[]Op{
			{Kind: KindRemove, Slot: origin, Position: src.Position, BlobID: deref(src.BlobID), Placements: PlacementsOrphan},
		},
	)
	rig.write(buf, []Op{remove(queue, "b1", "")})
	eq(
		t,
		rig.dial.lastExpects(),
		[]chaosdial.Expect{heldNodeExpect(queue, PredRef, origin)},
		"expects of a dangling placement",
	)
}

func TestFactsOnAnOpThatTakesNoneAreNotValidated(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	client := rig.note("c")
	rig.write(client, []Op{add("x", "a0")})
	slot := rig.tree(client)[0]
	bogus := []SlotFact{lit("madeUp", "v")}
	res := rig.write(client, []Op{{Kind: KindReorder, Slot: slot.Slot, OldPosition: "a0", Position: "a1", Facts: bogus}})
	if res.Noop {
		t.Fatal("reorder noop")
	}
	res = rig.write(
		client,
		[]Op{{Kind: KindRemove, Slot: slot.Slot, Position: "a1", BlobID: blobOf(t, slot), Facts: bogus}},
	)
	if res.Noop {
		t.Fatal("remove noop")
	}
}

func TestAFactsOnlyUpdateLeavesTheHeldContentHashAlone(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.note("c")
	r.write(c, []Op{addFacts("v1", "a0", SlotFact{Predicate: contenthash})})
	s := r.tree(c)[0]
	r.write(c, []Op{update(s.Slot, blobOf(t, s), "v1", lit(turnsdigest, "0123456789abcdef"))})
	eq(t, predicatesOf(t, r.dial.lastOps()), []string{turnsdigest}, "ops")
}

func seededWindow(t *testing.T, facts ...SlotFact) (*rig, string, Slot) {
	t.Helper()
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
	out := []SlotFact{lit(spanfrom, from), lit(spanto, to)}
	if digest != "" {
		out = append(out, lit(turnsdigest, digest))
	}

	return out
}

func TestRewritingATurnWindowReplacesTheHeldWindowInsteadOfAddingASecond(t *testing.T) {
	t.Parallel()
	r, c, s := seededWindow(t, span("0", "1116", "aaaaaaaaaaaaaaaa")...)
	updateWindow(t, r, c, s, span("0", "267", "bbbbbbbbbbbbbbbb")...)
	eq(t, factsOf(t, r, c), []BlockFact{
		{Predicate: spanfrom, Form: literal2, Value: "0"},
		{Predicate: spanto, Form: literal2, Value: "267"},
		{Predicate: turnsdigest, Form: literal2, Value: "bbbbbbbbbbbbbbbb"},
	}, "facts")
}

func TestAnEmptyNewWindowDropsTheHeldDigest(t *testing.T) {
	t.Parallel()
	r, c, s := seededWindow(t, span("0", "9", "aaaaaaaaaaaaaaaa")...)
	updateWindow(t, r, c, s, span("10", "9", "")...)
	eq(t, factsOf(t, r, c), []BlockFact{
		{Predicate: spanfrom, Form: literal2, Value: "10"},
		{Predicate: spanto, Form: literal2, Value: "9"},
	}, "facts")
}

func TestTheSameWindowWrittenAgainIsAnEmptyNoop(t *testing.T) {
	t.Parallel()
	r, c, s := seededWindow(t, span("3", "7", "cccccccccccccccc")...)
	res := updateWindow(t, r, c, s, span("3", "7", "cccccccccccccccc")...)
	if !res.Noop || len(res.Applied) != 0 || len(res.Minted) != 0 {
		t.Fatalf("res = %+v", res)
	}
	eq(t, factsOf(t, r, c), []BlockFact{
		{Predicate: spanfrom, Form: literal2, Value: "3"},
		{Predicate: spanto, Form: literal2, Value: "7"},
		{Predicate: turnsdigest, Form: literal2, Value: "cccccccccccccccc"},
	}, "facts")
}

func TestAnUpdateCarryingNoSpanLeavesTheWindowAlone(t *testing.T) {
	t.Parallel()
	r, c, s := seededWindow(t, span("3", "7", "cccccccccccccccc")...)
	updateWindow(t, r, c, s, lit(links, "a.md"))
	eq(t, factsOf(t, r, c), []BlockFact{
		{Predicate: links, Form: literal2, Value: "a.md"},
		{Predicate: spanfrom, Form: literal2, Value: "3"},
		{Predicate: spanto, Form: literal2, Value: "7"},
		{Predicate: turnsdigest, Form: literal2, Value: "cccccccccccccccc"},
	}, "facts")
}

func TestEitherBoundAloneReplacesItsHeldBound(t *testing.T) {
	t.Parallel()
	rig, client, slot := seededWindow(t, lit(spanfrom, "0"), lit(spanto, "5"))
	updateWindow(t, rig, client, slot, lit(spanfrom, "2"))
	eq(
		t,
		factsOf(t, rig, client),
		[]BlockFact{{Predicate: spanfrom, Form: literal2, Value: "2"}, {Predicate: spanto, Form: literal2, Value: "5"}},
		"after spanFrom",
	)
	slot = rig.tree(client)[0]
	updateWindow(t, rig, client, slot, lit(spanto, "9"))
	eq(
		t,
		factsOf(t, rig, client),
		[]BlockFact{{Predicate: spanfrom, Form: literal2, Value: "2"}, {Predicate: spanto, Form: literal2, Value: "9"}},
		"after spanTo",
	)
}

func TestARewriteReplacesTheSlotsContentHash(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{addFacts("v1", "a0", SlotFact{Predicate: contenthash})})
	s := rig.tree(doc)[0]
	eq(t, factsOf(t, rig, doc), []BlockFact{{Predicate: contenthash, Form: literal2, Value: TextHash("v1")}}, "born hash")
	rig.write(doc, []Op{update(s.Slot, blobOf(t, s), "v2")})
	eq(
		t,
		factsOf(t, rig, doc),
		[]BlockFact{{Predicate: contenthash, Form: literal2, Value: TextHash("v2")}},
		"rewritten hash",
	)
}

func TestASlotThatCarriesNoHashIsNotGivenOneByAnEdit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("v1", "a0")})
	s := r.tree(doc)[0]
	r.write(doc, []Op{update(s.Slot, blobOf(t, s), "v2")})
	eq(t, factsOf(t, r, doc), []BlockFact{}, "facts")
}

func TestAHashSentWithTheUpdateReplacesTheHeldOne(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{addFacts("v1", "a0", SlotFact{Predicate: contenthash})})
	s := r.tree(doc)[0]
	r.write(doc, []Op{update(s.Slot, blobOf(t, s), "v2", lit(contenthash, TextHash("v2")))})
	eq(t, factsOf(t, r, doc), []BlockFact{{Predicate: contenthash, Form: literal2, Value: TextHash("v2")}}, "facts")
}

func TestAHashSentWithAnUnchangedTextRelaysTheSameHash(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{addFacts("v1", "a0", SlotFact{Predicate: contenthash})})
	s := r.tree(doc)[0]
	res := r.write(doc, []Op{update(s.Slot, blobOf(t, s), "v1", SlotFact{Predicate: contenthash})})
	eq(t, factsOf(t, r, doc), []BlockFact{{Predicate: contenthash, Form: literal2, Value: TextHash("v1")}}, "facts")
	eq(t, res.Applied, []int{0}, "applied")
}

func TestAnUpdateThatSendsNoHashAlsoReplacesItWhenCarryingOtherFacts(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{addFacts("v1", "a0", SlotFact{Predicate: contenthash}, lit(authorkind, "ai"))})
	slot := rig.tree(doc)[0]
	rig.write(doc, []Op{update(slot.Slot, blobOf(t, slot), "v2", lit(quotes, "s#1"))})
	eq(t, factsOf(t, rig, doc), []BlockFact{
		{Predicate: quotes, Form: literal2, Value: "s#1"},
		{Predicate: authorkind, Form: literal2, Value: "ai"},
		{Predicate: contenthash, Form: literal2, Value: TextHash("v2")},
	}, "facts")
	_, err := WriteContainer(
		bg,
		rig.facet,
		doc,
		[]Op{update(slot.Slot, deref(rig.block(doc, slot.Slot).BlobID), "v3", lit(contenthash, strings.Repeat("0", 64)))},
		"",
	)
	if _, ok := errors.AsType[*SlotFactError](err); !ok {
		t.Fatalf("err = %v, want a mismatch refusal", err)
	}
}

func TestAnUpdateWhoseTextIsUnchangedButCarriesFactsLandsOnlyTheFacts(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{add("v1", "a0")})
	slot := rig.tree(doc)[0]
	blob := blobOf(t, slot)
	res := rig.write(doc, []Op{update(slot.Slot, blob, "v1", lit(turnsdigest, "0123456789abcdef"))})
	if res.Noop || !slices.Equal(res.Applied, []int{0}) || res.BlobIDs[0] != blob {
		t.Fatalf("res = %+v", res)
	}
	eq(t, rig.dial.lastExpects(), []chaosdial.Expect{}, "no content CAS")
	for _, o := range rig.dial.lastOps() {
		if o["predicate"] == PredContent {
			t.Fatal("a facts-only update repointed")
		}
	}
	eq(t, blobOf(t, rig.tree(doc)[0]), blob, "blob")
	eq(t, factsOf(t, rig, doc), []BlockFact{{Predicate: turnsdigest, Form: literal2, Value: "0123456789abcdef"}}, "facts")
	rig.write(doc, []Op{update(slot.Slot, blob, "v2")})
	eq(
		t,
		rig.dial.lastExpects(),
		[]chaosdial.Expect{heldBlobExpect(slot.Slot, PredContent, blob)},
		"a real rewrite holds the old blob",
	)
}

func TestAGuardedReorderHoldsThePositionAsReadAndAnUnguardedOneHoldsNothing(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{add(testOne, "a0")})
	slot := rig.tree(doc)[0].Slot
	rig.write(doc, []Op{{Kind: KindReorder, Slot: slot, OldPosition: "a0", Position: "a1", Guard: true}})
	eq(t, rig.dial.lastExpects(), []chaosdial.Expect{heldLiteralExpect(slot, PredPosition, "a0")}, "guarded")
	rig.write(doc, []Op{reorder(slot, "a1", "a2")})
	eq(t, rig.dial.lastExpects(), []chaosdial.Expect{}, "unguarded")
}

func TestAGuardThatNoLongerHoldsRefusesAsAConflictNamingTheSlot(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{add(testOne, "a0")})
	slot := rig.tree(doc)[0].Slot
	rig.write(doc, []Op{reorder(slot, "a0", "a1")})
	_, err := WriteContainer(
		bg,
		rig.facet,
		doc,
		[]Op{{Kind: KindReorder, Slot: slot, OldPosition: "a0", Position: "a2", Guard: true}},
		"",
	)
	hasSub(t, asCode(t, err, chaosdial.CodeConflict), slot)
}

func failingWrite(t *testing.T, fail error) (casRig, error) {
	t.Helper()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{add("a", "a0"), add("b", "a1")})
	tree := rig.tree(doc)
	rig.dial.admit = func(context.Context, []chaosdial.Op, string, []chaosdial.Expect) (chaosdial.AdmitResult, error) {
		return chaosdial.AdmitResult{}, fail
	}
	_, err := WriteContainer(bg, rig.facet, doc, []Op{
		update(tree[0].Slot, blobOf(t, tree[0]), "a2"),
		update(tree[1].Slot, blobOf(t, tree[1]), "b2"),
	}, "")

	return casRig{rig: rig, doc: doc, s0: tree[0], s1: tree[1]}, err
}

func TestAConflictNamesTheSlotTheStorePointedAtInCalliopesWords(t *testing.T) {
	t.Parallel()
	c, err := failingWrite(t, &chaosdial.Error{Code: chaosdial.CodeConflict, Msg: "expect[1] s=zz held mismatch"})
	ce := asCode(t, err, chaosdial.CodeConflict)
	if !strings.Contains(ce.Msg, "write_container: conflict — slot "+c.s1.Slot+" no longer holds") ||
		strings.Contains(ce.Msg, c.s0.Slot) ||
		!strings.Contains(ce.Msg, "Nothing was written") || !strings.HasSuffix(ce.Msg, "[expect[1] s=zz held mismatch]") {
		t.Fatalf("message = %s", ce.Msg)
	}
}

func TestAnUnreadableConflictDetailNamesEveryConditionalSlot(t *testing.T) {
	t.Parallel()
	for _, detail := range []string{"something odd", "expect[9] s=q"} {
		c, err := failingWrite(t, &chaosdial.Error{Code: chaosdial.CodeConflict, Msg: detail})
		hasSub(t, err, "slot "+c.s0.Slot+", "+c.s1.Slot+" no longer holds")
	}
}

func TestAMultiDigitExpectationIndexIsRead(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	client := rig.note("c")
	ops := make([]Op, 0, 12)
	for i := range 12 {
		ops = append(ops, add("t"+string(rune('a'+i)), "a"+string(rune('a'+i))))
	}
	rig.write(client, ops)
	tree := rig.tree(client)
	rig.dial.admit = func(context.Context, []chaosdial.Op, string, []chaosdial.Expect) (chaosdial.AdmitResult, error) {
		return chaosdial.AdmitResult{}, &chaosdial.Error{Code: chaosdial.CodeConflict, Msg: "expect[10] s=zz"}
	}
	ups := make([]Op, 0, len(tree))
	for _, s := range tree {
		ups = append(ups, update(s.Slot, blobOf(t, s), s.Slot[:4]+"x"))
	}
	_, err := WriteContainer(bg, rig.facet, client, ups, "")
	hasSub(t, err, "slot "+tree[10].Slot+" no longer holds")
}

func TestAnyOtherFailurePassesThroughUntouched(t *testing.T) {
	t.Parallel()
	wire := &chaosdial.Error{Code: chaosdial.CodeWireError, Msg: "boom"}
	_, err := failingWrite(t, wire)
	if !errors.Is(err, error(wire)) {
		t.Fatalf("err = %v, want the wire error itself", err)
	}
	plain := errPlain
	_, err = failingWrite(t, plain)
	if !errors.Is(err, plain) {
		t.Fatalf("err = %v, want the plain error itself", err)
	}
}

func TestAnAddWhoseTokenTheGateDidNotAnswerIsAbsentFromMinted(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	r := newRig(t)
	doc := r.note("doc")
	res := r.write(doc, nil)
	if !res.Noop || len(r.dial.Admits) != 1 {
		t.Fatalf("res = %+v with %d admits", res, len(r.dial.Admits))
	}
}

func TestContainerOpsNarrowsWireOpsAndRefusesAnAddWithBothOrNeither(t *testing.T) {
	t.Parallel()
	text, ref := new("prose"), new(strings.Repeat("c", 64))
	got, detail := ContainerOps([]WireOp{
		{Op: KindAdd, Text: text, Position: "a0", Facts: []SlotFact{lit(authorkind, "ai")}},
		{Op: KindAdd, Ref: ref, Position: "a1"},
		{Op: KindUpdate, Slot: "s", OldBlobID: "7", Text: text},
		{Op: KindReorder, Slot: "s", OldPosition: "a0", Position: "a1"},
		{Op: KindRemove, Slot: "s", Position: "a1", BlobID: "7", Placements: PlacementsOrphan},
	})
	eq(t, detail, "", "detail")
	eq(t, got, []Op{
		{Kind: KindAdd, Text: "prose", Position: "a0", Facts: []SlotFact{lit(authorkind, "ai")}},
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
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{add("referenced prose", "a0")})
	orphan, err := rig.blobs.Mint(bg, "orphaned by a crashed save")
	noErr(t, err)
	gc := newGc(rig.blobs)
	deps := censusDeps(gc, rig.dial)
	round1 := census(t, deps, false)
	eq(t, round1.Marked, []string{orphan}, "marked")
	if !round1.Complete || len(round1.Reaped) != 0 || rig.blobs.Size() != 2 {
		t.Fatalf("round 1 = %+v", round1)
	}
	round2 := census(t, deps, true)
	eq(t, round2.Reaped, []string{orphan}, "reaped")
	if !round2.Executed || rig.blobs.Size() != 1 {
		t.Fatalf("round 2 = %+v", round2)
	}
	if _, ok, _ := rig.blobs.FindByContent(bg, "referenced prose"); !ok {
		t.Fatal("the referenced blob was reaped")
	}
}

func TestAMarkedBlobLaterReferencedIsSpared(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	pending, err := rig.blobs.Mint(bg, "minted for a save in flight")
	noErr(t, err)
	deps := censusDeps(newGc(rig.blobs), rig.dial)
	eq(t, census(t, deps, false).Marked, []string{pending}, "round 1")
	rig.write(doc, []Op{add("minted for a save in flight", "a0")})
	round2 := census(t, deps, true)
	if len(round2.Reaped) != 0 || len(round2.Marked) != 0 {
		t.Fatalf("round 2 = %+v", round2)
	}
}

func TestAnIncompleteCensusMarksAndReapsNothing(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	_, err := rig.blobs.Mint(bg, "orphan under a broken reporter")
	if err != nil {
		t.Fatal(err)
	}
	fixtureGc := newGc(rig.blobs)
	rig.dial.FailHeldBlobs = true
	report := census(t, censusDeps(fixtureGc, rig.dial), true)
	if report.Complete || report.Executed || len(report.Marked) != 0 || len(report.Reaped) != 0 {
		t.Fatalf("report = %+v", report)
	}
	for _, rp := range report.Reporters {
		if rp.OK {
			t.Fatalf("reporter %+v answered", rp)
		}
	}
	marks, _ := fixtureGc.ReadMarks(bg)
	eq(t, len(marks), 0, "marks")
}

func TestTheCensusReportsDanglingReferencesAndNeverFixesThem(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	doc := r.note("doc")
	admit(t, r.dial, BirthOps(doc, "b:a0", "a0", ContentFact("424242")), testNotes)
	report := census(t, censusDeps(newGc(r.blobs), r.dial), false)
	eq(t, report.Dangling, []string{"424242"}, "dangling")
	if !report.Complete {
		t.Fatal("incomplete")
	}
}

var errPlain = errors.New("plain")
