package tree

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func basePredicates() []string {
	return []string{PredPosition, PredContent, PredRef}
}

func sha(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)

	return hex.EncodeToString(sum[:])
}

func predsOf(qs []quadCall) [][]string {
	out := make([][]string, 0, len(qs))
	for _, q := range qs {
		out = append(out, q.preds)
	}

	return out
}

// odd is a slot held by container with whatever facts shape gives it.
func odd(t *testing.T, reader *rig, container, label string, shape ...chaosdial.Op) string {
	t.Helper()
	ops := append(
		[]chaosdial.Op{chaosdial.OpCreate("Block", label), chaosdial.OpAdd(container, PredMember, chaosdial.Node(label))},
		shape...,
	)

	return admit(t, reader.dial, ops, testNotes).Minted[0]
}

func TestReadsOrderedBlocksWithTextAndEmptyIsEmpty(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	doc := r.note("doc")
	eq(t, r.read(doc, ReadOpts{}).Blocks, []Block{}, "empty container")
	r.write(doc, []Op{add("second", "a1"), add("first", "a0")})
	read := r.read(doc, ReadOpts{})
	eq(t, texts(read.Blocks), []string{"first", "second"}, "texts")
	for _, b := range read.Blocks {
		if b.Dangling {
			t.Fatal("a block with prose is dangling")
		}
	}
	if read.AsOfTx != nil {
		t.Fatal("a head read echoes an as-of transaction")
	}
}

func TestSurfacesADanglingBlobReference(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{add("real", "a0")})
	slot := rig.tree(doc)[0]
	rig.write(doc, []Op{remove(slot.Slot, "a0", blobOf(t, slot))})
	admit(t, rig.dial, BirthOps(doc, "b:a0", "a0", ContentFact("999999")), testNotes)
	read := rig.read(doc, ReadOpts{})
	if len(read.Blocks) != 1 || !read.Blocks[0].Dangling || read.Blocks[0].Text != nil ||
		deref(read.Blocks[0].BlobID) != "999999" {
		t.Fatalf("blocks = %+v", read.Blocks)
	}
}

func TestReadsThePastRemovedMembersReappearAsOf(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{add("keeper", "a0"), add("doomed", "a1")})
	before := rig.dial.lastTx()
	doomed := rig.tree(doc)[1]
	rig.write(doc, []Op{remove(doomed.Slot, "a1", blobOf(t, doomed))})
	eq(t, texts(rig.read(doc, ReadOpts{}).Blocks), []string{"keeper"}, "head")
	past := rig.read(doc, ReadOpts{AsOfTx: &before})
	eq(t, *past.AsOfTx, before, "as_of_tx")
	eq(t, texts(past.Blocks), []string{"keeper", "doomed"}, "as-of")
}

func TestReadsAnEditsPastTextByteIdentically(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{add("version one", "a0")})
	v1 := rig.dial.lastTx()
	slot := rig.tree(doc)[0]
	rig.write(doc, []Op{update(slot.Slot, blobOf(t, slot), "version two")})
	eq(t, texts(rig.read(doc, ReadOpts{}).Blocks), []string{"version two"}, "head")
	eq(t, texts(rig.read(doc, ReadOpts{AsOfTx: &v1}).Blocks), []string{"version one"}, "past")
}

func TestListsNTransactionsForNEditsRemovedMembersIncluded(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{add("a", "a0"), add("b", "a1")})
	tree := rig.tree(doc)
	edited := rig.write(doc, []Op{update(tree[1].Slot, blobOf(t, tree[1]), "b2")})
	rig.write(doc, []Op{remove(tree[1].Slot, "a1", edited.BlobIDs[0])})
	rig.write(doc, []Op{update(tree[0].Slot, blobOf(t, tree[0]), "a2")})
	hist, err := ContainerHistory(bg(), rig.facet, doc)
	noErr(t, err)
	if len(hist) != 4 {
		t.Fatalf("history = %+v", hist)
	}
	for i, h := range hist {
		if h.Author != chaosdial.FixtureAuthor || (i > 0 && hist[i-1].Tx > h.Tx) {
			t.Fatalf("history = %+v", hist)
		}
	}
}

func TestAsOfOrdersByThePositionFactsResolvingExactlyThePositionHashes(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	c := rig.note("c")
	rig.write(c, []Op{add("late", "b"), add("early", "a")})
	tx := rig.dial.lastTx()
	rig.dial.reset()
	read := rig.read(c, ReadOpts{AsOfTx: &tx})
	eq(
		t,
		[]string{texts(read.Blocks)[0] + positions(read.Blocks)[0], texts(read.Blocks)[1] + positions(read.Blocks)[1]},
		[]string{"earlya", "lateb"},
		"blocks",
	)
	if read.Blocks[0].Facts != nil {
		t.Fatal("a read without facts carried them")
	}
	eq(t, predsOf(rig.dial.quads), [][]string{{PredMember}, basePredicates()}, "quad predicates")
	eq(t, len(rig.dial.scalars), 1, "scalar resolutions")
	eq(
		t,
		sorted(rig.dial.scalars[0]),
		sorted([]string{chaosdial.ScopeHash("a"), chaosdial.ScopeHash("b")}),
		"scalar hashes",
	)
}

func TestAsOfWithFactsAsksForTheFactPredicatesAndResolvesTheirValuesToo(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	c := rig.note("c")
	rig.write(c, []Op{addFacts("t", "a", lit(authorkind, "ai"))})
	tx := rig.dial.lastTx()
	rig.dial.reset()
	read := rig.read(c, ReadOpts{AsOfTx: &tx, Facts: true})
	eq(t, read.Blocks[0].Facts, []BlockFact{{Predicate: authorkind, Form: literal2, Value: "ai"}}, "facts")
	eq(t, rig.dial.quads[1].preds, append(slices.Clone(basePredicates()), SlotFactPredicates()...), "predicates")
	eq(
		t,
		sorted(rig.dial.scalars[0]),
		sorted([]string{chaosdial.ScopeHash("a"), chaosdial.ScopeHash("ai")}),
		"scalar hashes",
	)
}

func TestAsOfAsksNothingFurtherOfAnEmptyContainer(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	c := rig.note("empty")
	tx := int64(1)
	rig.dial.reset()
	eq(t, rig.read(c, ReadOpts{AsOfTx: &tx}).Blocks, []Block{}, "blocks")
	if len(rig.dial.quads) != 1 || len(rig.dial.scalars) != 0 {
		t.Fatalf("quads %d scalars %d", len(rig.dial.quads), len(rig.dial.scalars))
	}
}

func TestAsOfDoesNotTakeABlobValuedMembershipForASlot(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	client := rig.note("c")
	rig.write(client, []Op{add(testOne, "a")})
	admit(t, rig.dial, []chaosdial.Op{chaosdial.OpAdd(client, PredMember, chaosdial.Blob("777"))}, testNotes)
	slotName := []string{rig.tree(client)[0].Slot}
	tx := rig.dial.lastTx()
	rig.dial.reset()
	read := rig.read(client, ReadOpts{AsOfTx: &tx})
	eq(t, read.Blocks[0].Slot, slotName[0], "slot")
	eq(t, rig.dial.quads[1].subjects, slotName, "subjects asked")
}

func TestAnAsOfSlotWithNoPositionSortsLastUnderTheFallbackKey(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	client := rig.note("c")
	rig.write(client, []Op{add("keeps", "b"), add("loses", "a")})
	var lost Slot
	for _, s := range rig.tree(client) {
		if s.Position == "a" {
			lost = s
		}
	}
	admit(t, rig.dial, []chaosdial.Op{chaosdial.OpRemove(lost.Slot, PredPosition, chaosdial.Literal("a"), "")}, testNotes)
	tx := rig.dial.lastTx()
	read := rig.read(client, ReadOpts{AsOfTx: &tx})
	eq(t, []string{texts(read.Blocks)[0], positions(read.Blocks)[0], texts(read.Blocks)[1], positions(read.Blocks)[1]},
		[]string{"keeps", "b", "loses", fallback + lost.Slot}, "blocks")
}

func TestAPositionTheDialCannotResolveFallsBackToTheSlotToken(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.note("c")
	r.write(c, []Op{add("p", "b"), add("q", "a")})
	tx := r.dial.lastTx()
	r.dial.unresolved = true
	read := r.read(c, ReadOpts{AsOfTx: &tx})
	slots := []string{read.Blocks[0].Slot, read.Blocks[1].Slot}
	eq(t, slots, sorted(slots), "slots")
	eq(t, positions(read.Blocks), []string{fallback + slots[0], fallback + slots[1]}, "positions")
}

func TestAsOfIgnoresPositionContentAndRefFactsOfTheWrongForm(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	client := rig.note("c")
	writer := odd(t, rig, client, "weird",
		chaosdial.OpAdd("weird", PredPosition, chaosdial.Blob("5")),
		chaosdial.OpAdd("weird", PredContent, chaosdial.Literal("zzz")),
		chaosdial.OpAdd("weird", PredRef, chaosdial.Blob("9")))
	tx := rig.dial.lastTx()
	rig.dial.reset()
	read := rig.read(client, ReadOpts{AsOfTx: &tx})
	eq(t, read.Blocks, []Block{{Slot: writer, Position: fallback + writer, Dangling: true}}, "blocks")
	eq(t, rig.dial.scalars[0], []string{}, "scalars")
}

func TestAPlacementNamesItsOriginsContainerAtHeadAndNeverAsOf(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	a, origin := rig.withBlock("a", "shared")
	buf := rig.note("b")
	rig.place(buf, origin, "z")
	rig.dial.reset()
	head := rig.read(buf, ReadOpts{})
	eq(t, head.Blocks[0].Ref, &BlockRef{Slot: origin, Container: a}, "ref")
	eq(t, rig.dial.referred, []string{origin}, "referrers asked")
	tx := rig.dial.lastTx()
	rig.dial.reset()
	past := rig.read(buf, ReadOpts{AsOfTx: &tx})
	eq(t, past.Blocks[0].Ref, &BlockRef{Slot: origin}, "as-of ref")
	eq(t, deref(past.Blocks[0].Text), "shared", "as-of text")
	eq(t, len(rig.dial.referred), 0, "as-of referrers")
}

func TestAContainerThatPlacesNothingAsksNoOriginsHome(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a, origin := r.withBlock("a", "shared")
	r.place(r.note("b"), origin, "z")
	r.dial.reset()
	r.read(a, ReadOpts{})
	eq(t, len(r.dial.referred), 0, "referrers")
}

func TestAPlacementGivesOnlyTheOriginSlotWhenNoContainerHoldsIt(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	a, origin := rig.withBlock("a", "shared")
	b := rig.note("b")
	rig.place(b, origin, "z")
	admit(t, rig.dial, []chaosdial.Op{chaosdial.OpRemove(a, PredMember, chaosdial.Node(origin), "")}, testNotes)
	eq(t, rig.read(b, ReadOpts{}).Blocks[0].Ref, &BlockRef{Slot: origin}, "single read")
	batch, err := ReadContainers(bg(), rig.facet, []string{b}, BatchOpts{Texts: true})
	noErr(t, err)
	eq(t, batch.Containers[0].Blocks[0].Ref, &BlockRef{Slot: origin}, "batch read")
}

func TestAssemblyFetchesOnlyTheBlobIDsThatExistAndNeverInventsAText(t *testing.T) {
	t.Parallel()
	store := &everywhere{FixtureStore: blobs.NewFixtureStore()}
	rig := newRig(t)
	rig.facet.Blobs = store
	client := rig.note("c")
	rig.write(client, []Op{add("real", "a")})
	bare := odd(t, rig, client, "bare", chaosdial.OpAdd("bare", PredPosition, chaosdial.Literal("b")))
	var slot Slot
	for _, s := range rig.tree(client) {
		if s.Slot != bare {
			slot = s
		}
	}
	store.fetched = nil
	read := rig.read(client, ReadOpts{})
	eq(t, store.fetched, [][]string{{blobOf(t, slot)}}, "fetched")
	eq(t, []string{texts(read.Blocks)[0], texts(read.Blocks)[1]}, []string{"x", "<nil>"}, "texts")
	eq(t, []bool{read.Blocks[0].Dangling, read.Blocks[1].Dangling}, []bool{false, true}, "dangling")
}

type batchSetup struct {
	*rig

	store   *counting
	a, b, c string
}

func newBatch(t *testing.T) batchSetup {
	t.Helper()
	rig := newRig(t)
	store := &counting{FixtureStore: blobs.NewFixtureStore()}
	rig.facet.Blobs = store
	s := batchSetup{rig: rig, store: store, a: rig.note("a"), b: rig.note("b"), c: rig.note("c")}
	rig.write(s.a, []Op{add("a-two", "a1"), add("a-one", "a0")})
	rig.write(s.b, []Op{add("b-one", "a0")})
	admit(t, rig.dial, []chaosdial.Op{chaosdial.OpAdd(s.b, "frontmatter", chaosdial.Literal("tags: [x]"))}, testNotes)

	return s
}

func readBatch(t *testing.T, s batchSetup, ids []string, opts BatchOpts) ReadContainersResult {
	t.Helper()
	res, err := ReadContainers(bg(), s.facet, ids, opts)
	noErr(t, err)

	return res
}

func TestTheBatchMatchesNSingleReads(t *testing.T) {
	t.Parallel()
	batchSetup := newBatch(t)
	batch := readBatch(t, batchSetup, []string{batchSetup.b, batchSetup.a}, BatchOpts{Texts: true})
	eq(t, batch.Missing, []string{}, "missing")
	eq(
		t,
		[]string{batch.Containers[0].Container, batch.Containers[1].Container},
		[]string{batchSetup.b, batchSetup.a},
		"order",
	)
	for _, got := range batch.Containers {
		eq(t, got.Blocks, batchSetup.read(got.Container, ReadOpts{}).Blocks, "blocks of "+got.Container)
	}
	eq(t, []string{
		batch.Containers[1].Blocks[0].Position + deref(batch.Containers[1].Blocks[0].Text),
		batch.Containers[1].Blocks[1].Position + deref(batch.Containers[1].Blocks[1].Text),
	},
		[]string{"a0a-one", "a1a-two"}, "container a")
	before, edges := batchSetup.store.fetches, batchSetup.dial.edgeCalls
	readBatch(t, batchSetup, []string{batchSetup.a, batchSetup.b}, BatchOpts{Texts: true})
	if batchSetup.store.fetches-before != 1 || batchSetup.dial.edgeCalls != edges {
		t.Fatalf(
			"a batch took %d fetches and %d edge reads",
			batchSetup.store.fetches-before,
			batchSetup.dial.edgeCalls-edges,
		)
	}
}

func TestTheBatchSurfacesFrontmatterAndDanglingBlocksAsTheSingleReadDoes(t *testing.T) {
	t.Parallel()
	batchSetup := newBatch(t)
	admit(t, batchSetup.dial, BirthOps(batchSetup.a, "b:z", "z0", ContentFact("999999")), testNotes)
	batch := readBatch(t, batchSetup, []string{batchSetup.a, batchSetup.b}, BatchOpts{Texts: true})
	if deref(batch.Containers[1].Frontmatter) != "tags: [x]" || batch.Containers[0].Frontmatter != nil {
		t.Fatalf("frontmatter = %v / %v", batch.Containers[0].Frontmatter, batch.Containers[1].Frontmatter)
	}
	var dangling *Block
	for i, b := range batch.Containers[0].Blocks {
		if deref(b.BlobID) == "999999" {
			dangling = &batch.Containers[0].Blocks[i]
		}
	}
	if dangling == nil || dangling.Text != nil || !dangling.Dangling {
		t.Fatalf("dangling block = %+v", dangling)
	}
	eq(t, batch.Containers[0].Blocks, batchSetup.read(batchSetup.a, ReadOpts{}).Blocks, "blocks")
}

func TestTextsFalseLeavesTextNilAndMakesNoBlobFetch(t *testing.T) {
	t.Parallel()
	batchSetup := newBatch(t)
	before := batchSetup.store.fetches
	batch := readBatch(t, batchSetup, []string{batchSetup.a, batchSetup.b}, BatchOpts{Texts: false})
	if batchSetup.store.fetches != before {
		t.Fatal("a read without texts fetched blobs")
	}
	count := 0
	for _, c := range batch.Containers {
		for _, b := range c.Blocks {
			count++
			if b.Text != nil || b.BlobID == nil || b.Dangling {
				t.Fatalf("block = %+v", b)
			}
		}
	}
	eq(t, count, 3, "blocks")
	full := readBatch(t, batchSetup, []string{batchSetup.a, batchSetup.b}, BatchOpts{Texts: true})
	eq(
		t,
		[]string{batch.Containers[0].Revision, batch.Containers[1].Revision},
		[]string{full.Containers[0].Revision, full.Containers[1].Revision},
		"revisions",
	)
}

func TestUnknownIDsAndMemberlessFrontmatterlessNodesAreMissing(t *testing.T) {
	t.Parallel()
	s := newBatch(t)
	ghost := strings.Repeat("f", 64)
	batch := readBatch(t, s, []string{ghost, s.a, s.c}, BatchOpts{Texts: true})
	eq(t, len(batch.Containers), 1, "containers")
	eq(t, batch.Containers[0].Container, s.a, "container")
	eq(t, batch.Missing, []string{ghost, s.c}, "missing")
}

func TestTheRevisionIsStableAndChangesWhenOneBlockChanges(t *testing.T) {
	t.Parallel()
	batchSetup := newBatch(t)
	rev := func(id string) string {
		return readBatch(t, batchSetup, []string{id}, BatchOpts{Texts: true}).Containers[0].Revision
	}
	first := rev(batchSetup.a)
	if len(first) != 64 || rev(batchSetup.a) != first {
		t.Fatalf("revision %q is not a stable sha256", first)
	}
	other := rev(batchSetup.b)
	if other == first {
		t.Fatal("two containers share a revision")
	}
	slot := batchSetup.tree(batchSetup.a)[0]
	batchSetup.write(batchSetup.a, []Op{update(slot.Slot, blobOf(t, slot), "edited")})
	changed := rev(batchSetup.a)
	if changed == first || rev(batchSetup.b) != other {
		t.Fatal("an edit moved the wrong revisions")
	}
	admit(
		t,
		batchSetup.dial,
		[]chaosdial.Op{chaosdial.OpAdd(batchSetup.a, "frontmatter", chaosdial.Literal("title: t"))},
		testNotes,
	)
	if rev(batchSetup.a) == changed {
		t.Fatal("frontmatter did not move the revision")
	}
}

func TestTheBatchCostsTheSameWhateverN(t *testing.T) {
	t.Parallel()
	counted := func(count int) (int, int) {
		rig := newRig(t)
		store := &counting{FixtureStore: blobs.NewFixtureStore()}
		rig.facet.Blobs = store
		ids := make([]string, 0, count)
		for i := range count {
			c := rig.note("n" + string(rune('a'+i)))
			rig.write(c, []Op{add("one-"+string(rune('a'+i)), "a0"), add("two-"+string(rune('a'+i)), "a1")})
			ids = append(ids, c)
		}
		rig.dial.reset()
		store.fetches = 0
		out, err := ReadContainers(bg(), rig.facet, ids, BatchOpts{Texts: true})
		noErr(t, err)
		eq(t, len(out.Containers), count, "containers")

		return len(rig.dial.quads) + len(rig.dial.scalars), store.fetches
	}
	oneCalls, oneFetches := counted(1)
	manyCalls, manyFetches := counted(25)
	if oneCalls != manyCalls || oneFetches != manyFetches || manyCalls > 4 || manyFetches != 1 {
		t.Fatalf("N=1: %d calls %d fetches; N=25: %d calls %d fetches", oneCalls, oneFetches, manyCalls, manyFetches)
	}
}

func TestTheBatchAnswersAFrontmatterOnlyContainerEmptyAndNotMissing(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	file := rig.note("f")
	admit(t, rig.dial, []chaosdial.Op{chaosdial.OpAdd(file, "frontmatter", chaosdial.Literal("title: t"))}, testNotes)
	for _, facts := range []bool{false, true} {
		rig.dial.reset()
		out, err := ReadContainers(bg(), rig.facet, []string{file}, BatchOpts{Texts: true, Facts: facts})
		noErr(t, err)
		eq(t, out.Missing, []string{}, "missing")
		eq(
			t,
			out.Containers,
			[]BatchContainer{
				{Container: file, Revision: sha([]any{[]string{}, "title: t"}), Frontmatter: new("title: t"), Blocks: []Block{}},
			},
			"containers",
		)
		eq(t, len(rig.dial.quads), 1, "quad reads")
	}
}

func TestTheBatchAsksForExactlyTheTreePredicatesTheFactsOnlyOnRequest(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	client := rig.note("c")
	rig.write(client, []Op{addFacts("t", "a", lit(authorkind, "ai"))})
	rig.dial.reset()
	plain, err := ReadContainers(bg(), rig.facet, []string{client}, BatchOpts{Texts: true})
	noErr(t, err)
	eq(t, predsOf(rig.dial.quads), [][]string{{PredMember, PredFrontmatter}, basePredicates()}, "predicates")
	eq(t, rig.dial.scalars, [][]string{{chaosdial.ScopeHash("a")}}, "scalars")
	if plain.Containers[0].Blocks[0].Facts != nil {
		t.Fatal("a plain batch carried facts")
	}
	rig.dial.reset()
	withFacts, err := ReadContainers(bg(), rig.facet, []string{client}, BatchOpts{Texts: true, Facts: true})
	noErr(t, err)
	eq(t, rig.dial.quads[1].preds, append(slices.Clone(basePredicates()), SlotFactPredicates()...), "fact predicates")
	eq(t, sorted(rig.dial.scalars[0]), sorted([]string{chaosdial.ScopeHash("a"), chaosdial.ScopeHash("ai")}), "scalars")
	eq(
		t,
		withFacts.Containers[0].Blocks[0].Facts,
		[]BlockFact{{Predicate: authorkind, Form: literal2, Value: "ai"}},
		"facts",
	)
}

func TestTheBatchDoesNotTakeABlobValuedMembershipForASlot(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	c := rig.note("c")
	rig.write(c, []Op{add(testOne, "a")})
	admit(t, rig.dial, []chaosdial.Op{chaosdial.OpAdd(c, PredMember, chaosdial.Blob("777"))}, testNotes)
	slot := rig.tree(c)[0].Slot
	rig.dial.reset()
	out, err := ReadContainers(bg(), rig.facet, []string{c}, BatchOpts{Texts: true})
	noErr(t, err)
	eq(t, out.Containers[0].Blocks[0].Slot, slot, "slot")
	eq(t, rig.dial.quads[1].subjects, []string{slot}, "subjects")
}

func TestTheBatchShapesASlotWithoutContentPositionOrWellFormedFacts(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	client := rig.note("c")
	bare := odd(t, rig, client, "bare")
	weird := odd(t, rig, client, "weird",
		chaosdial.OpAdd("weird", PredPosition, chaosdial.Blob("5")),
		chaosdial.OpAdd("weird", PredContent, chaosdial.Literal("zzz")),
		chaosdial.OpAdd("weird", PredRef, chaosdial.Blob("9")))
	rig.dial.reset()
	out, err := ReadContainers(bg(), rig.facet, []string{client}, BatchOpts{Texts: true})
	noErr(t, err)
	slots := sorted([]string{bare, weird})
	want := make([]Block, 0, len(slots))
	pairs := make([]string, 0, len(slots))
	for _, slot := range slots {
		want = append(want, Block{Slot: slot, Position: fallback + slot, Dangling: true})
		pairs = append(pairs, slot+":")
	}
	eq(t, out.Containers[0].Blocks, want, "blocks")
	eq(t, rig.dial.scalars[0], []string{}, "scalars")
	eq(t, out.Containers[0].Revision, sha([]any{pairs, nil}), "revision")
}

func TestTheBatchFallsBackToTheSlotTokenWhenPositionsCannotBeResolved(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	c := r.note("c")
	r.write(c, []Op{add("p", "b"), add("q", "a")})
	r.dial.unresolved = true
	out, err := ReadContainers(bg(), r.facet, []string{c}, BatchOpts{Texts: true})
	noErr(t, err)
	blocks := out.Containers[0].Blocks
	slots := []string{blocks[0].Slot, blocks[1].Slot}
	eq(t, slots, sorted(slots), "slots")
	eq(t, positions(blocks), []string{fallback + slots[0], fallback + slots[1]}, "positions")
}

func TestTheBatchPinsTheRevisionToItsDigestAndCountsOnlyWhatHasContent(t *testing.T) {
	t.Parallel()
	store := &everywhere{FixtureStore: blobs.NewFixtureStore()}
	rig := newRig(t)
	rig.facet.Blobs = store
	client := rig.note("c")
	rig.write(client, []Op{add("real", "a")})
	bare := odd(t, rig, client, "bare", chaosdial.OpAdd("bare", PredPosition, chaosdial.Literal("b")))
	var slot Slot
	for _, s := range rig.tree(client) {
		if s.Slot != bare {
			slot = s
		}
	}
	store.fetched = nil
	with, err := ReadContainers(bg(), rig.facet, []string{client}, BatchOpts{Texts: true})
	noErr(t, err)
	eq(t, store.fetched, [][]string{{blobOf(t, slot)}}, "fetched")
	eq(
		t,
		with.Containers[0].Revision,
		sha([]any{[]string{slot.Slot + ":" + blobOf(t, slot), bare + ":"}, nil}),
		"revision",
	)
	eq(
		t,
		[]bool{with.Containers[0].Blocks[0].Dangling, with.Containers[0].Blocks[1].Dangling},
		[]bool{false, true},
		"dangling",
	)
	store.fetched = nil
	without, err := ReadContainers(bg(), rig.facet, []string{client}, BatchOpts{Texts: false})
	noErr(t, err)
	eq(t, len(store.fetched), 0, "fetches")
	eq(
		t,
		[]bool{without.Containers[0].Blocks[0].Dangling, without.Containers[0].Blocks[1].Dangling},
		[]bool{false, true},
		"dangling without texts",
	)
	eq(t, without.Containers[0].Blocks[0].Text, (*string)(nil), "text")
}

func TestABlockWithABlobTheStoreLacksIsDanglingOnlyWhenTextsWereAsked(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	client := rig.note("c")
	admit(t, rig.dial, []chaosdial.Op{
		chaosdial.OpCreate("Block", "g"),
		chaosdial.OpAdd(client, PredMember, chaosdial.Node("g")),
		chaosdial.OpAdd("g", PredPosition, chaosdial.Literal("a")),
		chaosdial.OpAdd("g", PredContent, chaosdial.Blob("999999")),
	}, testNotes)
	asked, err := ReadContainers(bg(), rig.facet, []string{client}, BatchOpts{Texts: true})
	noErr(t, err)
	skipped, err := ReadContainers(bg(), rig.facet, []string{client}, BatchOpts{Texts: false})
	noErr(t, err)
	if asked.Containers[0].Blocks[0].Text != nil || !asked.Containers[0].Blocks[0].Dangling ||
		skipped.Containers[0].Blocks[0].Text != nil || skipped.Containers[0].Blocks[0].Dangling {
		t.Fatalf("asked %+v skipped %+v", asked.Containers[0].Blocks[0], skipped.Containers[0].Blocks[0])
	}
}

type placedHistory struct {
	*rig

	a, b, origin, p, weird string
}

func newPlacedHistory(t *testing.T) placedHistory {
	t.Helper()
	rig := newRig(t)
	a, origin := rig.withBlock("a", "v1")
	b := rig.note("b")
	p := rig.place(b, origin, "z")
	weird := odd(t, rig, b, "weird", chaosdial.OpAdd("weird", PredRef, chaosdial.Blob("9")))

	return placedHistory{rig: rig, a: a, b: b, origin: origin, p: p, weird: weird}
}

func TestHistoryAsksNothingMoreOfAContainerThatHoldsNothing(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	c := rig.note("c")
	rig.dial.reset()
	_, err := ContainerHistory(bg(), rig.facet, c)
	noErr(t, err)
	if len(rig.dial.quads) != 1 || len(rig.dial.histories) != 1 {
		t.Fatalf("quads %d histories %d", len(rig.dial.quads), len(rig.dial.histories))
	}
}

func TestHistoryHoldsABlobValuedMembershipToBeNoMember(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	c := rig.note("c")
	admit(t, rig.dial, []chaosdial.Op{chaosdial.OpAdd(c, PredMember, chaosdial.Blob("777"))}, testNotes)
	rig.dial.reset()
	_, err := ContainerHistory(bg(), rig.facet, c)
	noErr(t, err)
	eq(t, len(rig.dial.quads), 1, "quad reads")
}

func TestHistoryStopsAfterItsOwnLogWhenNoMemberIsAPlacement(t *testing.T) {
	t.Parallel()
	h := newPlacedHistory(t)
	h.dial.reset()
	_, err := ContainerHistory(bg(), h.facet, h.a)
	noErr(t, err)
	eq(t, len(h.dial.histories), 1, "history reads")
}

func TestHistoryAddsTheOriginsTransactionsAskingForExactlyTheWellFormedOrigins(t *testing.T) {
	t.Parallel()
	placedHistory := newPlacedHistory(t)
	slot := placedHistory.tree(placedHistory.a)[0]
	placedHistory.write(placedHistory.a, []Op{update(placedHistory.origin, blobOf(t, slot), "v2")})
	editTx := placedHistory.dial.lastTx()
	placedHistory.dial.reset()
	hist, err := ContainerHistory(bg(), placedHistory.facet, placedHistory.b)
	noErr(t, err)
	txs := make([]int64, 0, len(hist))
	for _, e := range hist {
		txs = append(txs, e.Tx)
	}
	if !slices.Contains(txs, editTx) || !slices.IsSorted(txs) {
		t.Fatalf("txs = %v, want ascending and holding %d", txs, editTx)
	}
	eq(
		t,
		placedHistory.dial.histories,
		[][2][]string{{{placedHistory.b}, {PredMember}}, {{placedHistory.origin}, {}}},
		"history reads",
	)
	eq(t, placedHistory.dial.quads[1].preds, []string{PredRef}, "ref predicates")
	if placedHistory.dial.quads[1].asOf != nil {
		t.Fatal("the ref read was as-of")
	}
	eq(
		t,
		sorted(placedHistory.dial.quads[1].subjects),
		sorted([]string{placedHistory.p, placedHistory.weird}),
		"ref subjects",
	)
}

func TestHistoryKeepsItsOwnEntryForATransactionBothLogsShare(t *testing.T) {
	t.Parallel()
	placedHistory := newPlacedHistory(t)
	entry := func(tx int64, author string) chaosdial.HistoryEntry {
		return chaosdial.HistoryEntry{Tx: tx, Author: author}
	}
	placedHistory.dial.historyStub = func(subjects []string) []chaosdial.HistoryEntry {
		if subjects[0] == placedHistory.b {
			return []chaosdial.HistoryEntry{entry(1, "own")}
		}

		return []chaosdial.HistoryEntry{entry(1, "origin"), entry(2, "origin")}
	}
	hist, err := ContainerHistory(bg(), placedHistory.facet, placedHistory.b)
	noErr(t, err)
	eq(t, hist, []chaosdial.HistoryEntry{entry(1, "own"), entry(2, "origin")}, "history")
}

func TestABlockMarshalsToTheWireShape(t *testing.T) {
	t.Parallel()
	text := "hi"
	cases := []struct {
		block Block
		want  string
	}{
		{
			Block{Slot: "s", Position: "p", BlobID: new("7"), Text: &text},
			`{"slot":"s","position":"p","blob_id":"7","text":"hi","dangling":false}`,
		},
		{
			Block{Slot: "s", Position: "p", Dangling: true},
			`{"slot":"s","position":"p","blob_id":null,"text":null,"dangling":true}`,
		},
		{
			Block{Slot: "s", Position: "p", Facts: []BlockFact{}},
			`{"slot":"s","position":"p","blob_id":null,"text":null,"dangling":false,"facts":[]}`,
		},
		{Block{Slot: "s", Position: "p", Placements: []Placement{}, Ref: &BlockRef{Slot: "o", Container: "c"}},
			`{"slot":"s","position":"p","blob_id":null,"text":null,"dangling":false,` +
				`"ref":{"slot":"o","container":"c"},"placements":[]}`},
		{Block{
			Slot:       "s",
			Position:   "p",
			Facts:      []BlockFact{{Predicate: links, Form: literal2, Value: "x"}},
			Placements: []Placement{{Slot: "q"}},
		},
			`{"slot":"s","position":"p","blob_id":null,"text":null,"dangling":false,` +
				`"facts":[{"predicate":"links","form":"literal","value":"x"}],"placements":[{"slot":"q"}]}`},
	}
	for _, c := range cases {
		raw, err := json.Marshal(c.block)
		noErr(t, err)
		eq(t, string(raw), c.want, "wire form")
	}
}

func TestContainerRevisionEscapesLikeJSONStringify(t *testing.T) {
	t.Parallel()
	got := ContainerRevision(nil, new("<a> &     \"q\""))
	sum := sha256.Sum256([]byte("[[],\"<a> &     \\\"q\\\"\"]"))
	eq(t, got, hex.EncodeToString(sum[:]), "revision")
}

func TestMarshalWireNamesTheShapeItCouldNotEncode(t *testing.T) {
	t.Parallel()
	_, err := marshalWire(make(chan int))
	if err == nil || !strings.Contains(err.Error(), "marshal chan int") {
		t.Fatalf("err = %v", err)
	}
	out, err := marshalWire(map[string]int{"a": 1})
	if err != nil || string(out) != `{"a":1}` {
		t.Fatalf("out = %s, err = %v", out, err)
	}
}
