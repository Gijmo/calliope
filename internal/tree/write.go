package tree

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func opKinds() []string {
	return []string{KindAdd, KindUpdate, KindReorder, KindRemove}
}

// survivor is an op that survived netting and rides the batch.
type survivor struct {
	index  int
	op     Op
	blobID string
	// factsOnly marks an update whose text is unchanged but which carries
	// facts: only the facts ride the batch.
	factsOnly bool
	facts     []SlotFact
}

// WriteContainer executes one save. Phase one mints every add and update blob,
// idempotently, and drops updates whose content is already the slot's content.
// Phase two composes the survivors into one admit batch at the tenant's scope.
// A refused batch answers a *chaosdial.Error carrying the gate's violations
// verbatim, and any blobs minted in phase one stay behind as orphans for the
// census. The author of the write rides ctx.
func WriteContainer(ctx context.Context, facet *Facet, container string, ops []Op, tenant string) (WriteResult, error) {
	tenant = tenantOrDefault(tenant)
	routing, err := PlanRouting(ctx, facet, container, ops, tenant)
	if err != nil {
		return WriteResult{}, err
	}
	scope := facet.scopeOf(routing.Tenant)
	blobIDs := map[int]string{}

	checked, err := checkWriteOps(ops)
	if err != nil {
		return WriteResult{}, err
	}
	surviving, err := surviveWriteOps(ctx, facet, ops, routing, checked, blobIDs)
	if err != nil {
		return WriteResult{}, err
	}
	if len(surviving) == 0 {
		return noopResult(blobIDs), nil
	}

	batch, expects, addSlots, err := composeBatch(ctx, facet, container, routing, surviving)
	if err != nil {
		return WriteResult{}, err
	}
	if len(batch) == 0 {
		return noopResult(blobIDs), nil
	}

	res, err := admitBatch(ctx, facet, batch, scope, expects)
	if err != nil {
		return WriteResult{}, err
	}

	return writeOutcome(ctx, facet, ops, routing, surviving, addSlots, blobIDs, res)
}

func composeBatch(
	ctx context.Context,
	facet *Facet,
	container string,
	routing *Routing,
	surviving []survivor,
) ([]chaosdial.Op, []chaosdial.Expect, []int, error) {
	batch := []chaosdial.Op{}
	expects := []chaosdial.Expect{}
	addSlots := []int{}
	for _, survivor := range surviving {
		ops, exps, isAdd, err := composeOp(ctx, facet, container, routing, survivor)
		if err != nil {
			return nil, nil, nil, err
		}
		batch = append(batch, ops...)
		expects = append(expects, exps...)
		if isAdd {
			addSlots = append(addSlots, survivor.index)
		}
	}

	return batch, expects, addSlots, nil
}

func admitBatch(
	ctx context.Context,
	facet *Facet,
	batch []chaosdial.Op,
	scope string,
	expects []chaosdial.Expect,
) (chaosdial.AdmitResult, error) {
	res, err := facet.Dial.Admit(ctx, batch, scope, expects)
	if chaosdial.IsConflict(err) {
		return chaosdial.AdmitResult{}, conflictError(err, expects)
	}
	if err != nil {
		return chaosdial.AdmitResult{}, fmt.Errorf("%w", err)
	}
	if !res.Admitted {
		return chaosdial.AdmitResult{}, &chaosdial.Error{
			Code: chaosdial.CodeAdmitRefused,
			Msg: "write_container: the gate refused the batch (minted blobs remain as " +
				"orphans for the census; no tree change landed)",
			Violations: res.Violations,
		}
	}

	return res, nil
}

func checkWriteOps(ops []Op) (map[int][]SlotFact, error) {
	checked := map[int][]SlotFact{}
	for index, operation := range ops {
		if !slices.Contains(opKinds(), operation.Kind) {
			return nil, placementErr(
				CodeBadArgs,
				"write_container: ops[%d]: unknown op %s",
				index,
				jsString(operation.Kind),
			)
		}
		if operation.Kind == KindAdd && operation.Ref != nil {
			continue
		}
		if (operation.Kind == KindAdd || operation.Kind == KindUpdate) && operation.Facts != nil {
			facts, factsErr := ValidateSlotFacts(operation.Facts, operation.Text, operation.Kind)
			if factsErr != nil {
				return nil, factsErr
			}
			checked[index] = facts
		}
	}

	return checked, nil
}

func surviveWriteOps(
	ctx context.Context,
	facet *Facet,
	ops []Op,
	routing *Routing,
	checked map[int][]SlotFact,
	blobIDs map[int]string,
) ([]survivor, error) {
	surviving := []survivor{}
	for index, operation := range ops {
		if place, ok := routing.Places[index]; ok {
			blobIDs[index] = place.BlobID
			surviving = append(surviving, survivor{index: index, op: operation, blobID: place.BlobID})

			continue
		}
		switch operation.Kind {
		case KindAdd:
			blobID, mintErr := facet.Blobs.Mint(ctx, operation.Text)
			if mintErr != nil {
				return nil, fmt.Errorf("blobs.ProseStore.Mint: %w", mintErr)
			}
			blobIDs[index] = blobID
			surviving = append(surviving, survivor{index: index, op: operation, blobID: blobID, facts: checked[index]})
		case KindUpdate:
			blobID, mintErr := facet.Blobs.Mint(ctx, operation.Text)
			if mintErr != nil {
				return nil, fmt.Errorf("blobs.ProseStore.Mint: %w", mintErr)
			}
			blobIDs[index] = blobID
			facts := checked[index]
			if blobID == operation.OldBlobID {
				if len(facts) > 0 {
					surviving = append(surviving, survivor{index: index, op: operation, blobID: blobID, factsOnly: true, facts: facts})
				}

				continue
			}
			surviving = append(surviving, survivor{index: index, op: operation, blobID: blobID, facts: facts})
		default:
			surviving = append(surviving, survivor{index: index, op: operation})
		}
	}

	return surviving, nil
}

func writeOutcome(
	ctx context.Context,
	facet *Facet,
	ops []Op,
	routing *Routing,
	surviving []survivor,
	addSlots []int,
	blobIDs map[int]string,
	res chaosdial.AdmitResult,
) (WriteResult, error) {
	minted := mintedSlots(addSlots, res.Minted)
	removedOrigins := removedOriginsOf(ops, routing)
	out := WriteResult{Applied: []int{}, Minted: minted, BlobIDs: blobIDs, Tx: res.Tx}
	for _, s := range surviving {
		out.Applied = append(out.Applied, s.index)
	}
	if len(routing.Routed) > 0 {
		out.Routed = routing.Routed
	}
	if len(removedOrigins) > 0 {
		orphaned, err := OrphanedPlacements(ctx, facet.Dial, removedOrigins)
		if err != nil {
			return WriteResult{}, err
		}
		if len(orphaned) > 0 {
			out.Orphaned = orphaned
		}
	}

	return out, nil
}

func mintedSlots(addSlots []int, mintedIDs []string) map[int]string {
	minted := map[int]string{}
	for ord, index := range addSlots {
		if ord < len(mintedIDs) {
			minted[index] = mintedIDs[ord]
		}
	}

	return minted
}

func removedOriginsOf(ops []Op, routing *Routing) []string {
	removed := []string{}
	for i, operation := range ops {
		if _, unplaced := routing.Unplaces[i]; operation.Kind == KindRemove && !unplaced {
			removed = append(removed, operation.Slot)
		}
	}

	return removed
}

func noopResult(blobIDs map[int]string) WriteResult {
	return WriteResult{Noop: true, Applied: []int{}, Minted: map[int]string{}, BlobIDs: blobIDs}
}

func expectRef(slot, origin string) chaosdial.Expect {
	return chaosdial.Expect{S: slot, Predicate: PredRef, Held: []chaosdial.Held{chaosdial.HeldNode(origin)}}
}

// placedOrPlain is a slot's edges with the graph each is held in, falling back
// to the plain edges, which carry none, on a dial that cannot say.
func placedOrPlain(ctx context.Context, dial chaosdial.Dial, slot string) ([]chaosdial.PlacedEdge, error) {
	if placed, ok := chaosdial.AsPlaced(dial); ok {
		edges, err := placed.PlacedEdges(ctx, slot)
		if err != nil {
			return nil, fmt.Errorf("placed edges: %w", err)
		}

		return edges, nil
	}
	edges, err := dial.Edges(ctx, slot)
	out := make([]chaosdial.PlacedEdge, 0, len(edges))
	for _, e := range edges {
		out = append(
			out,
			chaosdial.PlacedEdge{Subject: slot, Predicate: e.Predicate, Value: e.Value, IsNode: e.IsNode, Domain: e.Domain},
		)
	}

	if err != nil {
		return out, fmt.Errorf("chaosdial.Dial.Edges: %w", err)
	}

	return out, nil
}

// composeOp is the admit ops and expectations of one surviving op; isAdd marks
// an op that mints a slot.
func composeOp(
	ctx context.Context,
	facet *Facet,
	container string,
	routing *Routing,
	text survivor,
) ([]chaosdial.Op, []chaosdial.Expect, bool, error) {
	var expects []chaosdial.Expect
	dial, opn := facet.Dial, text.op
	if place, ok := routing.Places[text.index]; ok {
		label := "b:" + opn.Position
		expects = []chaosdial.Expect{chaosdial.ExpectHeldBlob(place.Origin, PredContent, place.BlobID)}

		return BirthOps(container, label, opn.Position, RefFact(place.Origin)), expects, true, nil
	}
	switch opn.Kind {
	case KindAdd:
		label := "b:" + opn.Position

		return BirthOps(
			container,
			label,
			opn.Position,
			ContentFact(text.blobID),
			SlotFactOps(label, text.facts)...,
		), nil, true, nil
	case KindUpdate:
		updated, updateExpects, err := composeUpdate(ctx, facet, routing, text)

		return updated, updateExpects, false, err
	case KindReorder:
		if opn.Guard {
			expects = []chaosdial.Expect{
				{S: opn.Slot, Predicate: PredPosition, Held: []chaosdial.Held{chaosdial.HeldLiteral(opn.OldPosition)}},
			}
		}

		return RepositionOps(opn.Slot, opn.OldPosition, opn.Position), expects, false, nil
	}
	if origin, ok := routing.Unplaces[text.index]; ok {
		expects = []chaosdial.Expect{expectRef(opn.Slot, origin)}
		if opn.BlobID != "" {
			expects = append(expects, chaosdial.ExpectHeldBlob(origin, PredContent, opn.BlobID))
		}
		held, err := HeldGraphs(ctx, dial, opn.Slot, container, opn.Position, RefFact(origin))

		return RemoveOps(opn.Slot, container, opn.Position, RefFact(origin), held), expects, false, err
	}
	expects = []chaosdial.Expect{chaosdial.ExpectHeldBlob(opn.Slot, PredContent, opn.BlobID)}
	held, err := HeldGraphs(ctx, dial, opn.Slot, container, opn.Position, ContentFact(opn.BlobID))

	return RemoveOps(opn.Slot, container, opn.Position, ContentFact(opn.BlobID), held), expects, false, err
}

// composeUpdate is the ops and expectations of an update: the repoint, the
// replaced contentHash and turn window, and the carried facts.
func composeUpdate(
	ctx context.Context,
	facet *Facet,
	routing *Routing,
	text survivor,
) ([]chaosdial.Op, []chaosdial.Expect, error) {
	dial, operation := facet.Dial, text.op
	ops := []chaosdial.Op{}
	expects := []chaosdial.Expect{}
	target := operation.Slot
	if origin, ok := routing.Routed[text.index]; ok {
		target = origin
		expects = append(expects, expectRef(operation.Slot, origin))
	}
	if !text.factsOnly {
		expects = append(expects, chaosdial.ExpectHeldBlob(target, PredContent, operation.OldBlobID))
		heldIn, err := ContentHeldGraphs(ctx, dial, target, operation.OldBlobID)
		if err != nil {
			return nil, nil, err
		}
		ops = append(ops, RepointOps(target, operation.OldBlobID, text.blobID, heldIn)...)
	}
	factOps, carried, err := carryContentHash(ctx, dial, target, text)
	if err != nil {
		return nil, nil, err
	}
	ops = append(ops, factOps...)
	if slices.ContainsFunc(carried, func(f SlotFact) bool { return f.Predicate == spanfrom || f.Predicate == spanto }) {
		edges, err := dial.Edges(ctx, target)
		if err != nil {
			return nil, nil, fmt.Errorf("chaosdial.Dial.Edges: %w", err)
		}
		ops = append(ops, RetractSpanOps(target, edges, carried)...)
		same := HeldSpanFacts(edges, carried)
		carried = slices.DeleteFunc(carried, func(f SlotFact) bool {
			return slices.ContainsFunc(same, func(h SlotFact) bool {
				return h.Predicate == f.Predicate &&
					literalOf(h) == literalOf(f)
			})
		})
	}

	return append(ops, SlotFactOps(target, carried)...), expects, nil
}

func carryContentHash(
	ctx context.Context,
	dial chaosdial.Dial,
	target string,
	text survivor,
) ([]chaosdial.Op, []SlotFact, error) {
	ops := []chaosdial.Op{}
	sent := slices.ContainsFunc(text.facts, func(f SlotFact) bool { return f.Predicate == contenthash })
	carried := slices.Clone(text.facts)
	heldHash := false
	if sent || !text.factsOnly {
		edges, err := placedOrPlain(ctx, dial, target)
		if err != nil {
			return nil, nil, err
		}
		old := RetractContentHashOps(target, edges)
		heldHash = len(old) > 0
		if sent || heldHash {
			ops = append(ops, old...)
		}
	}
	if !sent && heldHash {
		carried = append(carried, LiteralFact(contenthash, TextHash(text.op.Text)))
	}

	return ops, carried, nil
}

var expectIndexRe = regexp.MustCompile(`expect\[(\d+)\]`)

// conflictError is a failed expectation said in calliope's words and naming the
// slot. The store's detail leads expect[i] s=slot ...; the index picks the
// slot, and an unreadable detail names every slot the batch was conditional on
// rather than none.
func conflictError(err error, expects []chaosdial.Expect) error {
	slots := []string{}
	for _, x := range expects {
		if !slices.Contains(slots, x.S) {
			slots = append(slots, x.S)
		}
	}
	if m := expectIndexRe.FindStringSubmatch(err.Error()); m != nil {
		i, convErr := strconv.Atoi(m[1])
		if convErr == nil && i < len(expects) {
			slots = []string{expects[i].S}
		}
	}

	return &chaosdial.Error{
		Code: chaosdial.CodeConflict,
		Msg: fmt.Sprintf("write_container: conflict — slot %s no longer holds "+
			"the content the update was based on (another writer changed it "+
			"after old_blob_id was read); re-read the container and retry. "+
			"Nothing was written (blobs minted for this save remain as orphans "+
			"for the census). [%s]", strings.Join(slots, ", "), err.Error()),
		Violations: []any{},
	}
}
