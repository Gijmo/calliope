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

var basePredicates = []string{PredPosition, PredContent, PredRef}

func sha(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func predsOf(qs []quadCall) [][]string {
	out := [][]string{}
	for _, q := range qs {
		out = append(out, q.preds)
	}
	return out
}

// odd is a slot held by container with whatever facts shape gives it.
func odd(t *testing.T, r *rig, container, label string, shape ...chaosdial.Op) string {
	t.Helper()
	ops := append([]chaosdial.Op{chaosdial.OpCreate("Block", label), chaosdial.OpAdd(container, PredMember, chaosdial.Node(label))}, shape...)
	return admit(t, r.dial, ops, "notes").Minted[0]
}

func TestReadsOrderedBlocksWithTextAndEmptyIsEmpty(t *testing.T) {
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
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("real", "a0")})
	slot := r.tree(doc)[0]
	r.write(doc, []Op{remove(slot.Slot, "a0", blobOf(t, slot))})
	admit(t, r.dial, BirthOps(doc, "b:a0", "a0", ContentFact("999999")), "notes")
	read := r.read(doc, ReadOpts{})
	if len(read.Blocks) != 1 || !read.Blocks[0].Dangling || read.Blocks[0].Text != nil || deref(read.Blocks[0].BlobID) != "999999" {
		t.Fatalf("blocks = %+v", read.Blocks)
	}
}

func TestReadsThePastRemovedMembersReappearAsOf(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("keeper", "a0"), add("doomed", "a1")})
	before := r.dial.lastTx()
	doomed := r.tree(doc)[1]
	r.write(doc, []Op{remove(doomed.Slot, "a1", blobOf(t, doomed))})
	eq(t, texts(r.read(doc, ReadOpts{}).Blocks), []string{"keeper"}, "head")
	past := r.read(doc, ReadOpts{AsOfTx: &before})
	eq(t, *past.AsOfTx, before, "asOfTx")
	eq(t, texts(past.Blocks), []string{"keeper", "doomed"}, "as-of")
}

func TestReadsAnEditsPastTextByteIdentically(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("version one", "a0")})
	v1 := r.dial.lastTx()
	slot := r.tree(doc)[0]
	r.write(doc, []Op{update(slot.Slot, blobOf(t, slot), "version two")})
	eq(t, texts(r.read(doc, ReadOpts{}).Blocks), []string{"version two"}, "head")
	eq(t, texts(r.read(doc, ReadOpts{AsOfTx: &v1}).Blocks), []string{"version one"}, "past")
}

func TestListsNTransactionsForNEditsRemovedMembersIncluded(t *testing.T) {
	r := newRig(t)
	doc := r.note("doc")
	r.write(doc, []Op{add("a", "a0"), add("b", "a1")})
	tree := r.tree(doc)
	edited := r.write(doc, []Op{update(tree[1].Slot, blobOf(t, tree[1]), "b2")})
	r.write(doc, []Op{remove(tree[1].Slot, "a1", edited.BlobIDs[0])})
	r.write(doc, []Op{update(tree[0].Slot, blobOf(t, tree[0]), "a2")})
	hist, err := ContainerHistory(bg, r.facet, doc)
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
	r := newRig(t)
	c := r.note("c")
	r.write(c, []Op{add("late", "b"), add("early", "a")})
	tx := r.dial.lastTx()
	r.dial.reset()
	read := r.read(c, ReadOpts{AsOfTx: &tx})
	eq(t, []string{texts(read.Blocks)[0] + positions(read.Blocks)[0], texts(read.Blocks)[1] + positions(read.Blocks)[1]}, []string{"earlya", "lateb"}, "blocks")
	if read.Blocks[0].Facts != nil {
		t.Fatal("a read without facts carried them")
	}
	eq(t, predsOf(r.dial.quads), [][]string{{PredMember}, basePredicates}, "quad predicates")
	eq(t, len(r.dial.scalars), 1, "scalar resolutions")
	eq(t, sorted(r.dial.scalars[0]), sorted([]string{chaosdial.ScopeHash("a"), chaosdial.ScopeHash("b")}), "scalar hashes")
}

func TestAsOfWithFactsAsksForTheFactPredicatesAndResolvesTheirValuesToo(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	r.write(c, []Op{addFacts("t", "a", lit("authorKind", "ai"))})
	tx := r.dial.lastTx()
	r.dial.reset()
	read := r.read(c, ReadOpts{AsOfTx: &tx, Facts: true})
	eq(t, read.Blocks[0].Facts, []BlockFact{{Predicate: "authorKind", Form: "literal", Value: "ai"}}, "facts")
	eq(t, r.dial.quads[1].preds, append(slices.Clone(basePredicates), SlotFactPredicates...), "predicates")
	eq(t, sorted(r.dial.scalars[0]), sorted([]string{chaosdial.ScopeHash("a"), chaosdial.ScopeHash("ai")}), "scalar hashes")
}

func TestAsOfAsksNothingFurtherOfAnEmptyContainer(t *testing.T) {
	r := newRig(t)
	c := r.note("empty")
	tx := r.dial.lastTx()
	r.dial.reset()
	eq(t, r.read(c, ReadOpts{AsOfTx: &tx}).Blocks, []Block{}, "blocks")
	if len(r.dial.quads) != 1 || len(r.dial.scalars) != 0 {
		t.Fatalf("quads %d scalars %d", len(r.dial.quads), len(r.dial.scalars))
	}
}

func TestAsOfDoesNotTakeABlobValuedMembershipForASlot(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	r.write(c, []Op{add("one", "a")})
	admit(t, r.dial, []chaosdial.Op{chaosdial.OpAdd(c, PredMember, chaosdial.Blob("777"))}, "notes")
	real := []string{r.tree(c)[0].Slot}
	tx := r.dial.lastTx()
	r.dial.reset()
	read := r.read(c, ReadOpts{AsOfTx: &tx})
	eq(t, read.Blocks[0].Slot, real[0], "slot")
	eq(t, r.dial.quads[1].subjects, real, "subjects asked")
}

func TestAnAsOfSlotWithNoPositionSortsLastUnderTheFallbackKey(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	r.write(c, []Op{add("keeps", "b"), add("loses", "a")})
	var lost Slot
	for _, s := range r.tree(c) {
		if s.Position == "a" {
			lost = s
		}
	}
	admit(t, r.dial, []chaosdial.Op{chaosdial.OpRemove(lost.Slot, PredPosition, chaosdial.Literal("a"), "")}, "notes")
	tx := r.dial.lastTx()
	read := r.read(c, ReadOpts{AsOfTx: &tx})
	eq(t, []string{texts(read.Blocks)[0], positions(read.Blocks)[0], texts(read.Blocks)[1], positions(read.Blocks)[1]},
		[]string{"keeps", "b", "loses", fallback + lost.Slot}, "blocks")
}

func TestAPositionTheDialCannotResolveFallsBackToTheSlotToken(t *testing.T) {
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
	r := newRig(t)
	c := r.note("c")
	w := odd(t, r, c, "weird",
		chaosdial.OpAdd("weird", PredPosition, chaosdial.Blob("5")),
		chaosdial.OpAdd("weird", PredContent, chaosdial.Literal("zzz")),
		chaosdial.OpAdd("weird", PredRef, chaosdial.Blob("9")))
	tx := r.dial.lastTx()
	r.dial.reset()
	read := r.read(c, ReadOpts{AsOfTx: &tx})
	eq(t, read.Blocks, []Block{{Slot: w, Position: fallback + w, Dangling: true}}, "blocks")
	eq(t, r.dial.scalars[0], []string{}, "scalars")
}

func TestAPlacementNamesItsOriginsContainerAtHeadAndNeverAsOf(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "shared")
	b := r.note("b")
	r.place(b, origin, "z")
	r.dial.reset()
	head := r.read(b, ReadOpts{})
	eq(t, head.Blocks[0].Ref, &BlockRef{Slot: origin, Container: a}, "ref")
	eq(t, r.dial.referred, []string{origin}, "referrers asked")
	tx := r.dial.lastTx()
	r.dial.reset()
	past := r.read(b, ReadOpts{AsOfTx: &tx})
	eq(t, past.Blocks[0].Ref, &BlockRef{Slot: origin}, "as-of ref")
	eq(t, deref(past.Blocks[0].Text), "shared", "as-of text")
	eq(t, len(r.dial.referred), 0, "as-of referrers")
}

func TestAContainerThatPlacesNothingAsksNoOriginsHome(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "shared")
	r.place(r.note("b"), origin, "z")
	r.dial.reset()
	r.read(a, ReadOpts{})
	eq(t, len(r.dial.referred), 0, "referrers")
}

func TestAPlacementGivesOnlyTheOriginSlotWhenNoContainerHoldsIt(t *testing.T) {
	r := newRig(t)
	a, origin := r.withBlock("a", "shared")
	b := r.note("b")
	r.place(b, origin, "z")
	admit(t, r.dial, []chaosdial.Op{chaosdial.OpRemove(a, PredMember, chaosdial.Node(origin), "")}, "notes")
	eq(t, r.read(b, ReadOpts{}).Blocks[0].Ref, &BlockRef{Slot: origin}, "single read")
	batch, err := ReadContainers(bg, r.facet, []string{b}, BatchOpts{Texts: true})
	noErr(t, err)
	eq(t, batch.Containers[0].Blocks[0].Ref, &BlockRef{Slot: origin}, "batch read")
}

func TestAssemblyFetchesOnlyTheBlobIDsThatExistAndNeverInventsAText(t *testing.T) {
	store := &everywhere{FixtureStore: blobs.NewFixtureStore()}
	r := newRig(t)
	r.facet.Blobs = store
	c := r.note("c")
	r.write(c, []Op{add("real", "a")})
	bare := odd(t, r, c, "bare", chaosdial.OpAdd("bare", PredPosition, chaosdial.Literal("b")))
	var real Slot
	for _, s := range r.tree(c) {
		if s.Slot != bare {
			real = s
		}
	}
	store.fetched = nil
	read := r.read(c, ReadOpts{})
	eq(t, store.fetched, [][]string{{blobOf(t, real)}}, "fetched")
	eq(t, []string{texts(read.Blocks)[0], texts(read.Blocks)[1]}, []string{"x", "<nil>"}, "texts")
	eq(t, []bool{read.Blocks[0].Dangling, read.Blocks[1].Dangling}, []bool{false, true}, "dangling")
}

type batchSetup struct {
	*rig
	store   *counting
	a, b, c string
}

func newBatch(t *testing.T) batchSetup {
	r := newRig(t)
	store := &counting{FixtureStore: blobs.NewFixtureStore()}
	r.facet.Blobs = store
	s := batchSetup{rig: r, store: store, a: r.note("a"), b: r.note("b"), c: r.note("c")}
	r.write(s.a, []Op{add("a-two", "a1"), add("a-one", "a0")})
	r.write(s.b, []Op{add("b-one", "a0")})
	admit(t, r.dial, []chaosdial.Op{chaosdial.OpAdd(s.b, "frontmatter", chaosdial.Literal("tags: [x]"))}, "notes")
	return s
}

func readBatch(t *testing.T, s batchSetup, ids []string, opts BatchOpts) ReadContainersResult {
	t.Helper()
	res, err := ReadContainers(bg, s.facet, ids, opts)
	noErr(t, err)
	return res
}

func TestTheBatchMatchesNSingleReads(t *testing.T) {
	s := newBatch(t)
	batch := readBatch(t, s, []string{s.b, s.a}, BatchOpts{Texts: true})
	eq(t, batch.Missing, []string{}, "missing")
	eq(t, []string{batch.Containers[0].Container, batch.Containers[1].Container}, []string{s.b, s.a}, "order")
	for _, got := range batch.Containers {
		eq(t, got.Blocks, s.read(got.Container, ReadOpts{}).Blocks, "blocks of "+got.Container)
	}
	eq(t, []string{batch.Containers[1].Blocks[0].Position + deref(batch.Containers[1].Blocks[0].Text), batch.Containers[1].Blocks[1].Position + deref(batch.Containers[1].Blocks[1].Text)},
		[]string{"a0a-one", "a1a-two"}, "container a")
	before, edges := s.store.fetches, s.dial.edgeCalls
	readBatch(t, s, []string{s.a, s.b}, BatchOpts{Texts: true})
	if s.store.fetches-before != 1 || s.dial.edgeCalls != edges {
		t.Fatalf("a batch took %d fetches and %d edge reads", s.store.fetches-before, s.dial.edgeCalls-edges)
	}
}

func TestTheBatchSurfacesFrontmatterAndDanglingBlocksAsTheSingleReadDoes(t *testing.T) {
	s := newBatch(t)
	admit(t, s.dial, BirthOps(s.a, "b:z", "z0", ContentFact("999999")), "notes")
	batch := readBatch(t, s, []string{s.a, s.b}, BatchOpts{Texts: true})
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
	eq(t, batch.Containers[0].Blocks, s.read(s.a, ReadOpts{}).Blocks, "blocks")
}

func TestTextsFalseLeavesTextNilAndMakesNoBlobFetch(t *testing.T) {
	s := newBatch(t)
	before := s.store.fetches
	batch := readBatch(t, s, []string{s.a, s.b}, BatchOpts{Texts: false})
	if s.store.fetches != before {
		t.Fatal("a read without texts fetched blobs")
	}
	n := 0
	for _, c := range batch.Containers {
		for _, b := range c.Blocks {
			n++
			if b.Text != nil || b.BlobID == nil || b.Dangling {
				t.Fatalf("block = %+v", b)
			}
		}
	}
	eq(t, n, 3, "blocks")
	full := readBatch(t, s, []string{s.a, s.b}, BatchOpts{Texts: true})
	eq(t, []string{batch.Containers[0].Revision, batch.Containers[1].Revision}, []string{full.Containers[0].Revision, full.Containers[1].Revision}, "revisions")
}

func TestUnknownIDsAndMemberlessFrontmatterlessNodesAreMissing(t *testing.T) {
	s := newBatch(t)
	ghost := strings.Repeat("f", 64)
	batch := readBatch(t, s, []string{ghost, s.a, s.c}, BatchOpts{Texts: true})
	eq(t, len(batch.Containers), 1, "containers")
	eq(t, batch.Containers[0].Container, s.a, "container")
	eq(t, batch.Missing, []string{ghost, s.c}, "missing")
}

func TestTheRevisionIsStableAndChangesWhenOneBlockChanges(t *testing.T) {
	s := newBatch(t)
	rev := func(id string) string {
		return readBatch(t, s, []string{id}, BatchOpts{Texts: true}).Containers[0].Revision
	}
	first := rev(s.a)
	if len(first) != 64 || rev(s.a) != first {
		t.Fatalf("revision %q is not a stable sha256", first)
	}
	other := rev(s.b)
	if other == first {
		t.Fatal("two containers share a revision")
	}
	slot := s.tree(s.a)[0]
	s.write(s.a, []Op{update(slot.Slot, blobOf(t, slot), "edited")})
	changed := rev(s.a)
	if changed == first || rev(s.b) != other {
		t.Fatal("an edit moved the wrong revisions")
	}
	admit(t, s.dial, []chaosdial.Op{chaosdial.OpAdd(s.a, "frontmatter", chaosdial.Literal("title: t"))}, "notes")
	if rev(s.a) == changed {
		t.Fatal("frontmatter did not move the revision")
	}
}

func TestTheBatchCostsTheSameWhateverN(t *testing.T) {
	counted := func(n int) (int, int) {
		r := newRig(t)
		store := &counting{FixtureStore: blobs.NewFixtureStore()}
		r.facet.Blobs = store
		ids := []string{}
		for i := range n {
			c := r.note("n" + string(rune('a'+i)))
			r.write(c, []Op{add("one-"+string(rune('a'+i)), "a0"), add("two-"+string(rune('a'+i)), "a1")})
			ids = append(ids, c)
		}
		r.dial.reset()
		store.fetches = 0
		out, err := ReadContainers(bg, r.facet, ids, BatchOpts{Texts: true})
		noErr(t, err)
		eq(t, len(out.Containers), n, "containers")
		return len(r.dial.quads) + len(r.dial.scalars), store.fetches
	}
	oneCalls, oneFetches := counted(1)
	manyCalls, manyFetches := counted(25)
	if oneCalls != manyCalls || oneFetches != manyFetches || manyCalls > 4 || manyFetches != 1 {
		t.Fatalf("N=1: %d calls %d fetches; N=25: %d calls %d fetches", oneCalls, oneFetches, manyCalls, manyFetches)
	}
}

func TestTheBatchAnswersAFrontmatterOnlyContainerEmptyAndNotMissing(t *testing.T) {
	r := newRig(t)
	f := r.note("f")
	admit(t, r.dial, []chaosdial.Op{chaosdial.OpAdd(f, "frontmatter", chaosdial.Literal("title: t"))}, "notes")
	for _, facts := range []bool{false, true} {
		r.dial.reset()
		out, err := ReadContainers(bg, r.facet, []string{f}, BatchOpts{Texts: true, Facts: facts})
		noErr(t, err)
		eq(t, out.Missing, []string{}, "missing")
		eq(t, out.Containers, []BatchContainer{{Container: f, Revision: sha([]any{[]string{}, "title: t"}), Frontmatter: Str("title: t"), Blocks: []Block{}}}, "containers")
		eq(t, len(r.dial.quads), 1, "quad reads")
	}
}

func TestTheBatchAsksForExactlyTheTreePredicatesTheFactsOnlyOnRequest(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	r.write(c, []Op{addFacts("t", "a", lit("authorKind", "ai"))})
	r.dial.reset()
	plain, err := ReadContainers(bg, r.facet, []string{c}, BatchOpts{Texts: true})
	noErr(t, err)
	eq(t, predsOf(r.dial.quads), [][]string{{PredMember, PredFrontmatter}, basePredicates}, "predicates")
	eq(t, r.dial.scalars, [][]string{{chaosdial.ScopeHash("a")}}, "scalars")
	if plain.Containers[0].Blocks[0].Facts != nil {
		t.Fatal("a plain batch carried facts")
	}
	r.dial.reset()
	withFacts, err := ReadContainers(bg, r.facet, []string{c}, BatchOpts{Texts: true, Facts: true})
	noErr(t, err)
	eq(t, r.dial.quads[1].preds, append(slices.Clone(basePredicates), SlotFactPredicates...), "fact predicates")
	eq(t, sorted(r.dial.scalars[0]), sorted([]string{chaosdial.ScopeHash("a"), chaosdial.ScopeHash("ai")}), "scalars")
	eq(t, withFacts.Containers[0].Blocks[0].Facts, []BlockFact{{Predicate: "authorKind", Form: "literal", Value: "ai"}}, "facts")
}

func TestTheBatchDoesNotTakeABlobValuedMembershipForASlot(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	r.write(c, []Op{add("one", "a")})
	admit(t, r.dial, []chaosdial.Op{chaosdial.OpAdd(c, PredMember, chaosdial.Blob("777"))}, "notes")
	real := r.tree(c)[0].Slot
	r.dial.reset()
	out, err := ReadContainers(bg, r.facet, []string{c}, BatchOpts{Texts: true})
	noErr(t, err)
	eq(t, out.Containers[0].Blocks[0].Slot, real, "slot")
	eq(t, r.dial.quads[1].subjects, []string{real}, "subjects")
}

func TestTheBatchShapesASlotWithoutContentPositionOrWellFormedFacts(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	bare := odd(t, r, c, "bare")
	weird := odd(t, r, c, "weird",
		chaosdial.OpAdd("weird", PredPosition, chaosdial.Blob("5")),
		chaosdial.OpAdd("weird", PredContent, chaosdial.Literal("zzz")),
		chaosdial.OpAdd("weird", PredRef, chaosdial.Blob("9")))
	r.dial.reset()
	out, err := ReadContainers(bg, r.facet, []string{c}, BatchOpts{Texts: true})
	noErr(t, err)
	want := []Block{}
	pairs := []string{}
	for _, slot := range sorted([]string{bare, weird}) {
		want = append(want, Block{Slot: slot, Position: fallback + slot, Dangling: true})
		pairs = append(pairs, slot+":")
	}
	eq(t, out.Containers[0].Blocks, want, "blocks")
	eq(t, r.dial.scalars[0], []string{}, "scalars")
	eq(t, out.Containers[0].Revision, sha([]any{pairs, nil}), "revision")
}

func TestTheBatchFallsBackToTheSlotTokenWhenPositionsCannotBeResolved(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	r.write(c, []Op{add("p", "b"), add("q", "a")})
	r.dial.unresolved = true
	out, err := ReadContainers(bg, r.facet, []string{c}, BatchOpts{Texts: true})
	noErr(t, err)
	blocks := out.Containers[0].Blocks
	slots := []string{blocks[0].Slot, blocks[1].Slot}
	eq(t, slots, sorted(slots), "slots")
	eq(t, positions(blocks), []string{fallback + slots[0], fallback + slots[1]}, "positions")
}

func TestTheBatchPinsTheRevisionToItsDigestAndCountsOnlyWhatHasContent(t *testing.T) {
	store := &everywhere{FixtureStore: blobs.NewFixtureStore()}
	r := newRig(t)
	r.facet.Blobs = store
	c := r.note("c")
	r.write(c, []Op{add("real", "a")})
	bare := odd(t, r, c, "bare", chaosdial.OpAdd("bare", PredPosition, chaosdial.Literal("b")))
	var real Slot
	for _, s := range r.tree(c) {
		if s.Slot != bare {
			real = s
		}
	}
	store.fetched = nil
	with, err := ReadContainers(bg, r.facet, []string{c}, BatchOpts{Texts: true})
	noErr(t, err)
	eq(t, store.fetched, [][]string{{blobOf(t, real)}}, "fetched")
	eq(t, with.Containers[0].Revision, sha([]any{[]string{real.Slot + ":" + blobOf(t, real), bare + ":"}, nil}), "revision")
	eq(t, []bool{with.Containers[0].Blocks[0].Dangling, with.Containers[0].Blocks[1].Dangling}, []bool{false, true}, "dangling")
	store.fetched = nil
	without, err := ReadContainers(bg, r.facet, []string{c}, BatchOpts{Texts: false})
	noErr(t, err)
	eq(t, len(store.fetched), 0, "fetches")
	eq(t, []bool{without.Containers[0].Blocks[0].Dangling, without.Containers[0].Blocks[1].Dangling}, []bool{false, true}, "dangling without texts")
	eq(t, without.Containers[0].Blocks[0].Text, (*string)(nil), "text")
}

func TestABlockWithABlobTheStoreLacksIsDanglingOnlyWhenTextsWereAsked(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	admit(t, r.dial, []chaosdial.Op{
		chaosdial.OpCreate("Block", "g"),
		chaosdial.OpAdd(c, PredMember, chaosdial.Node("g")),
		chaosdial.OpAdd("g", PredPosition, chaosdial.Literal("a")),
		chaosdial.OpAdd("g", PredContent, chaosdial.Blob("999999")),
	}, "notes")
	asked, err := ReadContainers(bg, r.facet, []string{c}, BatchOpts{Texts: true})
	noErr(t, err)
	skipped, err := ReadContainers(bg, r.facet, []string{c}, BatchOpts{Texts: false})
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
	r := newRig(t)
	a, origin := r.withBlock("a", "v1")
	b := r.note("b")
	p := r.place(b, origin, "z")
	weird := odd(t, r, b, "weird", chaosdial.OpAdd("weird", PredRef, chaosdial.Blob("9")))
	return placedHistory{rig: r, a: a, b: b, origin: origin, p: p, weird: weird}
}

func TestHistoryAsksNothingMoreOfAContainerThatHoldsNothing(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	r.dial.reset()
	_, err := ContainerHistory(bg, r.facet, c)
	noErr(t, err)
	if len(r.dial.quads) != 1 || len(r.dial.histories) != 1 {
		t.Fatalf("quads %d histories %d", len(r.dial.quads), len(r.dial.histories))
	}
}

func TestHistoryHoldsABlobValuedMembershipToBeNoMember(t *testing.T) {
	r := newRig(t)
	c := r.note("c")
	admit(t, r.dial, []chaosdial.Op{chaosdial.OpAdd(c, PredMember, chaosdial.Blob("777"))}, "notes")
	r.dial.reset()
	_, err := ContainerHistory(bg, r.facet, c)
	noErr(t, err)
	eq(t, len(r.dial.quads), 1, "quad reads")
}

func TestHistoryStopsAfterItsOwnLogWhenNoMemberIsAPlacement(t *testing.T) {
	h := newPlacedHistory(t)
	h.dial.reset()
	_, err := ContainerHistory(bg, h.facet, h.a)
	noErr(t, err)
	eq(t, len(h.dial.histories), 1, "history reads")
}

func TestHistoryAddsTheOriginsTransactionsAskingForExactlyTheWellFormedOrigins(t *testing.T) {
	h := newPlacedHistory(t)
	slot := h.tree(h.a)[0]
	h.write(h.a, []Op{update(h.origin, blobOf(t, slot), "v2")})
	editTx := h.dial.lastTx()
	h.dial.reset()
	hist, err := ContainerHistory(bg, h.facet, h.b)
	noErr(t, err)
	txs := []int64{}
	for _, e := range hist {
		txs = append(txs, e.Tx)
	}
	if !slices.Contains(txs, editTx) || !slices.IsSorted(txs) {
		t.Fatalf("txs = %v, want ascending and holding %d", txs, editTx)
	}
	eq(t, h.dial.histories, [][2][]string{{{h.b}, {PredMember}}, {{h.origin}, {}}}, "history reads")
	eq(t, h.dial.quads[1].preds, []string{PredRef}, "ref predicates")
	if h.dial.quads[1].asOf != nil {
		t.Fatal("the ref read was as-of")
	}
	eq(t, sorted(h.dial.quads[1].subjects), sorted([]string{h.p, h.weird}), "ref subjects")
}

func TestHistoryKeepsItsOwnEntryForATransactionBothLogsShare(t *testing.T) {
	h := newPlacedHistory(t)
	entry := func(tx int64, author string) chaosdial.HistoryEntry {
		return chaosdial.HistoryEntry{Tx: tx, Author: author}
	}
	h.dial.historyStub = func(subjects []string) []chaosdial.HistoryEntry {
		if subjects[0] == h.b {
			return []chaosdial.HistoryEntry{entry(1, "own")}
		}
		return []chaosdial.HistoryEntry{entry(1, "origin"), entry(2, "origin")}
	}
	hist, err := ContainerHistory(bg, h.facet, h.b)
	noErr(t, err)
	eq(t, hist, []chaosdial.HistoryEntry{entry(1, "own"), entry(2, "origin")}, "history")
}

func TestABlockMarshalsToTheWireShape(t *testing.T) {
	text := "hi"
	cases := []struct {
		block Block
		want  string
	}{
		{Block{Slot: "s", Position: "p", BlobID: Str("7"), Text: &text}, `{"slot":"s","position":"p","blobId":"7","text":"hi","dangling":false}`},
		{Block{Slot: "s", Position: "p", Dangling: true}, `{"slot":"s","position":"p","blobId":null,"text":null,"dangling":true}`},
		{Block{Slot: "s", Position: "p", Facts: []BlockFact{}}, `{"slot":"s","position":"p","blobId":null,"text":null,"dangling":false,"facts":[]}`},
		{Block{Slot: "s", Position: "p", Placements: []Placement{}, Ref: &BlockRef{Slot: "o", Container: "c"}},
			`{"slot":"s","position":"p","blobId":null,"text":null,"dangling":false,"ref":{"slot":"o","container":"c"},"placements":[]}`},
		{Block{Slot: "s", Position: "p", Facts: []BlockFact{{Predicate: "links", Form: "literal", Value: "x"}}, Placements: []Placement{{Slot: "q"}}},
			`{"slot":"s","position":"p","blobId":null,"text":null,"dangling":false,"facts":[{"predicate":"links","form":"literal","value":"x"}],"placements":[{"slot":"q"}]}`},
	}
	for _, c := range cases {
		raw, err := json.Marshal(c.block)
		noErr(t, err)
		eq(t, string(raw), c.want, "wire form")
	}
}

func TestContainerRevisionEscapesLikeJSONStringify(t *testing.T) {
	got := ContainerRevision(nil, Str("<a> &     \"q\""))
	sum := sha256.Sum256([]byte("[[],\"<a> &     \\\"q\\\"\"]"))
	eq(t, got, hex.EncodeToString(sum[:]), "revision")
}
