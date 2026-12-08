// Package tree is calliope's container tree over the chaos graph: a container
// holds Block slots through tree_member, each slot orders itself with
// tree_position and holds its prose as a blob (tree_content) or places another
// slot's (tree_ref). It builds the admit ops that birth, reposition, repoint,
// move and retract slots, reads a container back, and writes and patches one
// atomically under value-CAS.
package tree

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

// The tree's predicates and the slot node's kind.
const (
	// PredMember is container to slot membership.
	PredMember = "tree_member"
	// PredPosition is slot to fractional order key: an opaque scalar ordered
	// bytewise.
	PredPosition = "tree_position"
	// PredContent is slot to blob reference, the blob domain, never a literal.
	PredContent = "tree_content"
	// PredRef is placement slot to origin slot, the node domain: transclusion.
	// A slot holds exactly one of PredContent or PredRef. Reads resolve a
	// placement through its origin's current blob, one hop and never a chain;
	// an edit through a placement rewrites the origin.
	PredRef = "tree_ref"
	// BlockKind is the slot node's kind, declared in chaos's closed kind set.
	BlockKind = "Block"
	// PredFrontmatter is the note's frontmatter literal, read in a batch with
	// the tree.
	PredFrontmatter = "frontmatter"
)

// danglingPrefix prefixes a slot's token as the position of a slot that has
// none, so it sorts after every real key and its token breaks ties.
const danglingPrefix = "￿"

// Fourth is the fact that makes a slot what it is beside its membership and
// position: the blob it holds or the origin slot it places.
type Fourth struct {
	Predicate string
	Domain    string
	Value     string
}

// ContentFact is the fourth fact of a slot holding blobID.
func ContentFact(blobID string) Fourth {
	return Fourth{Predicate: PredContent, Domain: chaosdial.DomainBlob, Value: blobID}
}

// RefFact is the fourth fact of a placement of origin.
func RefFact(origin string) Fourth {
	return Fourth{Predicate: PredRef, Domain: chaosdial.DomainNode, Value: origin}
}

func (f Fourth) target() chaosdial.Target {
	if f.Domain == chaosdial.DomainBlob {
		return chaosdial.Blob(f.Value)
	}

	return chaosdial.Node(f.Value)
}

// BirthOps births one slot: it mints the Block node and attaches membership,
// position and the fourth fact in one batch, then any factOps (the slot's
// metadata, built by SlotFactOps against the same slotLabel). slotLabel is the
// batch-local mint reference, which the caller keeps unique within a batch.
func BirthOps(container, slotLabel, position string, fourth Fourth, factOps ...chaosdial.Op) []chaosdial.Op {
	return slices.Concat([]chaosdial.Op{
		chaosdial.OpCreate(BlockKind, slotLabel),
		chaosdial.OpAdd(container, PredMember, chaosdial.Node(slotLabel)),
		chaosdial.OpAdd(slotLabel, PredPosition, chaosdial.Literal(position)),
		chaosdial.OpAdd(slotLabel, fourth.Predicate, fourth.target()),
	}, factOps)
}

// HeldIn is the graphs a retraction pins to; "" is the batch's own scope.
type HeldIn []string

func ownScope() HeldIn {
	return HeldIn{""}
}

// SlotHeld is where each of a slot's three tree facts is held: its membership
// in the container, its position and its fourth fact.
type SlotHeld struct {
	Member, Position, Fourth HeldIn
}

func slotOwnScope() SlotHeld {
	return SlotHeld{Member: ownScope(), Position: ownScope(), Fourth: ownScope()}
}

func graphsHolding(edges []chaosdial.PlacedEdge, predicate, domain, value string) HeldIn {
	var graphs HeldIn
	for _, e := range edges {
		if e.Predicate == predicate && e.Domain == domain && e.Value == value && !slices.Contains(graphs, e.Graph) {
			graphs = append(graphs, e.Graph)
		}
	}
	if len(graphs) == 0 {
		return ownScope()
	}

	return graphs
}

// HeldGraphs is where a slot's tree facts are held, for a retraction to pin
// to. A dial that cannot say, a fact the door placed in no named scope, or a
// fact not held at all answers the batch's own scope.
func HeldGraphs(
	ctx context.Context,
	dial chaosdial.Dial,
	slot, container, position string,
	fourth Fourth,
) (SlotHeld, error) {
	placed, ok := chaosdial.AsPlaced(dial)
	if !ok {
		return slotOwnScope(), nil
	}
	own, err := placed.PlacedEdges(ctx, slot)
	if err != nil {
		return SlotHeld{}, fmt.Errorf("chaosdial.PlacedReader.PlacedEdges: %w", err)
	}
	box, err := placed.PlacedEdges(ctx, container)
	if err != nil {
		return SlotHeld{}, fmt.Errorf("chaosdial.PlacedReader.PlacedEdges: %w", err)
	}

	return SlotHeld{
		Member:   graphsHolding(box, PredMember, chaosdial.DomainNode, slot),
		Position: graphsHolding(own, PredPosition, chaosdial.DomainScalar, position),
		Fourth:   graphsHolding(own, fourth.Predicate, fourth.Domain, fourth.Value),
	}, nil
}

// ContentHeldGraphs is the graphs a slot's content fact for blobID is held in.
func ContentHeldGraphs(ctx context.Context, dial chaosdial.Dial, slot, blobID string) (HeldIn, error) {
	placed, ok := chaosdial.AsPlaced(dial)
	if !ok {
		return ownScope(), nil
	}
	own, err := placed.PlacedEdges(ctx, slot)
	if err != nil {
		return nil, fmt.Errorf("chaosdial.PlacedReader.PlacedEdges: %w", err)
	}

	return graphsHolding(own, PredContent, chaosdial.DomainBlob, blobID), nil
}

// RemoveOps retracts a slot's three facts, each in the graphs held names for
// it. The origin of a placement is untouched, and tombstoning the node itself
// is the writer's concern: the facts are what structure reads consult.
func RemoveOps(slot, container, position string, fourth Fourth, held SlotHeld) []chaosdial.Op {
	ops := make([]chaosdial.Op, 0, len(held.Member)+len(held.Position)+len(held.Fourth))
	for _, g := range held.Member {
		ops = append(ops, chaosdial.OpRemove(container, PredMember, chaosdial.Node(slot), g))
	}
	for _, g := range held.Position {
		ops = append(ops, chaosdial.OpRemove(slot, PredPosition, chaosdial.Literal(position), g))
	}
	for _, g := range held.Fourth {
		ops = append(ops, chaosdial.OpRemove(slot, fourth.Predicate, fourth.target(), g))
	}

	return ops
}

// RepointOps repoints a slot's content: the edit. It touches only the content
// fact, retracting the old one in each of heldIn.
func RepointOps(slot, oldBlobID, newBlobID string, heldIn HeldIn) []chaosdial.Op {
	ops := []chaosdial.Op{}
	for _, g := range heldIn {
		ops = append(ops, chaosdial.OpRemove(slot, PredContent, chaosdial.Blob(oldBlobID), g))
	}

	return append(ops, chaosdial.OpAdd(slot, PredContent, chaosdial.Blob(newBlobID)))
}

// RepositionOps repositions a slot: the reorder. It touches only the position
// fact.
func RepositionOps(slot, oldPosition, newPosition string) []chaosdial.Op {
	return []chaosdial.Op{
		chaosdial.OpRemove(slot, PredPosition, chaosdial.Literal(oldPosition), ""),
		chaosdial.OpAdd(slot, PredPosition, chaosdial.Literal(newPosition)),
	}
}

// MoveOps moves a slot between containers; blob and position are untouched.
func MoveOps(slot, from, to string) []chaosdial.Op {
	return []chaosdial.Op{
		chaosdial.OpRemove(from, PredMember, chaosdial.Node(slot), ""),
		chaosdial.OpAdd(to, PredMember, chaosdial.Node(slot)),
	}
}

// Slot is one resolved tree slot.
type Slot struct {
	Slot     string
	Position string
	// BlobID is the blob id (decimal), or nil when the slot has no content
	// fact: a dangling slot, surfaced and never skipped. A placement's own
	// BlobID is nil until ResolvePlacements fills it.
	BlobID *string
	// Ref is the origin slot when this slot is a placement, else "".
	Ref string
	// Facts is the slot's metadata, non-nil only when the read asked.
	Facts []BlockFact
}

func firstOf(edges []chaosdial.NodeEdge, predicate, domain string) (string, bool) {
	for _, e := range edges {
		if e.Predicate == predicate && e.Domain == domain {
			return e.Value, true
		}
	}

	return "", false
}

// Str is a pointer to s.
//
//go:fix inline
func Str(s string) *string { return new(s) }

func orNil(v string, ok bool) *string {
	if !ok {
		return nil
	}

	return &v
}

func sortSlots(slots []Slot) {
	slices.SortStableFunc(slots, func(a, b Slot) int { return strings.Compare(a.Position, b.Position) })
}

// ReadTree resolves a container to its slots in position order, bytewise,
// matching the sovereign store's COLLATE "C" convention. A slot missing its
// position sorts last, its token breaking the tie deterministically, and a slot
// missing its content reads as dangling.
func ReadTree(ctx context.Context, dial chaosdial.Dial, container string, withFacts bool) ([]Slot, error) {
	memberEdges, err := dial.Edges(ctx, container)
	if err != nil {
		return nil, fmt.Errorf("chaosdial.Dial.Edges: %w", err)
	}
	out := []Slot{}
	for _, nodeEdge := range memberEdges {
		if nodeEdge.Predicate != PredMember || nodeEdge.Domain != chaosdial.DomainNode {
			continue
		}
		edges, err := dial.Edges(ctx, nodeEdge.Value)
		if err != nil {
			return nil, fmt.Errorf("chaosdial.Dial.Edges: %w", err)
		}
		position, ok := firstOf(edges, PredPosition, chaosdial.DomainScalar)
		if !ok {
			position = danglingPrefix + nodeEdge.Value
		}
		blob, hasBlob := firstOf(edges, PredContent, chaosdial.DomainBlob)
		ref, _ := firstOf(edges, PredRef, chaosdial.DomainNode)
		slot := Slot{Slot: nodeEdge.Value, Position: position, BlobID: orNil(blob, hasBlob), Ref: ref}
		if withFacts {
			slot.Facts = FactsFromEdges(edges)
		}
		out = append(out, slot)
	}
	sortSlots(out)

	return out, nil
}
