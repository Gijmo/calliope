package tree

import (
	"strconv"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

// DefaultTenant is the tenant a write, move or patch lands in when the caller
// names none.
const DefaultTenant = "notes"

// The op kinds of a container save.
const (
	KindAdd     = "add"
	KindUpdate  = "update"
	KindReorder = "reorder"
	KindRemove  = "remove"
)

// Facet is the write path's backend: the prose store, the graph dial and the
// census's store surface. The author of a write rides the context of each call.
type Facet struct {
	Blobs blobs.ProseStore
	Dial  chaosdial.Dial
	// Scope maps a tenant to its graph scope; nil is the environment-aware
	// chaosdial.TenantScope.
	Scope func(tenant string) string
	// GC is the census's store surface, present on backends that can reap.
	GC blobs.GcStore
	// Policy is the cross-tenant placement policy; nil is
	// DefaultPlacementPolicy, which refuses a placement across tenants.
	Policy PlacementPolicy
}

func (f *Facet) scopeOf(tenant string) string {
	if f.Scope != nil {
		return f.Scope(tenant)
	}

	return chaosdial.TenantScope(tenant, nil)
}

func (f *Facet) policy() PlacementPolicy {
	if f.Policy != nil {
		return f.Policy
	}

	return DefaultPlacementPolicy
}

func tenantOrDefault(tenant string) string {
	if tenant == "" {
		return DefaultTenant
	}

	return tenant
}

// Op is one container-save op: aglaia's tree diff maps onto these directly.
// Which fields an op reads depends on Kind.
type Op struct {
	// Kind is add, update, reorder or remove.
	Kind string
	// Text is the prose of an add or an update.
	Text string
	// Ref, on an add, places that origin slot instead of writing Text. The
	// slot's facts live on its origin, so a placement carries none.
	Ref *string
	// Position is the order key of an add or reorder, and the position a
	// remove holds.
	Position string
	// Slot is the slot an update, reorder or remove acts on.
	Slot string
	// OldBlobID is the blob an update was based on: the value-CAS.
	OldBlobID string
	// OldPosition is the position a reorder was read at.
	OldPosition string
	// BlobID is the blob a remove holds: a placement's origin's, or "" for a
	// dangling placement.
	BlobID string
	// Facts are the slot's metadata on an add or an update; non-nil, even
	// empty, means the caller sent them.
	Facts []SlotFact
	// Guard, on a reorder, holds the slot's position as read, so a rebalance
	// laid from one read conflicts with a concurrent move instead of
	// overwriting it. It is internal and not on the wire.
	Guard bool
	// Placements, on a remove of an origin that still has placements, is
	// PlacementsOrphan to leave them dangling with their ref kept; absent, the
	// save is refused has_placements.
	Placements string
}

// PlacementsOrphan is the Placements value that orphans an origin's
// placements.
const PlacementsOrphan = "orphan"

// WriteResult is the per-save outcome. Indexes key into the original ops.
type WriteResult struct {
	// Noop is true when every op netted out: nothing was written anywhere.
	Noop bool `json:"noop"`
	// Applied is the indexes of ops that survived netting and rode the batch.
	Applied []int `json:"applied"`
	// Minted is op index to minted slot token, adds only.
	Minted map[int]string `json:"minted"`
	// BlobIDs is op index to blob id, adds and updates.
	BlobIDs map[int]string `json:"blob_ids"`
	// Tx is the graph transaction the batch landed as: nil on a noop, or when
	// the gate answered none.
	Tx *int64 `json:"tx,omitempty"`
	// Routed is op index to the origin slot an edit through a placement
	// rewrote; nil unless a save routed one.
	Routed map[int]string `json:"routed,omitempty"`
	// Orphaned is the placements left dangling by this save: the ones a remove
	// with PlacementsOrphan meant to orphan, plus any placed concurrently (the
	// post-commit detector). Nil unless the save removed an origin that had
	// placements.
	Orphaned []OrphanedPlacement `json:"orphaned,omitempty"`
}

// WireOp is an op as the wire sends it: an add may carry text or ref.
type WireOp struct {
	Op          string     `json:"op"`
	Text        *string    `json:"text,omitempty"`
	Ref         *string    `json:"ref,omitempty"`
	Position    string     `json:"position,omitempty"`
	Slot        string     `json:"slot,omitempty"`
	OldBlobID   string     `json:"old_blob_id,omitempty"`
	OldPosition string     `json:"old_position,omitempty"`
	BlobID      string     `json:"blob_id,omitempty"`
	Facts       []SlotFact `json:"facts,omitempty"`
	Placements  string     `json:"placements,omitempty"`
}

// ContainerOps narrows wire ops to Ops: an add sends exactly one of text or
// ref. It answers the bad_args detail instead when one does not.
func ContainerOps(ops []WireOp) ([]Op, string) {
	out := make([]Op, 0, len(ops))
	for idx, wireOp := range ops {
		operation := Op{
			Kind: wireOp.Op, Position: wireOp.Position, Slot: wireOp.Slot, OldBlobID: wireOp.OldBlobID,
			OldPosition: wireOp.OldPosition, BlobID: wireOp.BlobID, Facts: wireOp.Facts, Placements: wireOp.Placements,
		}
		if wireOp.Op == KindAdd {
			if (wireOp.Text == nil) == (wireOp.Ref == nil) {
				return nil, "ops[" + strconv.Itoa(idx) + "]: an add sends exactly one of text or ref"
			}
			operation.Ref = wireOp.Ref
		}
		if wireOp.Text != nil {
			operation.Text = *wireOp.Text
		}
		out = append(out, operation)
	}

	return out, ""
}
