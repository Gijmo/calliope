package tree

import (
	"testing"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

// born is a note whose empty first block was birthed in the notes graph, as
// create_note does, on a graph-scoped dial.
type born struct {
	*rig
	note, slot, blob string
}

func newBorn(t *testing.T) born {
	r := newRig(t)
	r.dial.GraphScoped = true
	note := r.note("Law")
	blob, err := r.blobs.Mint(bg, "")
	noErr(t, err)
	slot := admit(t, r.dial, BirthOps(note, "b:a0", "a0", ContentFact(blob)), "notes").Minted[0]
	return born{rig: r, note: note, slot: slot, blob: blob}
}

func (b born) contentEdges(slot string) []chaosdial.PlacedEdge {
	out := []chaosdial.PlacedEdge{}
	edges, err := b.dial.PlacedEdges(bg, slot)
	noErr(b.t, err)
	for _, e := range edges {
		if e.Predicate == PredContent {
			out = append(out, e)
		}
	}
	return out
}

func TestTheGraphScopedFixtureKeepsAFactRetractedInTheWrongGraph(t *testing.T) {
	b := newBorn(t)
	admit(t, b.dial, RepointOps(b.slot, b.blob, "999", ownScope), "governance")
	eq(t, len(b.contentEdges(b.slot)), 2, "content edges")
}

func TestAGovernanceUpdateOfANotesBornBlockLeavesOneContentEdgeAndACASOnTheReadBlobLands(t *testing.T) {
	b := newBorn(t)
	first, err := WriteContainer(bg, b.facet, b.note, []Op{update(b.slot, b.blob, "first")}, "governance")
	noErr(t, err)
	eq(t, len(b.contentEdges(b.slot)), 1, "content edges")

	head := b.read(b.note, ReadOpts{}).Blocks[0].BlobID
	batch, err := ReadContainers(bg, b.facet, []string{b.note}, BatchOpts{Texts: true})
	noErr(t, err)
	if deref(head) != first.BlobIDs[0] || deref(batch.Containers[0].Blocks[0].BlobID) != deref(head) {
		t.Fatalf("head blob %v batch blob %v want %s", deref(head), deref(batch.Containers[0].Blocks[0].BlobID), first.BlobIDs[0])
	}
	_, err = WriteContainer(bg, b.facet, b.note, []Op{update(b.slot, deref(head), "second")}, "governance")
	noErr(t, err)
	eq(t, deref(b.read(b.note, ReadOpts{}).Blocks[0].Text), "second", "text")
	eq(t, len(b.contentEdges(b.slot)), 1, "content edges")
}

func TestAGovernanceRemoveOfANotesBornBlockRetractsAllThreeFactsWhereTheyAreHeld(t *testing.T) {
	b := newBorn(t)
	_, err := WriteContainer(bg, b.facet, b.note, []Op{remove(b.slot, "a0", b.blob)}, "governance")
	noErr(t, err)
	eq(t, b.tree(b.note), []Slot{}, "tree")
	own, _ := b.dial.PlacedEdges(bg, b.slot)
	eq(t, len(own), 0, "the slot's facts")
	members, _ := b.dial.PlacedEdges(bg, b.note)
	for _, e := range members {
		if e.Predicate == PredMember {
			t.Fatalf("membership left: %+v", e)
		}
	}
}

func TestAGovernanceRemoveOfANotesBornPlacementRetractsMembershipPositionAndReferenceWhereTheyAreHeld(t *testing.T) {
	origin := newBorn(t)
	_, err := WriteContainer(bg, origin.facet, origin.note, []Op{update(origin.slot, origin.blob, "x")}, "notes")
	noErr(t, err)
	boxNote := origin.rig.note("Box")
	boxBlob, err := origin.blobs.Mint(bg, "")
	noErr(t, err)
	emptySlot := admit(t, origin.dial, BirthOps(boxNote, "b:a0", "a0", ContentFact(boxBlob)), "notes").Minted[0]
	_, err = WriteContainer(bg, origin.facet, boxNote, []Op{remove(emptySlot, "a0", boxBlob)}, "notes")
	noErr(t, err)
	placed, err := WriteContainer(bg, origin.facet, boxNote, []Op{addRef(origin.slot, "b0")}, "notes")
	noErr(t, err)
	placement := placed.Minted[0]
	eq(t, origin.tree(boxNote)[0].Ref, origin.slot, "ref")

	_, err = WriteContainer(bg, origin.facet, boxNote, []Op{remove(placement, "b0", "")}, "governance")
	noErr(t, err)
	eq(t, origin.tree(boxNote), []Slot{}, "tree")
	own, _ := origin.dial.PlacedEdges(bg, placement)
	eq(t, len(own), 0, "the placement's facts")
	members, _ := origin.dial.PlacedEdges(bg, boxNote)
	for _, e := range members {
		if e.Predicate == PredMember {
			t.Fatalf("membership left: %+v", e)
		}
	}
}
