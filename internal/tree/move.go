package tree

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/ordkey"
)

// The anchors a move lands at besides a named slot.
const (
	MoveEnd   = "end"
	MoveStart = "start"
)

// MoveArgs is a move of slots between two containers.
type MoveArgs struct {
	From, To string
	Slots    []string
	// Position is MoveEnd (the default when empty), MoveStart or a 64-hex slot
	// of the destination to land after.
	Position string
}

// Moved is one moved slot in its new order, with the key it now holds.
type Moved struct {
	Slot     string `json:"slot"`
	Position string `json:"position"`
}

// MoveResult is a landed move.
type MoveResult struct {
	// Tx is the graph transaction the batch landed as, nil when the gate
	// answered none.
	Tx *int64 `json:"tx,omitempty"`
	// Moved is the moved slots in their new order.
	Moved []Moved `json:"moved"`
}

func heldNodes(tokens []string) []chaosdial.Held {
	out := make([]chaosdial.Held, 0, len(tokens))
	for _, t := range tokens {
		out = append(out, chaosdial.HeldNode(t))
	}

	return out
}

func slotTokens(slots []Slot) []string {
	out := make([]string, 0, len(slots))
	for _, s := range slots {
		out = append(out, s.Slot)
	}

	return out
}

// assertSameTenant verifies the member edges live in the tenant's own graph,
// where the dial can say; a membership homed elsewhere is cross-tenant.
func assertSameTenant(
	ctx context.Context,
	dial chaosdial.Dial,
	container, scope string,
	members []string,
	label string,
) error {
	placed, ok := chaosdial.AsPlaced(dial)
	if !ok {
		return nil
	}
	edges, err := placed.PlacedEdges(ctx, container)
	if err != nil {
		return fmt.Errorf("chaosdial.PlacedReader.PlacedEdges: %w", err)
	}
	home := []string{chaosdial.ScopeHash(scope), chaosdial.GraphToken(scope)}
	for _, placedEdge := range edges {
		if placedEdge.Predicate != PredMember || !slices.Contains(members, placedEdge.Value) {
			continue
		}
		if placedEdge.Graph != "" && !slices.Contains(home, placedEdge.Graph) {
			return moveErr(CodeNotFound,
				"move_blocks: %s %s holds %s in another tenant's graph (not %s); cross-tenant moves are refused",
				label, container, placedEdge.Value, scope)
		}
	}

	return nil
}

// MoveBlocks moves slots from one container to another in one admit, keeping
// each slot's token, blob and facts, and lands them at args.Position among the
// destination's keys. When no key fits, the destination is re-laid in the same
// admit. The batch is guarded by what was read, so a concurrent change refuses
// as a conflict. The author rides ctx.
func MoveBlocks(ctx context.Context, facet *Facet, args MoveArgs, tenant string) (MoveResult, error) {
	tenant = tenantOrDefault(tenant)
	from, target, slots := args.From, args.To, args.Slots
	where := args.Position
	if where == "" {
		where = MoveEnd
	}
	scope := facet.scopeOf(tenant)
	if len(slots) == 0 {
		return MoveResult{}, moveErr(CodeBadArgs, "move_blocks: slots is empty")
	}
	if len(slotsSet(slots)) != len(slots) {
		return MoveResult{}, moveErr(CodeBadArgs, "move_blocks: slots repeats a slot")
	}
	if from == target {
		return MoveResult{}, moveErr(CodeBadArgs, "move_blocks: from and to are the same container (use reorder)")
	}
	if where != MoveEnd && where != MoveStart && !hex64Re.MatchString(where) {
		return MoveResult{}, moveErr(CodeBadArgs, `move_blocks: position is "end", "start" or a 64-hex slot to land after`)
	}

	source, err := ReadTree(ctx, facet.Dial, from, false)
	if err != nil {
		return MoveResult{}, err
	}
	dest, err := ReadTree(ctx, facet.Dial, target, false)
	if err != nil {
		return MoveResult{}, err
	}
	sourceTokens, destTokens := slotTokens(source), slotTokens(dest)
	missing := []string{}
	for _, s := range slots {
		if !slices.Contains(sourceTokens, s) {
			missing = append(missing, s)
		}
	}
	if len(missing) > 0 {
		return MoveResult{}, moveErr(
			CodeNotFound,
			"move_blocks: %s is not a member of %s; nothing was moved",
			strings.Join(missing, ", "),
			from,
		)
	}
	if slices.ContainsFunc(slots, func(s string) bool { return slices.Contains(destTokens, s) }) {
		return MoveResult{}, moveErr(CodeBadArgs, "move_blocks: a named slot is already a member of %s", target)
	}
	err = assertSameTenant(ctx, facet.Dial, from, scope, sourceTokens, "source")
	if err != nil {
		return MoveResult{}, err
	}
	err = assertSameTenant(ctx, facet.Dial, target, scope, destTokens, "destination")
	if err != nil {
		return MoveResult{}, err
	}

	picked := []Slot{}
	for _, s := range source {
		if slices.Contains(slots, s.Slot) {
			picked = append(picked, s)
		}
	}

	var low, high *string
	insertAt := len(dest)
	switch where {
	case MoveEnd:
		if len(dest) > 0 {
			low = &dest[len(dest)-1].Position
		}
	case MoveStart:
		insertAt = 0
		if len(dest) > 0 {
			high = &dest[0].Position
		}
	default:
		idx := slices.Index(destTokens, where)
		if idx < 0 {
			return MoveResult{}, moveErr(CodeNotFound, "move_blocks: %s is not a member of %s", where, target)
		}
		insertAt = idx + 1
		low = &dest[idx].Position
		if idx+1 < len(dest) {
			high = &dest[idx+1].Position
		}
	}
	if low != nil && high != nil && *low >= *high {
		return MoveResult{}, moveErr(
			CodeBadArgs,
			"move_blocks: %s has no room between positions %s and %s",
			target,
			*low,
			*high,
		)
	}

	moved := []Moved{}
	type rekey struct{ slot, from, to string }
	rebalanced := []rekey{}
	if run, ok := ordkey.MintRun(low, high, len(picked)); ok {
		for i, s := range picked {
			moved = append(moved, Moved{Slot: s.Slot, Position: run[i]})
		}
	} else {
		keys := ordkey.Sequence(len(dest) + len(picked))
		type placed struct {
			slot   string
			moving bool
		}
		order := []placed{}
		for _, d := range dest[:insertAt] {
			order = append(order, placed{slot: d.Slot})
		}
		for _, s := range picked {
			order = append(order, placed{slot: s.Slot, moving: true})
		}
		for _, d := range dest[insertAt:] {
			order = append(order, placed{slot: d.Slot})
		}
		for idx, placed := range order {
			if placed.moving {
				moved = append(moved, Moved{Slot: placed.slot, Position: keys[idx]})

				continue
			}
			held := dest[slices.Index(destTokens, placed.slot)].Position
			if held != keys[idx] {
				rebalanced = append(rebalanced, rekey{slot: placed.slot, from: held, to: keys[idx]})
			}
		}
	}

	batch := []chaosdial.Op{}
	for i, s := range picked {
		batch = append(batch, MoveOps(s.Slot, from, target)...)
		batch = append(batch, RepositionOps(s.Slot, s.Position, moved[i].Position)...)
	}
	for _, r := range rebalanced {
		batch = append(batch, RepositionOps(r.slot, r.from, r.to)...)
	}
	expects := []chaosdial.Expect{}
	for _, r := range rebalanced {
		expects = append(
			expects,
			chaosdial.Expect{S: r.slot, Predicate: PredPosition, Held: []chaosdial.Held{chaosdial.HeldLiteral(r.from)}},
		)
	}
	expects = append(expects, chaosdial.Expect{S: from, Predicate: PredMember, Held: heldNodes(sourceTokens)})
	for _, s := range picked {
		expects = append(
			expects,
			chaosdial.Expect{S: s.Slot, Predicate: PredPosition, Held: []chaosdial.Held{chaosdial.HeldLiteral(s.Position)}},
		)
	}
	if len(dest) > 0 {
		expects = append(expects, chaosdial.Expect{S: target, Predicate: PredMember, Held: heldNodes(destTokens)})
	}

	res, err := facet.Dial.Admit(ctx, batch, scope, expects)
	if chaosdial.IsConflict(err) {
		return MoveResult{}, &chaosdial.Error{
			Code: chaosdial.CodeConflict,
			Msg: "move_blocks: conflict — the source, the destination or a moved " +
				"slot changed after it was read; re-read both containers and " +
				"retry. Nothing was moved. [" + err.Error() + "]",
			Violations: []any{},
		}
	}
	if err != nil {
		return MoveResult{}, fmt.Errorf("%w", err)
	}
	if !res.Admitted {
		return MoveResult{}, &chaosdial.Error{
			Code: chaosdial.CodeAdmitRefused, Msg: "move_blocks: the gate refused the batch; nothing " +
				"moved", Violations: res.Violations,
		}
	}

	return MoveResult{Moved: moved, Tx: res.Tx}, nil
}

func slotsSet(slots []string) map[string]struct{} {
	set := make(map[string]struct{}, len(slots))
	for _, s := range slots {
		set[s] = struct{}{}
	}

	return set
}
