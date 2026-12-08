package tree

import "testing"

func bblock(slot, position, text string) Block {
	return Block{Slot: slot, Position: position, BlobID: new("blob-" + text), Text: new(text)}
}

func dangling(slot, position string) Block {
	return Block{Slot: slot, Position: position, Dangling: true}
}

func secs(texts ...string) []SectionInput {
	out := make([]SectionInput, 0, len(texts))
	for _, t := range texts {
		out = append(out, SectionInput{Text: t})
	}

	return out
}

func TestSectionsOfMapsSlotToIDPositionToOrderKeyAndDanglingToEmptyProse(t *testing.T) {
	t.Parallel()
	eq(t, SectionsOf([]Block{
		{Slot: "s1", Position: "p1", BlobID: new("b"), Text: new("hi")},
		{Slot: "s2", Position: "p2", Dangling: true},
	}), []Section{{ID: "s1", Text: "hi", OrderKey: "p1"}, {ID: "s2", Text: "", OrderKey: "p2"}}, "sections")
}

func TestBodyDiffUpdatesTheSharedPrefixInPlaceAppendsAfterTheTailRemovesTheSurplus(t *testing.T) {
	t.Parallel()
	ops := BodyDiffOps([]Block{bblock("s1", "1", "a"), bblock("s2", "2", "b"), bblock("s3", "3", "c")}, secs("a", "B"))
	eq(t, ops, []Op{
		{Kind: KindUpdate, Slot: "s2", OldBlobID: "blob-b", Text: "B"},
		{Kind: KindRemove, Slot: "s3", Position: "3", BlobID: "blob-c"},
	}, "ops")
	grown := BodyDiffOps([]Block{bblock("s1", "1", "a")}, secs("a", "x", "y"))
	if len(grown) != 2 || grown[0].Kind != KindAdd || grown[1].Kind != KindAdd ||
		(grown[0].Position <= "1" || grown[1].Position <= grown[0].Position) {
		t.Fatalf("grown = %+v", grown)
	}
}

func TestAnEmptyDiffIsNoOpsAndADanglingSurplusSlotIsLeftForTheCensus(t *testing.T) {
	t.Parallel()
	eq(t, BodyDiffOps([]Block{bblock("s1", "1", "a")}, secs("a")), []Op{}, "equal")
	eq(t, BodyDiffOps([]Block{bblock("s1", "1", "a"), dangling("s2", "2")}, secs("a")), []Op{}, "dangling surplus")
}

func TestADanglingBlockInTheSharedPrefixIsRewrittenWithAnEmptyOldBlob(t *testing.T) {
	t.Parallel()
	eq(
		t,
		BodyDiffOps([]Block{dangling("s1", "1")}, secs("now")),
		[]Op{{Kind: KindUpdate, Slot: "s1", OldBlobID: "", Text: "now"}},
		"ops",
	)
}

func TestADanglingBlockWantedAsEmptyProseIsAlreadyEqual(t *testing.T) {
	t.Parallel()
	eq(t, BodyDiffOps([]Block{dangling("s1", "1")}, secs("")), []Op{}, "ops")
}

func TestAnEmptyContainerTakesExtrasFromTheFloorInAscendingOrder(t *testing.T) {
	t.Parallel()
	ops := BodyDiffOps(nil, secs("a", "b"))
	if len(ops) != 2 || ops[0].Position == "" || ops[1].Position <= ops[0].Position || ops[0].Text != "a" ||
		ops[1].Text != "b" {
		t.Fatalf("ops = %+v", ops)
	}
}

func TestKeysThatWouldOutgrowTheCapReLayTheKeptBlocksGuardedInTheSameDiff(t *testing.T) {
	t.Parallel()
	ops := BodyDiffOps([]Block{bblock("s1", "01", "a"), bblock("s2", "9999", "b")}, secs("a", "b", "c"))
	eq(t, ops, []Op{
		{Kind: KindReorder, Slot: "s2", OldPosition: "9999", Position: "02", Guard: true},
		{Kind: KindAdd, Text: "c", Position: "03"},
	}, "ops")
}

func TestAReLayMovesEveryKeptBlockWhoseKeyChangesInOrder(t *testing.T) {
	t.Parallel()
	ops := BodyDiffOps([]Block{bblock("s1", "5", "a"), bblock("s2", "9999", "b")}, secs("a", "b", "c"))
	kinds := []string{ops[0].Kind, ops[1].Kind, ops[2].Kind}
	eq(t, kinds, []string{KindReorder, KindReorder, KindAdd}, "kinds")
	eq(t, ops[0], Op{Kind: KindReorder, Slot: "s1", OldPosition: "5", Position: "01", Guard: true}, "first")
}

func TestBodyDiffRemovesOnlyBlocksPastTheSharedPrefixCarryingTheirPosition(t *testing.T) {
	t.Parallel()
	ops := BodyDiffOps([]Block{bblock("s1", "1", "a"), bblock("s2", "2", "b"), dangling("s3", "3")}, secs("a"))
	eq(t, ops, []Op{{Kind: KindRemove, Slot: "s2", Position: "2", BlobID: "blob-b"}}, "ops")
}

func TestBodiesReadAndWriteOneContainerThroughTheFacet(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	bodies := NewBodies(rig.facet, "")
	token := rig.note("c")
	noErr(t, bodies.SaveBody(bg(), token, secs(testOne, "two")))
	got, err := bodies.ReadBody(bg(), token)
	noErr(t, err)
	eq(t, []string{got[0].Text, got[1].Text}, []string{testOne, "two"}, "body")
	noErr(t, bodies.SaveBody(bg(), token, secs(testOne)))
	got, err = bodies.ReadBody(bg(), token)
	noErr(t, err)
	eq(t, len(got), 1, "body after shrinking")
	eq(t, rig.dial.lastScope(t), testNotes, "scope")
}

func TestSaveContainerBodyWritesAtTheNotesTenantByDefaultAndTheNamedTenantWhenGiven(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	doc := r.note("doc", "documents")
	noErr(t, SaveContainerBody(bg(), r.facet, doc, secs(testOne), ""))
	eq(t, r.dial.lastScope(t), testNotes, "default")
	noErr(t, SaveContainerBody(bg(), r.facet, doc, secs(testOne, "two"), "documents"))
	eq(t, r.dial.lastScope(t), "documents", "named")
}

func TestASaveThatDiffsToNothingOpensNoTransaction(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	doc := r.note("doc")
	noErr(t, SaveContainerBody(bg(), r.facet, doc, secs(testOne), ""))
	n := len(r.dial.Admits)
	noErr(t, SaveContainerBody(bg(), r.facet, doc, secs(testOne), ""))
	eq(t, len(r.dial.Admits), n, "admits")
}

func TestASaveThatRewritesABodyKeepsSlotIdentity(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	doc := r.note("doc")
	b := NewBodies(r.facet, "")
	noErr(t, b.SaveBody(bg(), doc, secs("a", "b")))
	before, _ := b.ReadBody(bg(), doc)
	noErr(t, b.SaveBody(bg(), doc, secs("a", "B", "c")))
	after, _ := b.ReadBody(bg(), doc)
	eq(t, []string{after[0].Text, after[1].Text, after[2].Text}, []string{"a", "B", "c"}, "texts")
	eq(t, []string{after[0].ID, after[1].ID}, []string{before[0].ID, before[1].ID}, "ids")
}

const bodyContainer = "abababababababababababababababababababababababababababababababab"

func TestAppendThroughTheWritePathKeepsKeyLengthBoundedAndOrderPreservedOver50Appends(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	bodies := NewBodies(rig.facet, "")
	want := make([]string, 0, 50)
	longest := 0
	for i := range 50 {
		want = append(want, "block "+string(rune('A'+i%26))+string(rune('a'+i/26)))
		in := make([]SectionInput, 0, len(want))
		for _, w := range want {
			in = append(in, SectionInput{Text: w})
		}
		noErr(t, bodies.SaveBody(bg(), bodyContainer, in))
		blocks := rig.read(bodyContainer, ReadOpts{}).Blocks
		eq(t, texts(blocks), want, "texts")
		keys := positions(blocks)
		for i := 1; i < len(keys); i++ {
			if keys[i-1] >= keys[i] {
				t.Fatalf("keys not strictly ascending: %v", keys)
			}
		}
		for _, k := range keys {
			longest = max(longest, len(k))
		}
	}
	if longest > 4 {
		t.Fatalf("longest key is %d", longest)
	}
}

func TestMoveBlocksToTheEndOfADestinationKeepsKeysBoundedOver30SingleBlockMoves(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	from, dest := rig.note("src"), rig.note("dst")
	ops := make([]Op, 0, 30)
	for i := range 30 {
		ops = append(
			ops,
			add("m"+string(rune('a'+i%26))+string(rune('a'+i/26)), string(rune('0'+(i+1)/10))+string(rune('0'+(i+1)%10))),
		)
	}
	rig.write(from, ops)
	order := rig.read(from, ReadOpts{}).Blocks
	for _, b := range order {
		_, err := MoveBlocks(bg(), rig.facet, MoveArgs{From: from, To: dest, Slots: []string{b.Slot}}, "")
		noErr(t, err)
		keys := positions(rig.read(dest, ReadOpts{}).Blocks)
		for i, k := range keys {
			if len(k) > 4 || (i > 0 && keys[i-1] >= k) {
				t.Fatalf("keys = %v", keys)
			}
		}
	}
	eq(t, texts(rig.read(dest, ReadOpts{}).Blocks), texts(order), "destination order")
}

const testOne = "one"

const testNotes = "notes"
