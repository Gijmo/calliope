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
	containerOps, plan, err := planSectionOps(ops, bySlot, nodeID)
	if err != nil {
		return ApplyResult{}, err
	}
	minted, err := s.writeSectionOps(ctx, nodeID, containerOps)
	if err != nil {
		return ApplyResult{}, err
	}
	applied := appliedOps(plan, minted)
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

func (s *Store) writeSectionOps(ctx context.Context, nodeID string, containerOps []tree.Op) (map[int]string, error) {
	var minted map[int]string
	if len(containerOps) == 0 {
		return minted, nil
	}
	res, err := s.write(ctx, s.cached(nodeID), containerOps)
	if err != nil {
		return minted, err
	}

	return res.Minted, nil
}

func appliedOps(plan []planned, minted map[int]string) []AppliedOp {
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

	return applied
}

func planSectionOps(
	ops []SectionOp,
	bySlot map[string]tree.Block,
	nodeID string,
) ([]tree.Op, []planned, error) {
	var containerOps []tree.Op
	var plan []planned
	for _, sectionOp := range ops {
		var made []tree.Op
		var step planned
		if sectionOp.Op == OpAdd {
			made, step = planAdd(sectionOp, len(containerOps))
		} else {
			cur, ok := bySlot[sectionOp.SectionID]
			if !ok {
				return nil, nil, staleSection(sectionOp.SectionID, nodeID)
			}
			switch sectionOp.Op {
			case OpUpdate:
				made, step = planUpdate(sectionOp, cur)
			case OpDelete:
				made, step = planDelete(cur)
			default:
				made, step = planReorder(sectionOp, cur)
			}
		}
		containerOps = append(containerOps, made...)
		plan = append(plan, step)
	}

	return containerOps, plan, nil
}

func planAdd(sectionOp SectionOp, at int) ([]tree.Op, planned) {
	return []tree.Op{{Kind: tree.KindAdd, Text: sectionOp.Text, Position: deref(sectionOp.OrderKey)}},
		planned{addAt: at, isAdd: true, orderKey: deref(sectionOp.OrderKey)}
}

func planUpdate(sectionOp SectionOp, cur tree.Block) ([]tree.Op, planned) {
	made := []tree.Op{{Kind: tree.KindUpdate, Slot: cur.Slot, OldBlobID: blobOf(cur), Text: sectionOp.Text}}
	key := cur.Position
	if sectionOp.OrderKey != nil && *sectionOp.OrderKey != cur.Position {
		key = *sectionOp.OrderKey
		made = append(made, tree.Op{Kind: tree.KindReorder, Slot: cur.Slot, OldPosition: cur.Position, Position: key})
	}

	return made, planned{id: cur.Slot, orderKey: key}
}

func planDelete(cur tree.Block) ([]tree.Op, planned) {
	var made []tree.Op
	if cur.BlobID != nil {
		made = append(made, tree.Op{Kind: tree.KindRemove, Slot: cur.Slot, Position: cur.Position, BlobID: *cur.BlobID})
	}

	return made, planned{id: cur.Slot, orderKey: cur.Position}
}

func planReorder(sectionOp SectionOp, cur tree.Block) ([]tree.Op, planned) {
	key := deref(sectionOp.OrderKey)

	return []tree.Op{{Kind: tree.KindReorder, Slot: cur.Slot, OldPosition: cur.Position, Position: key}},
		planned{id: cur.Slot, orderKey: key}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}
