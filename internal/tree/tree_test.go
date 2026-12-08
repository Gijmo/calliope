package tree

import (
	"testing"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func admit(t *testing.T, d chaosdial.Dial, ops []chaosdial.Op, scope string) chaosdial.AdmitResult {
	t.Helper()
	res, err := d.Admit(bg(), ops, scope, nil)
	noErr(t, err)

	return res
}

func TestTreeResolvesZeroOneAndManyMembersInPositionOrder(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	eq(t, rig.tree(doc), []Slot{}, "an empty container")
	for _, c := range []struct{ label, pos, blob string }{
		{"b:a2", "a2", "12"},
		{"b:a0", "a0", "10"},
		{"b:a1", "a1", "11"},
	} {
		if res := admit(t, rig.dial, BirthOps(doc, c.label, c.pos, ContentFact(c.blob)), testNotes); !res.Admitted {
			t.Fatal("birth refused")
		}
	}
	tree := rig.tree(doc)
	got := make([]string, 0, len(tree))
	for _, s := range tree {
		got = append(got, s.Position+":"+blobOf(t, s))
	}
	eq(t, got, []string{"a0:10", "a1:11", "a2:12"}, "positions and blobs")
}

func TestTreeBirthsASlotInOneAdmitBatchWithLabelsResolved(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	before := len(rig.dial.Admits)
	res := admit(t, rig.dial, BirthOps(doc, "b:a0", "a0", ContentFact("17")), testNotes)
	if len(rig.dial.Admits) != before+1 {
		t.Fatalf("a birth took %d admits", len(rig.dial.Admits)-before)
	}
	eq(t, rig.tree(doc), []Slot{{Slot: res.Minted[0], Position: "a0", BlobID: new("17")}}, "tree")
}

func TestTreeSharesOneBlobAcrossContainersAndTwiceInOne(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	a, b := r.note("a"), r.note("b")
	admit(t, r.dial, BirthOps(a, "b:a0", "a0", ContentFact("77")), testNotes)
	admit(t, r.dial, BirthOps(a, "b:a1", "a1", ContentFact("77")), testNotes)
	admit(t, r.dial, BirthOps(b, "b:a0", "a0", ContentFact("77")), testNotes)
	if len(r.tree(a)) != 2 || len(r.tree(b)) != 1 {
		t.Fatal("the shared blob did not land in both containers")
	}
}

func TestTreeMovesBetweenContainersWithoutTouchingTheBlob(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	arg, buf := rig.note("a"), rig.note("b")
	slot := admit(t, rig.dial, BirthOps(arg, "b:a0", "a0", ContentFact("42")), testNotes).Minted[0]
	ops := MoveOps(slot, arg, buf)
	for _, o := range ops {
		if o["predicate"] == PredContent || o.Name() == testCreatenode {
			t.Fatalf("a move touched %v", o)
		}
	}
	admit(t, rig.dial, ops, testNotes)
	eq(t, rig.tree(arg), []Slot{}, "source")
	eq(t, rig.tree(buf), []Slot{{Slot: slot, Position: "a0", BlobID: new("42")}}, "destination")
}

func TestTreeReordersWithoutMintingAndRepointsWithoutReordering(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	first := admit(t, rig.dial, BirthOps(doc, "b:a0", "a0", ContentFact("1")), testNotes).Minted[0]
	second := admit(t, rig.dial, BirthOps(doc, "b:a1", "a1", ContentFact("2")), testNotes).Minted[0]
	reorderOps := RepositionOps(first, "a0", "a1V")
	for _, o := range reorderOps {
		if o.Name() == testCreatenode {
			t.Fatal("a reorder minted")
		}
	}
	admit(t, rig.dial, reorderOps, testNotes)
	slots := rig.tree(doc)
	got := make([]string, 0, len(slots))
	for _, s := range slots {
		got = append(got, s.Slot)
	}
	eq(t, got, []string{second, first}, "order after the reorder")

	held, err := ContentHeldGraphs(bg(), rig.dial, second, "2")
	noErr(t, err)
	admit(t, rig.dial, RepointOps(second, "2", "9", held), testNotes)
	for _, s := range rig.tree(doc) {
		if s.Slot == second && (blobOf(t, s) != "9" || s.Position != "a1") {
			t.Fatalf("repointed slot = %+v", s)
		}
	}
}

func TestTreeRemovesASlotsThreeFactsAndOnlyThose(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	s1 := admit(t, rig.dial, BirthOps(doc, "b:a0", "a0", ContentFact("5")), testNotes).Minted[0]
	admit(t, rig.dial, BirthOps(doc, "b:a1", "a1", ContentFact("6")), testNotes)
	held, err := HeldGraphs(bg(), rig.dial, s1, doc, "a0", ContentFact("5"))
	noErr(t, err)
	admit(t, rig.dial, RemoveOps(s1, doc, "a0", ContentFact("5"), held), testNotes)
	tree := rig.tree(doc)
	if len(tree) != 1 || blobOf(t, tree[0]) != "6" {
		t.Fatalf("tree = %+v", tree)
	}
}

func TestTreeSurfacesADanglingSlotInsteadOfSkippingIt(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	doc := r.note("doc")
	slot := admit(t, r.dial, BirthOps(doc, "b:a0", "a0", ContentFact("3")), testNotes).Minted[0]
	admit(t, r.dial, RepointOps(slot, "3", "3", ownScope())[:1], testNotes)
	eq(t, r.tree(doc), []Slot{{Slot: slot, Position: "a0"}}, "tree")
}

func TestTreeIsolatesTenants(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	doc := r.note("doc")
	admit(t, r.dial, BirthOps(doc, "b:a0", "a0", ContentFact("8")), "documents")
	scopes := make([]string, 0, len(r.dial.Admits))
	for _, a := range r.dial.Admits {
		scopes = append(scopes, a.Scope)
		if a.Scope == testNotes {
			for _, o := range a.Ops {
				if o["predicate"] == PredContent {
					t.Fatal("a documents write landed content in notes")
				}
			}
		}
	}
	eq(t, scopes, []string{testNotes, "documents"}, "scopes")
}

func TestTreeMintsSlotsUnderTheBlockKind(t *testing.T) {
	t.Parallel()
	ops := BirthOps("c0ffee", "b:a0", "a0", ContentFact("1"))
	if ops[0]["kind"] != BlockKind || ops[0].Name() != testCreatenode {
		t.Fatalf("ops[0] = %v", ops[0])
	}
	if ops[3]["to_blob"] != "1" || ops[3]["to_node"] != nil {
		t.Fatalf("ops[3] = %v, want a blob target", ops[3])
	}
}

func TestTreeAPlacementBirthHoldsTheOriginNotABlob(t *testing.T) {
	t.Parallel()
	ops := BirthOps("c0ffee", "b:b0", "b0", RefFact("origin"))
	if ops[3]["predicate"] != PredRef || ops[3]["to_node"] != "origin" || ops[3]["to_blob"] != nil {
		t.Fatalf("ops[3] = %v, want a ref to the origin", ops[3])
	}
}

func TestTreeSlotWithoutPositionSortsLastUnderTheFallbackKey(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{add("kept", "b")})
	admit(t, rig.dial, []chaosdial.Op{
		chaosdial.OpCreate(BlockKind, "bare"),
		chaosdial.OpAdd(doc, PredMember, chaosdial.Node("bare")),
	}, testNotes)
	tree := rig.tree(doc)
	if len(tree) != 2 || tree[0].Position != "b" || tree[1].Position != fallback+tree[1].Slot || tree[1].BlobID != nil {
		t.Fatalf("tree = %+v", tree)
	}
}

func TestTreeReadWithFactsCarriesThemAndWithoutDoesNot(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	rig.write(doc, []Op{addFacts("t", "a0", lit(authorkind, "ai")), add("u", "a1")})
	with, err := ReadTree(bg(), rig.dial, doc, true)
	noErr(t, err)
	eq(t, with[0].Facts, []BlockFact{{Predicate: authorkind, Form: literal2, Value: "ai"}}, "facts")
	eq(t, with[1].Facts, []BlockFact{}, "facts of a slot with none")
	if rig.tree(doc)[0].Facts != nil {
		t.Fatal("a read that did not ask carried facts")
	}
}

func TestTreeHeldGraphsPinsToTheGraphsHoldingEachFact(t *testing.T) {
	t.Parallel()
	rig := newRig(t)
	doc := rig.note("doc")
	slot := admit(t, rig.dial, BirthOps(doc, "b:a0", "a0", ContentFact("5")), "documents").Minted[0]
	held, err := HeldGraphs(bg(), rig.dial, slot, doc, "a0", ContentFact("5"))
	noErr(t, err)
	g := chaosdial.ScopeHash("documents")
	eq(t, held, SlotHeld{Member: HeldIn{g}, Position: HeldIn{g}, Fourth: HeldIn{g}}, "held")
	absent, err := HeldGraphs(bg(), rig.dial, slot, doc, "zz", ContentFact("6"))
	noErr(t, err)
	eq(t, absent.Position, ownScope(), "a fact held nowhere answers the batch's own scope")
	plain, err := HeldGraphs(bg(), plainDial{rig.dial}, slot, doc, "a0", ContentFact("5"))
	noErr(t, err)
	eq(t, plain, slotOwnScope(), "a dial that cannot say")
	own, err := ContentHeldGraphs(bg(), plainDial{rig.dial}, slot, "5")
	noErr(t, err)
	eq(t, own, ownScope(), "content on a dial that cannot say")
}

func TestTreeHeldGraphsDedupesAFactHeldInOneGraphTwice(t *testing.T) {
	t.Parallel()
	edges := []chaosdial.PlacedEdge{
		{Predicate: PredPosition, Domain: chaosdial.DomainScalar, Value: "a0", Graph: "g1"},
		{Predicate: PredPosition, Domain: chaosdial.DomainScalar, Value: "a0", Graph: "g1"},
		{Predicate: PredPosition, Domain: chaosdial.DomainScalar, Value: "a0", Graph: "g2"},
	}
	eq(t, graphsHolding(edges, PredPosition, chaosdial.DomainScalar, "a0"), HeldIn{"g1", "g2"}, "graphs")
}

func TestTreeStrAndOrNilBuildPointers(t *testing.T) {
	t.Parallel()
	const probe = "x"
	if *Str(probe) != probe || orNil("v", false) != nil || *orNil("v", true) != "v" {
		t.Fatal("pointer helpers misbehave")
	}
}

const testCreatenode = "createNode"
