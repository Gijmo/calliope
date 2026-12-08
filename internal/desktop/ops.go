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
	var containerOps []tree.Op
	var plan []planned
	for _, sectionOp := range ops {
		switch sectionOp.Op {
		case OpAdd:
			plan = append(plan, planned{addAt: len(containerOps), isAdd: true, orderKey: deref(sectionOp.OrderKey)})
			containerOps = append(
				containerOps,
				tree.Op{Kind: tree.KindAdd, Text: sectionOp.Text, Position: deref(sectionOp.OrderKey)},
			)
		case OpUpdate:
			cur, ok := bySlot[sectionOp.SectionID]
			if !ok {
				return ApplyResult{}, staleSection(sectionOp.SectionID, nodeID)
			}
			containerOps = append(
				containerOps,
				tree.Op{Kind: tree.KindUpdate, Slot: cur.Slot, OldBlobID: blobOf(cur), Text: sectionOp.Text},
			)
			key := cur.Position
			if sectionOp.OrderKey != nil && *sectionOp.OrderKey != cur.Position {
				key = *sectionOp.OrderKey
				containerOps = append(
					containerOps,
					tree.Op{Kind: tree.KindReorder, Slot: cur.Slot, OldPosition: cur.Position, Position: key},
				)
			}
			plan = append(plan, planned{id: cur.Slot, orderKey: key})
		case OpDelete:
			cur, ok := bySlot[sectionOp.SectionID]
			if !ok {
				return ApplyResult{}, staleSection(sectionOp.SectionID, nodeID)
			}
			if cur.BlobID != nil {
				containerOps = append(
					containerOps,
					tree.Op{Kind: tree.KindRemove, Slot: cur.Slot, Position: cur.Position, BlobID: *cur.BlobID},
				)
			}
			plan = append(plan, planned{id: cur.Slot, orderKey: cur.Position})
		default:
			cur, ok := bySlot[sectionOp.SectionID]
			if !ok {
				return ApplyResult{}, staleSection(sectionOp.SectionID, nodeID)
			}
			key := deref(sectionOp.OrderKey)
			containerOps = append(
				containerOps,
				tree.Op{Kind: tree.KindReorder, Slot: cur.Slot, OldPosition: cur.Position, Position: key},
			)
			plan = append(plan, planned{id: cur.Slot, orderKey: key})
		}
	}
	var minted map[int]string
	if len(containerOps) > 0 {
		res, writeErr := s.write(ctx, s.cached(nodeID), containerOps)
		if writeErr != nil {
			return ApplyResult{}, writeErr
		}
		minted = res.Minted
	}
	applied := make([]AppliedOp, len(plan))
	for idx, planned := range plan {
		ident := planned.id
		if planned.isAdd {
			if m, ok := minted[planned.addAt]; ok {
				ident = m
			}
		}
		applied[idx] = AppliedOp{ID: ident, OrderKey: planned.orderKey}
	}
	fresh, err := s.blocks(ctx, nodeID)
	if err != nil {
		return ApplyResult{}, err
	}
	err = s.project(ctx, nodeID, abs, projectionOf(fresh))
	if err != nil {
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
