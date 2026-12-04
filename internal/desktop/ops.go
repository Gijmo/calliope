package desktop

import (
	"context"

	"git.notusmi.com/rob/calliope/internal/tree"
)

// planned is one op's result in the making: an add's is keyed by the index of
// the container op that mints it.
type planned struct {
	addAt    int
	isAdd    bool
	id       string
	orderKey string
}

// ApplySectionOps maps a batch of section ops onto container ops and writes
// them in one transaction: all apply or none. An op that names a section the
// node does not hold refuses the batch as stale_section.
func (s *Store) ApplySectionOps(ctx context.Context, nodeID string, ops []SectionOp) (ApplyResult, error) {
	abs, err := resolve(s.root, nodeID)
	if err != nil {
		return ApplyResult{}, err
	}
	defer s.lock(abs)()
	blocks, err := s.ingest(ctx, nodeID, abs)
	if err != nil {
		return ApplyResult{}, err
	}
	bySlot := make(map[string]tree.Block, len(blocks))
	for _, b := range blocks {
		bySlot[b.Slot] = b
	}
	container, err := s.container(ctx, nodeID)
	if err != nil {
		return ApplyResult{}, err
	}
	var containerOps []tree.Op
	var plan []planned
	for _, op := range ops {
		switch op.Op {
		case OpAdd:
			plan = append(plan, planned{addAt: len(containerOps), isAdd: true, orderKey: deref(op.OrderKey)})
			containerOps = append(containerOps, tree.Op{Kind: tree.KindAdd, Text: op.Text, Position: deref(op.OrderKey)})
		case OpUpdate:
			cur, ok := bySlot[op.SectionID]
			if !ok {
				return ApplyResult{}, staleSection(op.SectionID, nodeID)
			}
			containerOps = append(containerOps, tree.Op{Kind: tree.KindUpdate, Slot: cur.Slot, OldBlobID: blobOf(cur), Text: op.Text})
			key := cur.Position
			if op.OrderKey != nil && *op.OrderKey != cur.Position {
				key = *op.OrderKey
				containerOps = append(containerOps, tree.Op{Kind: tree.KindReorder, Slot: cur.Slot, OldPosition: cur.Position, Position: key})
			}
			plan = append(plan, planned{id: cur.Slot, orderKey: key})
		case OpDelete:
			cur, ok := bySlot[op.SectionID]
			if !ok {
				return ApplyResult{}, staleSection(op.SectionID, nodeID)
			}
			if cur.BlobID != nil {
				containerOps = append(containerOps, tree.Op{Kind: tree.KindRemove, Slot: cur.Slot, Position: cur.Position, BlobID: *cur.BlobID})
			}
			plan = append(plan, planned{id: cur.Slot, orderKey: cur.Position})
		default:
			cur, ok := bySlot[op.SectionID]
			if !ok {
				return ApplyResult{}, staleSection(op.SectionID, nodeID)
			}
			key := deref(op.OrderKey)
			containerOps = append(containerOps, tree.Op{Kind: tree.KindReorder, Slot: cur.Slot, OldPosition: cur.Position, Position: key})
			plan = append(plan, planned{id: cur.Slot, orderKey: key})
		}
	}
	var minted map[int]string
	if len(containerOps) > 0 {
		res, err := s.write(ctx, container, containerOps)
		if err != nil {
			return ApplyResult{}, err
		}
		minted = res.Minted
	}
	applied := make([]AppliedOp, len(plan))
	for i, p := range plan {
		id := p.id
		if p.isAdd {
			if m, ok := minted[p.addAt]; ok {
				id = m
			}
		}
		applied[i] = AppliedOp{ID: id, OrderKey: p.orderKey}
	}
	fresh, err := s.blocks(ctx, nodeID)
	if err != nil {
		return ApplyResult{}, err
	}
	if err := s.project(ctx, nodeID, abs, projectionOf(fresh)); err != nil {
		return ApplyResult{}, err
	}
	return ApplyResult{Sections: tree.SectionsOf(fresh), Applied: applied}, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
