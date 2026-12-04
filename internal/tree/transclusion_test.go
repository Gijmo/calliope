package tree

import (
	"strings"
	"sync"
	"testing"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func TestAPlacementResolvesThroughItsOrigin(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "shared block")
	b := r.note("b")
	p := r.place(b, origin, "b0")
	got, src := r.block(b, p), r.block(a, origin)
	if deref(got.Text) != "shared block" || deref(got.BlobID) != deref(src.BlobID) || got.Dangling {
		t.Fatalf("placement = %+v", got)
	}
	eq(t, got.Ref, &BlockRef{Slot: origin, Container: a}, "ref")
	if src.Ref != nil || src.Placements != nil {
		t.Fatalf("an origin carries ref %v / placements %v", src.Ref, src.Placements)
	}
}

func TestAnAddWithRefMintsNoBlob(t *testing.T) {
	r := newRig(t)
	_, origin := r.withBlock("a", "only once")
	before := r.blobs.Size()
	r.place(r.note("b"), origin, "b0")
	if r.blobs.Size() != before {
		t.Fatalf("a placement minted %d blobs", r.blobs.Size()-before)
	}
}

func TestReadContainersResolvesPlacementsAndTheRevisionMovesOnAnOriginEdit(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "v1")
	b := r.note("b")
	p := r.place(b, origin, "b0")
	one, err := ReadContainers(bg, r.facet, []string{b}, BatchOpts{Texts: true})
	noErr(t, err)
	if deref(one.Containers[0].Blocks[0].Text) != "v1" || one.Containers[0].Blocks[0].Ref.Slot != origin {
		t.Fatalf("batch = %+v", one.Containers[0].Blocks[0])
	}
	src := r.block(a, origin)
	r.write(a, []Op{update(origin, deref(src.BlobID), "v2")})
	two, err := ReadContainers(bg, r.facet, []string{b}, BatchOpts{Texts: true})
	noErr(t, err)
	if deref(two.Containers[0].Blocks[0].Text) != "v2" || two.Containers[0].Revision == one.Containers[0].Revision || two.Containers[0].Blocks[0].Slot != p {
		t.Fatalf("batch after the edit = %+v", two.Containers[0])
	}
}

func TestAnUpdateThroughOnePlacementChangesTheOriginAndEveryPlacement(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "before")
	b, c := r.note("b"), r.note("c")
	pb, pc := r.place(b, origin, "b0"), r.place(c, origin, "b0")
	seen := r.block(b, pb)
	w := r.write(b, []Op{update(pb, deref(seen.BlobID), "after")})
	eq(t, w.Routed, map[int]string{0: origin}, "routed")
	for _, got := range []Block{r.block(a, origin), r.block(b, pb), r.block(c, pc)} {
		if deref(got.Text) != "after" {
			t.Fatalf("%s reads %q", got.Slot, deref(got.Text))
		}
	}
	tree := r.tree(b)
	if tree[0].BlobID != nil || tree[0].Ref != origin {
		t.Fatalf("the placement's own slot = %+v", tree[0])
	}
}

func TestConcurrentEditsThroughTwoPlacementsExactlyOneWins(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "base")
	b, c := r.note("b"), r.note("c")
	pb, pc := r.place(b, origin, "b0"), r.place(c, origin, "b0")
	base := deref(r.block(b, pb).BlobID)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, job := range []struct{ container, slot, text string }{{b, pb, "from b"}, {c, pc, "from c"}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = WriteContainer(bg, r.facet, job.container, []Op{update(job.slot, base, job.text)}, "")
		}()
	}
	wg.Wait()
	won, lost := 0, 0
	for _, err := range errs {
		if err == nil {
			won++
			continue
		}
		lost++
		asCode(t, err, chaosdial.CodeConflict)
	}
	if won != 1 || lost != 1 {
		t.Fatalf("won %d, lost %d", won, lost)
	}
	if text := deref(r.block(a, origin).Text); text != "from b" && text != "from c" {
		t.Fatalf("origin reads %q", text)
	}
}

func TestAStaleOldBlobIDThroughAPlacementIsAConflictAndWritesNothing(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "one")
	b := r.note("b")
	p := r.place(b, origin, "b0")
	stale := deref(r.block(a, origin).BlobID)
	r.write(a, []Op{update(origin, stale, "two")})
	_, err := WriteContainer(bg, r.facet, b, []Op{update(p, stale, "three")}, "")
	asCode(t, err, chaosdial.CodeConflict)
	if deref(r.block(a, origin).Text) != "two" {
		t.Fatal("a conflicting edit wrote")
	}
}

func TestTwoOpsRewritingOneOriginInOneSaveAreRefused(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "x")
	p := r.place(a, origin, "b0")
	blob := deref(r.block(a, origin).BlobID)
	_, err := WriteContainer(bg, r.facet, a, []Op{update(origin, blob, "y"), update(p, blob, "z")}, "")
	pe := placementCode(t, err, CodeBadArgs)
	hasSub(t, pe, "ops 0 and 1 both rewrite slot "+origin)
}

func TestAnEditThroughAPlacementCarriesNoSlotFactsButContentHash(t *testing.T) {
	r := newRig(t)
	_, origin := r.withBlock("a", "x")
	b := r.note("b")
	p := r.place(b, origin, "b0")
	blob := deref(r.block(b, p).BlobID)
	_, err := WriteContainer(bg, r.facet, b, []Op{update(p, blob, "y", lit("links", "https://x"), lit("signedAs", "s"))}, "")
	pe := placementCode(t, err, CodeBadArgs)
	hasSub(t, pe, "may carry only contentHash (the origin's), not links, signedAs")
	if _, err := WriteContainer(bg, r.facet, b, []Op{update(p, blob, "y", chaosdialHash())}, ""); err != nil {
		t.Fatalf("a contentHash through a placement: %v", err)
	}
}

func chaosdialHash() SlotFact { return SlotFact{Predicate: "contentHash"} }

func TestCoincidentalIdenticalBlobsStayIndependent(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "TODO: verify")
	tc, twin := r.withBlock("twin", "TODO: verify")
	if deref(r.block(a, origin).BlobID) != deref(r.block(tc, twin).BlobID) {
		t.Fatal("identical prose did not dedupe to one blob")
	}
	b := r.note("b")
	p := r.place(b, origin, "b0")
	r.write(b, []Op{update(p, deref(r.block(b, p).BlobID), "verified")})
	if deref(r.block(a, origin).Text) != "verified" || deref(r.block(tc, twin).Text) != "TODO: verify" {
		t.Fatal("an edit through a placement leaked to the twin")
	}
	got, err := PlacementsOf(bg, r.dial, twin)
	noErr(t, err)
	eq(t, got, []Placement{}, "the twin's placements")
	got, err = PlacementsOf(bg, r.dial, origin)
	noErr(t, err)
	eq(t, got, []Placement{{Slot: p, Container: b}}, "the origin's placements")
}

func TestAChainIsRefusedOneHopOnly(t *testing.T) {
	r := newRig(t)
	_, origin := r.withBlock("a", "x")
	b := r.note("b")
	p := r.place(b, origin, "b0")
	c := r.note("c")
	_, err := WriteContainer(bg, r.facet, c, []Op{addRef(p, "a0")}, "")
	pe := placementCode(t, err, CodeBadArgs)
	hasSub(t, pe, origin)
	eq(t, r.tree(c), []Slot{}, "the refused container")
}

func TestAPlantedCycleReadsDanglingAndTerminates(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	res := admit(t, r.dial, []chaosdial.Op{
		chaosdial.OpCreate("Block", "x"),
		chaosdial.OpCreate("Block", "y"),
		chaosdial.OpAdd(c, "tree_member", chaosdial.Node("x")),
		chaosdial.OpAdd("x", "tree_position", chaosdial.Literal("a0")),
		chaosdial.OpAdd("x", PredRef, chaosdial.Node("y")),
		chaosdial.OpAdd(c, "tree_member", chaosdial.Node("y")),
		chaosdial.OpAdd("y", "tree_position", chaosdial.Literal("a1")),
		chaosdial.OpAdd("y", PredRef, chaosdial.Node("x")),
	}, "notes")
	x, y := res.Minted[0], res.Minted[1]
	blocks := r.read(c, ReadOpts{}).Blocks
	if len(blocks) != 2 || blocks[0].Slot != x || !blocks[0].Dangling || blocks[0].Ref.Slot != y || blocks[1].Slot != y || !blocks[1].Dangling || blocks[1].Ref.Slot != x {
		t.Fatalf("blocks = %+v", blocks)
	}
	_, err := WriteContainer(bg, r.facet, c, []Op{addRef(x, "a2")}, "")
	placementCode(t, err, CodeBadArgs)
}

func TestAPlantedRefToASlotThatIsItselfAPlacementIsNotFollowed(t *testing.T) {
	r := newRig(t)
	_, origin := r.withBlock("a", "deep")
	c := r.note("c")
	qBlob := mustMintBlob(t, r, "q text")
	res := admit(t, r.dial, []chaosdial.Op{
		chaosdial.OpCreate("Block", "q"),
		chaosdial.OpAdd("q", "tree_content", chaosdial.Blob(qBlob)),
		chaosdial.OpAdd("q", PredRef, chaosdial.Node(origin)),
		chaosdial.OpCreate("Block", "p"),
		chaosdial.OpAdd(c, "tree_member", chaosdial.Node("p")),
		chaosdial.OpAdd("p", "tree_position", chaosdial.Literal("a0")),
		chaosdial.OpAdd("p", PredRef, chaosdial.Node("q")),
	}, "notes")
	blocks := r.read(c, ReadOpts{}).Blocks
	if len(blocks) != 1 || blocks[0].Slot != res.Minted[1] || !blocks[0].Dangling || blocks[0].Text != nil {
		t.Fatalf("blocks = %+v", blocks)
	}
}

func mustMintBlob(t *testing.T, r *rig, text string) string {
	t.Helper()
	id, err := r.blobs.Mint(bg, text)
	noErr(t, err)
	return id
}

func TestARefToNoSlotIsNotFoundAndAMalformedRefIsBadArgs(t *testing.T) {
	r := newRig(t)
	b := r.note("b")
	_, err := WriteContainer(bg, r.facet, b, []Op{addRef(strings.Repeat("ab", 32), "a0")}, "")
	hasSub(t, placementCode(t, err, CodeNotFound), "names no slot holding content")
	_, err = WriteContainer(bg, r.facet, b, []Op{addRef("nope", "a0")}, "")
	hasSub(t, placementCode(t, err, CodeBadArgs), "ref nope is not a 64-hex slot token")
	_, err = WriteContainer(bg, r.facet, b, []Op{{Kind: KindAdd, Ref: Str(strings.Repeat("ab", 32)), Position: "a0", Facts: []SlotFact{}}}, "")
	hasSub(t, placementCode(t, err, CodeBadArgs), "an add with ref carries no facts")
}

func TestRemovingAPlacementLeavesTheOriginAndOtherPlacementsAlone(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "kept")
	b := r.note("b")
	p := r.place(b, origin, "b0")
	got := r.block(b, p)
	r.write(b, []Op{remove(p, got.Position, deref(got.BlobID))})
	eq(t, r.read(b, ReadOpts{}).Blocks, []Block{}, "blocks of the emptied container")
	if deref(r.block(a, origin).Text) != "kept" {
		t.Fatal("the origin was touched")
	}
	pl, err := PlacementsOf(bg, r.dial, origin)
	noErr(t, err)
	eq(t, pl, []Placement{}, "placements")
}

func TestRemovingAnOriginWithLivePlacementsIsRefusedHasPlacements(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "precious")
	p := r.place(r.note("b"), origin, "b0")
	src := r.block(a, origin)
	_, err := WriteContainer(bg, r.facet, a, []Op{remove(origin, src.Position, deref(src.BlobID))}, "")
	pe := placementCode(t, err, CodeHasPlacements)
	hasSub(t, pe, "slot "+origin+" is placed by "+p+`; remove those first, or send placements: "orphan" to leave them dangling`)
	if deref(r.block(a, origin).Text) != "precious" {
		t.Fatal("a refused remove wrote")
	}
}

func TestOrphanRemovesTheOriginAndThePlacementDanglesWithItsRefKept(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "going")
	b := r.note("b")
	p := r.place(b, origin, "b0")
	src := r.block(a, origin)
	w := r.write(a, []Op{{Kind: KindRemove, Slot: origin, Position: src.Position, BlobID: deref(src.BlobID), Placements: PlacementsOrphan}})
	want := []OrphanedPlacement{{Placement: Placement{Slot: p, Container: b}, Origin: origin}}
	eq(t, w.Orphaned, want, "orphaned")
	got := r.block(b, p)
	if !got.Dangling || got.Text != nil || got.BlobID != nil || got.Ref.Slot != origin {
		t.Fatalf("the orphaned placement = %+v", got)
	}
	again, err := OrphanedPlacements(bg, r.dial, []string{origin, origin})
	noErr(t, err)
	eq(t, again, want, "the detector")
	r.write(b, []Op{remove(p, got.Position, "")})
	eq(t, r.read(b, ReadOpts{}).Blocks, []Block{}, "the emptied container")
}

func TestAnOriginRemovedWithItsOnlyPlacementNeedsNoOrphanFlag(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "both")
	r.place(a, origin, "b0")
	ops := []Op{}
	for _, b := range r.read(a, ReadOpts{}).Blocks {
		ops = append(ops, remove(b.Slot, b.Position, deref(b.BlobID)))
	}
	w := r.write(a, ops)
	if w.Orphaned != nil {
		t.Fatalf("orphaned = %v", w.Orphaned)
	}
	eq(t, r.tree(a), []Slot{}, "tree")
}

func TestAsOfTxResolvesAPlacementAsOfThatTransaction(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "old")
	b := r.note("b")
	p := r.place(b, origin, "b0")
	then := r.dial.lastTx()
	r.write(a, []Op{update(origin, deref(r.block(a, origin).BlobID), "new")})
	past := r.read(b, ReadOpts{AsOfTx: &then}).Blocks
	if len(past) != 1 || past[0].Slot != p || deref(past[0].Text) != "old" || past[0].Ref.Slot != origin {
		t.Fatalf("past = %+v", past)
	}
	if deref(r.block(b, p).Text) != "new" {
		t.Fatal("head does not read the edit")
	}
}

func TestContainerHistoryListsEditsMadeAtTheOrigin(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "h1")
	b := r.note("b")
	r.place(b, origin, "b0")
	w := r.write(a, []Op{update(origin, deref(r.block(a, origin).BlobID), "h2")})
	hist, err := ContainerHistory(bg, r.facet, b)
	noErr(t, err)
	txs := []int64{}
	for _, h := range hist {
		txs = append(txs, h.Tx)
	}
	found := false
	for i, tx := range txs {
		found = found || tx == *w.Tx
		if i > 0 && txs[i-1] > tx {
			t.Fatalf("history not ascending: %v", txs)
		}
	}
	if !found {
		t.Fatalf("history %v lacks the origin edit %d", txs, *w.Tx)
	}
}

func TestAPlacementsReadListsEachPlacingSlotAndItsContainer(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "src")
	b, c := r.note("b"), r.note("c")
	pb, pc := r.place(b, origin, "b0"), r.place(c, origin, "b0")
	want := []Placement{{Slot: pb, Container: b}, {Slot: pc, Container: c}}
	if want[0].Slot > want[1].Slot {
		want[0], want[1] = want[1], want[0]
	}
	got := r.read(a, ReadOpts{Placements: true}).Blocks[0].Placements
	eq(t, got, want, "placements")
}

func TestTheDefaultPolicyRefusesACrossTenantPlacement(t *testing.T) {
	r := newRig(t)
	_, origin := r.withBlock("memo", "a notes block")
	law := r.note("law", "governance")
	_, err := WriteContainer(bg, r.facet, law, []Op{addRef(origin, "a0")}, "governance")
	pe := placementCode(t, err, CodeCrossTenantPlacement)
	hasSub(t, pe, "write_container: place from governance into a notes origin ("+origin+") is refused: cross-tenant placements are closed until a permission check exists (placement-policy.ts)")
	eq(t, r.tree(law), []Slot{}, "tree")
}

func TestWithThePolicyOpenAPlacementResolvesAndEditsThroughInTheOriginsTenant(t *testing.T) {
	r := newRig(t)
	r.facet.Policy = AllowAllPlacements
	memo, origin := r.withBlock("memo", "notes prose")
	law := r.note("law", "governance")
	p := r.place(law, origin, "a0", "governance")
	got := r.block(law, p)
	if deref(got.Text) != "notes prose" || got.Ref.Container != memo {
		t.Fatalf("placement = %+v", got)
	}
	r.write(law, []Op{update(p, deref(got.BlobID), "edited")}, "governance")
	if r.dial.lastScope(t) != "notes" || deref(r.block(memo, origin).Text) != "edited" {
		t.Fatal("the edit did not land in the origin's tenant")
	}
	for _, f := range r.dial.FactLog {
		if f.Predicate == PredRef && f.Graph == "" {
			t.Fatal("a ref fact has no graph")
		}
	}
}

func TestASaveSpanningTwoTenantsIsRefusedAndWritesNothing(t *testing.T) {
	r := newRig(t)
	r.facet.Policy = AllowAllPlacements
	_, origin := r.withBlock("memo", "x")
	law := r.note("law", "governance")
	p := r.place(law, origin, "a0", "governance")
	blob := deref(r.block(law, p).BlobID)
	before := len(r.dial.Admits)
	_, err := WriteContainer(bg, r.facet, law, []Op{update(p, blob, "y"), add("a governance line", "b0")}, "governance")
	pe := placementCode(t, err, CodeBadArgs)
	hasSub(t, pe, "this save spans tenants notes, governance")
	if len(r.dial.Admits) != before {
		t.Fatal("a refused save admitted")
	}
}

func TestTenantOfSlotReadsTheScopeChaosPlacedTheFactsIn(t *testing.T) {
	r := newRig(t)
	scope := func(tn string) string {
		return chaosdial.TenantScope(tn, func(string) (string, bool) { return "", false })
	}
	res := admit(t, r.dial, BirthOps(r.note("c"), "b:a0", "a0", ContentFact("5")), "documents")
	got, err := TenantOfSlot(bg, r.dial, res.Minted[0], "notes", scope)
	noErr(t, err)
	eq(t, got, "documents", "a slot placed in documents")
	bare := admit(t, r.dial, []chaosdial.Op{chaosdial.OpCreate("Block", "s")}, "notes").Minted[0]
	got, _ = TenantOfSlot(bg, r.dial, bare, "threads", scope)
	eq(t, got, "threads", "a slot with no tree fact answers the fallback")
	got, _ = TenantOfSlot(bg, plainDial{r.dial}, res.Minted[0], "threads", scope)
	eq(t, got, "threads", "a dial that cannot say answers the fallback")
	elsewhere := admit(t, r.dial, BirthOps(r.note("d"), "b:a0", "a0", ContentFact("6")), "somewhere-else").Minted[0]
	got, _ = TenantOfSlot(bg, r.dial, elsewhere, "comments", scope)
	eq(t, got, "comments", "a slot in no tenant's scope answers the fallback")
}

func TestFanOutContainersNamesEveryOtherContainerReadingAnEditedBlock(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "src")
	b, c := r.note("b"), r.note("c")
	pb := r.place(b, origin, "b0")
	r.place(c, origin, "b0")
	lone, loneSlot := r.withBlock("lone", "nobody places me")

	got, err := FanOutContainers(bg, r.dial, []string{pb}, b)
	noErr(t, err)
	eq(t, got, sorted([]string{a, c}), "an edit through a placement")
	got, err = FanOutContainers(bg, r.dial, []string{origin, origin}, a)
	noErr(t, err)
	eq(t, got, sorted([]string{b, c}), "an edit at the origin")
	got, err = FanOutContainers(bg, r.dial, []string{loneSlot}, lone)
	noErr(t, err)
	eq(t, got, []string{}, "a block nobody places")
	got, err = FanOutContainers(bg, plainDial{r.dial}, []string{pb}, b)
	noErr(t, err)
	eq(t, got, []string{}, "a dial that cannot say")
}

func TestContainersOfAndPlacementsOfAnswerNothingOnADialThatCannotSay(t *testing.T) {
	r := newRig(t)
	_, origin := r.withBlock("a", "x")
	homes, err := ContainersOf(bg, plainDial{r.dial}, []string{origin})
	noErr(t, err)
	eq(t, homes, map[string]string{}, "homes")
	pl, err := PlacementsOf(bg, plainDial{r.dial}, origin)
	noErr(t, err)
	eq(t, pl, []Placement{}, "placements")
}

func TestPolicies(t *testing.T) {
	if err := DefaultPlacementPolicy(PlacementRequest{FromTenant: "notes", ToTenant: "notes"}); err != nil {
		t.Fatal(err)
	}
	if err := AllowAllPlacements(PlacementRequest{FromTenant: "notes", ToTenant: "threads"}); err != nil {
		t.Fatal(err)
	}
}

func TestAWriteThroughRefusalNamesTheAction(t *testing.T) {
	r := newRig(t)
	_, origin := r.withBlock("memo", "x")
	law := r.note("law", "governance")
	r.facet.Policy = AllowAllPlacements
	p := r.place(law, origin, "a0", "governance")
	r.facet.Policy = nil
	blob := deref(r.block(law, p).BlobID)
	_, err := WriteContainer(bg, r.facet, law, []Op{update(p, blob, "y")}, "governance")
	hasSub(t, placementCode(t, err, CodeCrossTenantPlacement), "write_container: write_through from governance into a notes origin ("+origin+")")
}

func TestAContainerPlacingOneOriginTwiceReadsBothThroughOneHomeLookup(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "shared")
	b := r.note("b")
	r.place(b, origin, "b0")
	r.place(b, origin, "b1")
	r.dial.reset()
	blocks := r.read(b, ReadOpts{}).Blocks
	eq(t, len(blocks), 2, "blocks")
	for _, bl := range blocks {
		eq(t, bl.Ref, &BlockRef{Slot: origin, Container: a}, "ref")
	}
	eq(t, len(r.dial.referred), 1, "home lookups of one origin")
}
