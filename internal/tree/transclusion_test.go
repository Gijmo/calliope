package tree

import (
	"strings"
	"sync"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func TestAPlacementResolvesThroughItsOrigin(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	arg, origin := r.withBlock("a", "shared block")
	b := r.note("b")
	p := r.place(b, origin, "b0")
	got, src := r.block(b, p), r.block(arg, origin)
	if deref(got.Text) != "shared block" || deref(got.BlobID) != deref(src.BlobID) || got.Dangling {
		t.Fatalf("placement = %+v", got)
	}
	eq(t, got.Ref, &BlockRef{Slot: origin, Container: arg}, "ref")
	if src.Ref != nil || src.Placements != nil {
		t.Fatalf("an origin carries ref %v / placements %v", src.Ref, src.Placements)
	}
}

func TestAnAddWithRefMintsNoBlob(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	_, origin := r.withBlock("a", "only once")
	before := r.blobs.Size()
	r.place(r.note("b"), origin, "b0")
	if r.blobs.Size() != before {
		t.Fatalf("a placement minted %d blobs", r.blobs.Size()-before)
	}
}

func TestReadContainersResolvesPlacementsAndTheRevisionMovesOnAnOriginEdit(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	arg, origin := rig.withBlock("a", "v1")
	buf := rig.note("b")
	pool := rig.place(buf, origin, "b0")
	one, err := ReadContainers(bg(), rig.facet, []string{buf}, BatchOpts{Texts: true})
	noErr(t, err)
	if deref(one.Containers[0].Blocks[0].Text) != "v1" || one.Containers[0].Blocks[0].Ref.Slot != origin {
		t.Fatalf("batch = %+v", one.Containers[0].Blocks[0])
	}
	src := rig.block(arg, origin)
	rig.write(arg, []Op{update(origin, deref(src.BlobID), "v2")})
	two, err := ReadContainers(bg(), rig.facet, []string{buf}, BatchOpts{Texts: true})
	noErr(t, err)
	if deref(two.Containers[0].Blocks[0].Text) != "v2" || two.Containers[0].Revision == one.Containers[0].Revision ||
		two.Containers[0].Blocks[0].Slot != pool {
		t.Fatalf("batch after the edit = %+v", two.Containers[0])
	}
}

func TestAnUpdateThroughOnePlacementChangesTheOriginAndEveryPlacement(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	arg, origin := rig.withBlock("a", "before")
	buf, c := rig.note("b"), rig.note("c")
	pb, pc := rig.place(buf, origin, "b0"), rig.place(c, origin, "b0")
	seen := rig.block(buf, pb)
	w := rig.write(buf, []Op{update(pb, deref(seen.BlobID), "after")})
	eq(t, w.Routed, map[int]string{0: origin}, "routed")
	for _, got := range []Block{rig.block(arg, origin), rig.block(buf, pb), rig.block(c, pc)} {
		if deref(got.Text) != "after" {
			t.Fatalf("%s reads %q", got.Slot, deref(got.Text))
		}
	}
	tree := rig.tree(buf)
	if tree[0].BlobID != nil || tree[0].Ref != origin {
		t.Fatalf("the placement's own slot = %+v", tree[0])
	}
}

func TestConcurrentEditsThroughTwoPlacementsExactlyOneWins(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	arg, origin := rig.withBlock("a", "base")
	b, c := rig.note("b"), rig.note("c")
	pb, pc := rig.place(b, origin, "b0"), rig.place(c, origin, "b0")
	base := deref(rig.block(b, pb).BlobID)
	var group sync.WaitGroup
	errs := make([]error, 2)
	for i, job := range []struct{ container, slot, text string }{{b, pb, "from b"}, {c, pc, "from c"}} {
		group.Go(func() {
			_, errs[i] = WriteContainer(bg(), rig.facet, job.container, []Op{update(job.slot, base, job.text)}, "")
		})
	}
	group.Wait()
	won, lost := 0, 0
	for _, err := range errs {
		if err == nil {
			won++

			continue
		}
		lost++
		_ = asCode(t, err, chaosdial.CodeConflict)
	}
	if won != 1 || lost != 1 {
		t.Fatalf("won %d, lost %d", won, lost)
	}
	if text := deref(rig.block(arg, origin).Text); text != "from b" && text != "from c" {
		t.Fatalf("origin reads %q", text)
	}
}

func TestAStaleOldBlobIDThroughAPlacementIsAConflictAndWritesNothing(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	arg, origin := rig.withBlock("a", testOne)
	b := rig.note("b")
	p := rig.place(b, origin, "b0")
	stale := deref(rig.block(arg, origin).BlobID)
	rig.write(arg, []Op{update(origin, stale, "two")})
	_, err := WriteContainer(bg(), rig.facet, b, []Op{update(p, stale, "three")}, "")
	_ = asCode(t, err, chaosdial.CodeConflict)
	if deref(rig.block(arg, origin).Text) != "two" {
		t.Fatal("a conflicting edit wrote")
	}
}

func TestTwoOpsRewritingOneOriginInOneSaveAreRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a, origin := r.withBlock("a", "x")
	p := r.place(a, origin, "b0")
	blob := deref(r.block(a, origin).BlobID)
	_, err := WriteContainer(bg(), r.facet, a, []Op{update(origin, blob, "y"), update(p, blob, "z")}, "")
	pe := placementCode(t, err, CodeBadArgs)
	hasSub(t, pe, "ops 0 and 1 both rewrite slot "+origin)
}

func TestAnEditThroughAPlacementCarriesNoSlotFactsButContentHash(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	_, origin := rig.withBlock("a", "x")
	buf := rig.note("b")
	pool := rig.place(buf, origin, "b0")
	blob := deref(rig.block(buf, pool).BlobID)
	_, err := WriteContainer(
		bg(),
		rig.facet,
		buf,
		[]Op{update(pool, blob, "y", lit(links, "https://x"), lit("signedAs", "s"))},
		"",
	)
	pe := placementCode(t, err, CodeBadArgs)
	hasSub(t, pe, "may carry only contentHash (the origin's), not links, signedAs")
	_, err = WriteContainer(bg(), rig.facet, buf, []Op{update(pool, blob, "y", chaosdialHash())}, "")
	if err != nil {
		t.Fatalf("a contentHash through a placement: %v", err)
	}
}

func chaosdialHash() SlotFact { return SlotFact{Predicate: contenthash} }

func TestCoincidentalIdenticalBlobsStayIndependent(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	arg, origin := rig.withBlock("a", "TODO: verify")
	testCase, twin := rig.withBlock("twin", "TODO: verify")
	if deref(rig.block(arg, origin).BlobID) != deref(rig.block(testCase, twin).BlobID) {
		t.Fatal("identical prose did not dedupe to one blob")
	}
	buf := rig.note("b")
	pool := rig.place(buf, origin, "b0")
	rig.write(buf, []Op{update(pool, deref(rig.block(buf, pool).BlobID), "verified")})
	if deref(rig.block(arg, origin).Text) != "verified" || deref(rig.block(testCase, twin).Text) != "TODO: verify" {
		t.Fatal("an edit through a placement leaked to the twin")
	}
	got, err := PlacementsOf(bg(), rig.dial, twin)
	noErr(t, err)
	eq(t, got, []Placement{}, "the twin's placements")
	got, err = PlacementsOf(bg(), rig.dial, origin)
	noErr(t, err)
	eq(t, got, []Placement{{Slot: pool, Container: buf}}, "the origin's placements")
}

func TestAChainIsRefusedOneHopOnly(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	_, origin := rig.withBlock("a", "x")
	b := rig.note("b")
	p := rig.place(b, origin, "b0")
	c := rig.note("c")
	_, err := WriteContainer(bg(), rig.facet, c, []Op{addRef(p, "a0")}, "")
	pe := placementCode(t, err, CodeBadArgs)
	hasSub(t, pe, origin)
	eq(t, rig.tree(c), []Slot{}, "the refused container")
}

func TestAPlantedCycleReadsDanglingAndTerminates(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	client := rig.note("c")
	res := admit(t, rig.dial, []chaosdial.Op{
		chaosdial.OpCreate("Block", "x"),
		chaosdial.OpCreate("Block", "y"),
		chaosdial.OpAdd(client, "tree_member", chaosdial.Node("x")),
		chaosdial.OpAdd("x", "tree_position", chaosdial.Literal("a0")),
		chaosdial.OpAdd("x", PredRef, chaosdial.Node("y")),
		chaosdial.OpAdd(client, "tree_member", chaosdial.Node("y")),
		chaosdial.OpAdd("y", "tree_position", chaosdial.Literal("a1")),
		chaosdial.OpAdd("y", PredRef, chaosdial.Node("x")),
	}, testNotes)
	value, y := res.Minted[0], res.Minted[1]
	blocks := rig.read(client, ReadOpts{}).Blocks
	if len(blocks) != 2 || blocks[0].Slot != value || !blocks[0].Dangling || blocks[0].Ref.Slot != y ||
		blocks[1].Slot != y ||
		!blocks[1].Dangling ||
		blocks[1].Ref.Slot != value {
		t.Fatalf("blocks = %+v", blocks)
	}
	_, err := WriteContainer(bg(), rig.facet, client, []Op{addRef(value, "a2")}, "")
	_ = placementCode(t, err, CodeBadArgs)
}

func TestAPlantedRefToASlotThatIsItselfAPlacementIsNotFollowed(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	_, origin := rig.withBlock("a", "deep")
	client := rig.note("c")
	qBlob := mustMintBlob(t, rig, "q text")
	res := admit(t, rig.dial, []chaosdial.Op{
		chaosdial.OpCreate("Block", "q"),
		chaosdial.OpAdd("q", "tree_content", chaosdial.Blob(qBlob)),
		chaosdial.OpAdd("q", PredRef, chaosdial.Node(origin)),
		chaosdial.OpCreate("Block", "p"),
		chaosdial.OpAdd(client, "tree_member", chaosdial.Node("p")),
		chaosdial.OpAdd("p", "tree_position", chaosdial.Literal("a0")),
		chaosdial.OpAdd("p", PredRef, chaosdial.Node("q")),
	}, testNotes)
	blocks := rig.read(client, ReadOpts{}).Blocks
	if len(blocks) != 1 || blocks[0].Slot != res.Minted[1] || !blocks[0].Dangling || blocks[0].Text != nil {
		t.Fatalf("blocks = %+v", blocks)
	}
}

func mustMintBlob(t *testing.T, r *rig, text string) string {
	t.Helper()
	id, err := r.blobs.Mint(bg(), text)
	noErr(t, err)

	return id
}

func TestARefToNoSlotIsNotFoundAndAMalformedRefIsBadArgs(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	buf := rig.note("b")
	_, err := WriteContainer(bg(), rig.facet, buf, []Op{addRef(strings.Repeat("ab", 32), "a0")}, "")
	hasSub(t, placementCode(t, err, CodeNotFound), "names no slot holding content")
	_, err = WriteContainer(bg(), rig.facet, buf, []Op{addRef("nope", "a0")}, "")
	hasSub(t, placementCode(t, err, CodeBadArgs), "ref nope is not a 64-hex slot token")
	_, err = WriteContainer(
		bg(),
		rig.facet,
		buf,
		[]Op{{Kind: KindAdd, Ref: new(strings.Repeat("ab", 32)), Position: "a0", Facts: []SlotFact{}}},
		"",
	)
	hasSub(t, placementCode(t, err, CodeBadArgs), "an add with ref carries no facts")
}

func TestRemovingAPlacementLeavesTheOriginAndOtherPlacementsAlone(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	arg, origin := rig.withBlock("a", "kept")
	b := rig.note("b")
	p := rig.place(b, origin, "b0")
	got := rig.block(b, p)
	rig.write(b, []Op{remove(p, got.Position, deref(got.BlobID))})
	eq(t, rig.read(b, ReadOpts{}).Blocks, []Block{}, "blocks of the emptied container")
	if deref(rig.block(arg, origin).Text) != "kept" {
		t.Fatal("the origin was touched")
	}
	pl, err := PlacementsOf(bg(), rig.dial, origin)
	noErr(t, err)
	eq(t, pl, []Placement{}, "placements")
}

func TestRemovingAnOriginWithLivePlacementsIsRefusedHasPlacements(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	arg, origin := rig.withBlock("a", "precious")
	pool := rig.place(rig.note("b"), origin, "b0")
	src := rig.block(arg, origin)
	_, err := WriteContainer(bg(), rig.facet, arg, []Op{remove(origin, src.Position, deref(src.BlobID))}, "")
	pe := placementCode(t, err, CodeHasPlacements)
	hasSub(
		t,
		pe,
		"slot "+origin+" is placed by "+pool+`; remove those first, or send placements: "orphan" to leave them dangling`,
	)
	if deref(rig.block(arg, origin).Text) != "precious" {
		t.Fatal("a refused remove wrote")
	}
}

func TestOrphanRemovesTheOriginAndThePlacementDanglesWithItsRefKept(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	a, origin := rig.withBlock("a", "going")
	buf := rig.note("b")
	pool := rig.place(buf, origin, "b0")
	src := rig.block(a, origin)
	writeResult := rig.write(
		a,
		[]Op{
			{Kind: KindRemove, Slot: origin, Position: src.Position, BlobID: deref(src.BlobID), Placements: PlacementsOrphan},
		},
	)
	want := []OrphanedPlacement{{Slot: pool, Container: buf, Origin: origin}}
	eq(t, writeResult.Orphaned, want, "orphaned")
	got := rig.block(buf, pool)
	if !got.Dangling || got.Text != nil || got.BlobID != nil || got.Ref.Slot != origin {
		t.Fatalf("the orphaned placement = %+v", got)
	}
	again, err := OrphanedPlacements(bg(), rig.dial, []string{origin, origin})
	noErr(t, err)
	eq(t, again, want, "the detector")
	rig.write(buf, []Op{remove(pool, got.Position, "")})
	eq(t, rig.read(buf, ReadOpts{}).Blocks, []Block{}, "the emptied container")
}

func TestAnOriginRemovedWithItsOnlyPlacementNeedsNoOrphanFlag(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	arg, origin := rig.withBlock("a", "both")
	rig.place(arg, origin, "b0")
	blocks := rig.read(arg, ReadOpts{}).Blocks
	ops := make([]Op, 0, len(blocks))
	for _, b := range blocks {
		ops = append(ops, remove(b.Slot, b.Position, deref(b.BlobID)))
	}
	w := rig.write(arg, ops)
	if w.Orphaned != nil {
		t.Fatalf("orphaned = %v", w.Orphaned)
	}
	eq(t, rig.tree(arg), []Slot{}, "tree")
}

func TestAsOfTxResolvesAPlacementAsOfThatTransaction(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	a, origin := rig.withBlock("a", "old")
	buf := rig.note("b")
	pool := rig.place(buf, origin, "b0")
	then := rig.dial.lastTx()
	rig.write(a, []Op{update(origin, deref(rig.block(a, origin).BlobID), "new")})
	past := rig.read(buf, ReadOpts{AsOfTx: &then}).Blocks
	if len(past) != 1 || past[0].Slot != pool || deref(past[0].Text) != "old" || past[0].Ref.Slot != origin {
		t.Fatalf("past = %+v", past)
	}
	if deref(rig.block(buf, pool).Text) != "new" {
		t.Fatal("head does not read the edit")
	}
}

func TestContainerHistoryListsEditsMadeAtTheOrigin(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a, origin := r.withBlock("a", "h1")
	b := r.note("b")
	r.place(b, origin, "b0")
	writeResult := r.write(a, []Op{update(origin, deref(r.block(a, origin).BlobID), "h2")})
	hist, err := ContainerHistory(bg(), r.facet, b)
	noErr(t, err)
	txs := make([]int64, 0, len(hist))
	for _, h := range hist {
		txs = append(txs, h.Tx)
	}
	found := false
	for i, tx := range txs {
		found = found || tx == *writeResult.Tx
		if i > 0 && txs[i-1] > tx {
			t.Fatalf("history not ascending: %v", txs)
		}
	}
	if !found {
		t.Fatalf("history %v lacks the origin edit %d", txs, *writeResult.Tx)
	}
}

func TestAPlacementsReadListsEachPlacingSlotAndItsContainer(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	arg, origin := rig.withBlock("a", "src")
	b, c := rig.note("b"), rig.note("c")
	pb, pc := rig.place(b, origin, "b0"), rig.place(c, origin, "b0")
	want := []Placement{{Slot: pb, Container: b}, {Slot: pc, Container: c}}
	if want[0].Slot > want[1].Slot {
		want[0], want[1] = want[1], want[0]
	}
	got := rig.read(arg, ReadOpts{Placements: true}).Blocks[0].Placements
	eq(t, got, want, "placements")
}

func TestTheDefaultPolicyRefusesACrossTenantPlacement(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	_, origin := rig.withBlock("memo", "a notes block")
	law := rig.note("law", "governance")
	_, err := WriteContainer(bg(), rig.facet, law, []Op{addRef(origin, "a0")}, "governance")
	pe := placementCode(t, err, CodeCrossTenantPlacement)
	hasSub(
		t,
		pe,
		"write_container: place from governance into a notes origin "+
			"("+origin+") is refused: cross-tenant placements are closed until a permission check exists (placement-policy.ts)",
	)
	eq(t, rig.tree(law), []Slot{}, "tree")
}

func TestWithThePolicyOpenAPlacementResolvesAndEditsThroughInTheOriginsTenant(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	rig.facet.Policy = AllowAllPlacements
	memo, origin := rig.withBlock("memo", "notes prose")
	law := rig.note("law", "governance")
	p := rig.place(law, origin, "a0", "governance")
	got := rig.block(law, p)
	if deref(got.Text) != "notes prose" || got.Ref.Container != memo {
		t.Fatalf("placement = %+v", got)
	}
	rig.write(law, []Op{update(p, deref(got.BlobID), "edited")}, "governance")
	if rig.dial.lastScope(t) != testNotes || deref(rig.block(memo, origin).Text) != "edited" {
		t.Fatal("the edit did not land in the origin's tenant")
	}
	for _, f := range rig.dial.FactLog {
		if f.Predicate == PredRef && f.Graph == "" {
			t.Fatal("a ref fact has no graph")
		}
	}
}

func TestASaveSpanningTwoTenantsIsRefusedAndWritesNothing(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	rig.facet.Policy = AllowAllPlacements
	_, origin := rig.withBlock("memo", "x")
	law := rig.note("law", "governance")
	p := rig.place(law, origin, "a0", "governance")
	blob := deref(rig.block(law, p).BlobID)
	before := len(rig.dial.Admits)
	ops := []Op{update(p, blob, "y"), add("a governance line", "b0")}
	_, err := WriteContainer(bg(), rig.facet, law, ops, "governance")
	pe := placementCode(t, err, CodeBadArgs)
	hasSub(t, pe, "this save spans tenants notes, governance")
	if len(rig.dial.Admits) != before {
		t.Fatal("a refused save admitted")
	}
}

func TestTenantOfSlotReadsTheScopeChaosPlacedTheFactsIn(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	scope := func(tn string) string {
		return chaosdial.TenantScope(tn, func(string) (string, bool) { return "", false })
	}
	res := admit(t, rig.dial, BirthOps(rig.note("c"), "b:a0", "a0", ContentFact("5")), "documents")
	got, err := TenantOfSlot(bg(), rig.dial, res.Minted[0], testNotes, scope)
	noErr(t, err)
	eq(t, got, "documents", "a slot placed in documents")
	bare := admit(t, rig.dial, []chaosdial.Op{chaosdial.OpCreate("Block", "s")}, testNotes).Minted[0]
	got, _ = TenantOfSlot(bg(), rig.dial, bare, "threads", scope)
	eq(t, got, "threads", "a slot with no tree fact answers the fallback")
	got, _ = TenantOfSlot(bg(), plainDial{rig.dial}, res.Minted[0], "threads", scope)
	eq(t, got, "threads", "a dial that cannot say answers the fallback")
	elsewhere := admit(t, rig.dial, BirthOps(rig.note("d"), "b:a0", "a0", ContentFact("6")), "somewhere-else").Minted[0]
	got, _ = TenantOfSlot(bg(), rig.dial, elsewhere, "comments", scope)
	eq(t, got, "comments", "a slot in no tenant's scope answers the fallback")
}

func TestFanOutContainersNamesEveryOtherContainerReadingAnEditedBlock(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	arg, origin := rig.withBlock("a", "src")
	buf, client := rig.note("b"), rig.note("c")
	placed := rig.place(buf, origin, "b0")
	rig.place(client, origin, "b0")
	lone, loneSlot := rig.withBlock("lone", "nobody places me")

	got, err := FanOutContainers(bg(), rig.dial, []string{placed}, buf)
	noErr(t, err)
	eq(t, got, sorted([]string{arg, client}), "an edit through a placement")
	got, err = FanOutContainers(bg(), rig.dial, []string{origin, origin}, arg)
	noErr(t, err)
	eq(t, got, sorted([]string{buf, client}), "an edit at the origin")
	got, err = FanOutContainers(bg(), rig.dial, []string{loneSlot}, lone)
	noErr(t, err)
	eq(t, got, []string{}, "a block nobody places")
	got, err = FanOutContainers(bg(), plainDial{rig.dial}, []string{placed}, buf)
	noErr(t, err)
	eq(t, got, []string{}, "a dial that cannot say")
}

func TestContainersOfAndPlacementsOfAnswerNothingOnADialThatCannotSay(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	_, origin := r.withBlock("a", "x")
	homes, err := ContainersOf(bg(), plainDial{r.dial}, []string{origin})
	noErr(t, err)
	eq(t, homes, map[string]string{}, "homes")
	pl, err := PlacementsOf(bg(), plainDial{r.dial}, origin)
	noErr(t, err)
	eq(t, pl, []Placement{}, "placements")
}

func TestPolicies(t *testing.T) {
	t.Parallel()
	err := DefaultPlacementPolicy(PlacementRequest{FromTenant: testNotes, ToTenant: testNotes})
	asserts.NoErr(t, err)
	err = AllowAllPlacements(PlacementRequest{FromTenant: testNotes, ToTenant: "threads"})
	asserts.NoErr(t, err)
}

func TestAWriteThroughRefusalNamesTheAction(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	_, origin := rig.withBlock("memo", "x")
	law := rig.note("law", "governance")
	rig.facet.Policy = AllowAllPlacements
	p := rig.place(law, origin, "a0", "governance")
	rig.facet.Policy = nil
	blob := deref(rig.block(law, p).BlobID)
	_, err := WriteContainer(bg(), rig.facet, law, []Op{update(p, blob, "y")}, "governance")
	hasSub(
		t,
		placementCode(t, err, CodeCrossTenantPlacement),
		"write_container: write_through from governance into a notes origin ("+origin+")",
	)
}

func TestAContainerPlacingOneOriginTwiceReadsBothThroughOneHomeLookup(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	arg, origin := rig.withBlock("a", "shared")
	b := rig.note("b")
	rig.place(b, origin, "b0")
	rig.place(b, origin, "b1")
	rig.dial.reset()
	blocks := rig.read(b, ReadOpts{}).Blocks
	eq(t, len(blocks), 2, "blocks")
	for _, bl := range blocks {
		eq(t, bl.Ref, &BlockRef{Slot: origin, Container: arg}, "ref")
	}
	eq(t, len(rig.dial.referred), 1, "home lookups of one origin")
}
