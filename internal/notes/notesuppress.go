package notes

import (
	"context"
	"fmt"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

const (
	// SuppressedPredicate is the marker's predicate: the graph's existing
	// "hidden, kept" literal.
	SuppressedPredicate = "suppressed"
	// SuppressedValue is the marker's value.
	SuppressedValue = "true"
)

// SuppressedNotes is the notes the marker hides on scope: one indexed point
// lookup.
func SuppressedNotes(ctx context.Context, dial chaosdial.Dial, scope string) (IDSet, error) {
	ids, err := dial.FindByValue(ctx, scope, SuppressedPredicate, SuppressedValue)
	if err != nil {
		return nil, fmt.Errorf("chaosdial.Dial.FindByValue: %w", err)
	}
	set := make(IDSet, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}

	return set, nil
}

// NoteSuppression is one note's suppress status: would_suppress, suppressed,
// already_suppressed or not_found.
type NoteSuppression struct {
	NodeID string `json:"node_id"`
	Status string `json:"status"`
}

// SuppressTotals is the suppress call's counts.
type SuppressTotals struct {
	Suppressed        int `json:"suppressed"`
	AlreadySuppressed int `json:"already_suppressed"`
	NotFound          int `json:"not_found"`
}

// SuppressNotesResult is the suppress mode's success.
type SuppressNotesResult struct {
	Mode   string            `json:"mode"`
	DryRun bool              `json:"dry_run"`
	Notes  []NoteSuppression `json:"notes"`
	Totals SuppressTotals    `json:"totals"`
	// Tx is the graph transaction the markers landed as (real runs that wrote).
	Tx *int64 `json:"tx,omitempty"`
}

// SuppressInput is the suppress mode's call.
type SuppressInput struct {
	IDs []string
	// DryRun defaults to true when nil.
	DryRun *bool
}

func countSuppression(notes []NoteSuppression, status string) int {
	count := 0
	for _, s := range notes {
		if s.Status == status {
			count++
		}
	}

	return count
}

// SuppressNotes suppresses up to DeleteNoteMax notes. The protection rule is
// purge's, decided for the whole call before anything is written. Every new
// marker lands in one admit, so a call hides all its notes or none. A note that
// already carries the marker is a no-op (already_suppressed). types is what
// counts as a note: a Note unless the verb widened it for its caller (nomos may
// hide a Governance note). A structured miss is a *DeleteNotesError.
func SuppressNotes(
	ctx context.Context,
	dial chaosdial.Dial,
	scope string,
	input SuppressInput,
	types NoteTypeSet,
) (SuppressNotesResult, error) {
	invalid := validateIDs(input.IDs)
	if invalid != nil {
		return SuppressNotesResult{}, invalid
	}
	placed, ok := placedOf(dial)
	if !ok {
		return SuppressNotesResult{}, errUnplaced
	}
	dryRun := input.DryRun == nil || *input.DryRun
	batch := batchOf(input.IDs)

	hidden, err := SuppressedNotes(ctx, dial, scope)
	if err != nil {
		return SuppressNotesResult{}, err
	}
	notes, refused, err := classifySuppression(ctx, placed, input.IDs, batch, types, hidden)
	if err != nil {
		return SuppressNotesResult{}, err
	}
	if len(refused) > 0 {
		return SuppressNotesResult{}, refusedBatch(refused, len(input.IDs))
	}

	txn, err := suppressPending(ctx, dial, scope, notes, dryRun)
	if err != nil {
		return SuppressNotesResult{}, err
	}
	suppressed := countSuppression(notes, suppressed)
	if dryRun {
		suppressed = countSuppression(notes, wouldSuppress)
	}

	return SuppressNotesResult{
		Mode:   "suppress",
		DryRun: dryRun,
		Notes:  notes,
		Totals: SuppressTotals{
			Suppressed:        suppressed,
			AlreadySuppressed: countSuppression(notes, alreadySuppressed),
			NotFound:          countSuppression(notes, notFound),
		},
		Tx: txn,
	}, nil
}

func suppressPending(
	ctx context.Context,
	dial chaosdial.Dial,
	scope string,
	notes []NoteSuppression,
	dryRun bool,
) (*int64, error) {
	var txn *int64
	pending := pendingSuppressions(notes)
	if dryRun || len(pending) == 0 {
		return txn, nil
	}

	return applySuppression(ctx, dial, scope, notes, pending)
}

func classifySuppression(
	ctx context.Context,
	placed placedDial,
	ids []string,
	batch IDSet,
	types NoteTypeSet,
	hidden IDSet,
) ([]NoteSuppression, []DeleteRefusal, error) {
	notes := []NoteSuppression{}
	refused := []DeleteRefusal{}
	for _, ident := range ids {
		checked, refusal, err := checkNote(ctx, placed, ident, batch, types.OrDefault())
		if err != nil {
			return nil, nil, err
		}
		switch {
		case refusal != nil:
			refused = append(refused, *refusal)
		case checked == nil:
			notes = append(notes, NoteSuppression{NodeID: ident, Status: notFound})
		case hidden.Has(ident):
			notes = append(notes, NoteSuppression{NodeID: ident, Status: alreadySuppressed})
		default:
			notes = append(notes, NoteSuppression{NodeID: ident, Status: wouldSuppress})
		}
	}

	return notes, refused, nil
}

func pendingSuppressions(notes []NoteSuppression) []int {
	pending := []int{}
	for i, n := range notes {
		if n.Status == wouldSuppress {
			pending = append(pending, i)
		}
	}

	return pending
}

// applySuppression admits one marker per pending note and flips each to
// suppressed.
func applySuppression(
	ctx context.Context,
	dial chaosdial.Dial,
	scope string,
	notes []NoteSuppression,
	pending []int,
) (*int64, error) {
	ops := make([]chaosdial.Op, 0, len(pending))
	for _, i := range pending {
		ops = append(ops, chaosdial.OpAdd(notes[i].NodeID, SuppressedPredicate, chaosdial.Literal(SuppressedValue)))
	}
	res, err := dial.Admit(ctx, ops, scope, nil)
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}
	if !res.Admitted {
		return nil, &DeleteNotesError{
			Code:       admitRefused,
			Detail:     "the gate refused the suppression; nothing was written",
			Violations: res.Violations,
		}
	}
	for _, i := range pending {
		notes[i].Status = suppressed
	}

	return res.Tx, nil
}

// NoteRestore is one note's restore status: restored, not_suppressed or
// not_found.
type NoteRestore struct {
	NodeID string `json:"node_id"`
	Status string `json:"status"`
}

// RestoreTotals is the restore call's counts.
type RestoreTotals struct {
	Restored      int `json:"restored"`
	NotSuppressed int `json:"not_suppressed"`
	NotFound      int `json:"not_found"`
}

// RestoreNotesResult is restore_note's success.
type RestoreNotesResult struct {
	Notes  []NoteRestore `json:"notes"`
	Totals RestoreTotals `json:"totals"`
	Tx     *int64        `json:"tx,omitempty"`
}

func classifyRestore(
	ctx context.Context,
	placed placedDial,
	ids []string,
	types NoteTypeSet,
	hidden IDSet,
	home string,
) ([]NoteRestore, []chaosdial.Op, []DeleteRefusal, error) {
	notes := []NoteRestore{}
	refused := []DeleteRefusal{}
	ops := []chaosdial.Op{}
	for _, ident := range ids {
		all, err := placed.PlacedEdges(ctx, ident)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("chaosdial.PlacedReader.PlacedEdges: %w", err)
		}
		out := semantic(all)
		if len(out) == 0 {
			notes = append(notes, NoteRestore{NodeID: ident, Status: notFound})

			continue
		}
		refusal, refusedHere, err := guard(ctx, placed, ident, out, all, types.OrDefault())
		if err != nil {
			return nil, nil, nil, err
		}
		if refusedHere {
			refused = append(refused, refusal)

			continue
		}
		if !hidden.Has(ident) {
			notes = append(notes, NoteRestore{NodeID: ident, Status: "not_suppressed"})

			continue
		}
		ops = append(ops, chaosdial.OpRemove(ident, SuppressedPredicate, chaosdial.Literal(SuppressedValue), home))
		notes = append(notes, NoteRestore{NodeID: ident, Status: restored})
	}

	return notes, ops, refused, nil
}

// RestoreNotes restores up to DeleteNoteMax suppressed notes: it retracts the
// marker, and only the marker, pinned to the notes scope it was asserted in. A
// note never suppressed is not_suppressed; an id with no current facts (never a
// note, or purged) is not_found: a purge is not undone here. A non-Note or a
// protected note refuses the call, writing nothing. One admit for the whole
// call. A structured miss is a *DeleteNotesError.
func RestoreNotes(
	ctx context.Context,
	dial chaosdial.Dial,
	scope string,
	ids []string,
	types NoteTypeSet,
) (RestoreNotesResult, error) {
	invalid := validateIDs(ids)
	if invalid != nil {
		return RestoreNotesResult{}, invalid
	}
	placed, ok := placedOf(dial)
	if !ok {
		return RestoreNotesResult{}, errUnplaced
	}

	home := chaosdial.GraphToken(scope)
	hidden, err := SuppressedNotes(ctx, dial, scope)
	if err != nil {
		return RestoreNotesResult{}, err
	}
	notes, ops, refused, err := classifyRestore(ctx, placed, ids, types, hidden, home)
	if err != nil {
		return RestoreNotesResult{}, err
	}
	if len(refused) > 0 {
		return RestoreNotesResult{}, refusedBatch(refused, len(ids))
	}
	txID, err := admitRestore(ctx, dial, scope, ops)
	if err != nil {
		return RestoreNotesResult{}, err
	}
	count := func(status string) int {
		count := 0
		for _, r := range notes {
			if r.Status == status {
				count++
			}
		}

		return count
	}

	return RestoreNotesResult{
		Notes:  notes,
		Totals: RestoreTotals{Restored: count(restored), NotSuppressed: count("not_suppressed"), NotFound: count(notFound)},
		Tx:     txID,
	}, nil
}

func admitRestore(ctx context.Context, dial chaosdial.Dial, scope string, ops []chaosdial.Op) (*int64, error) {
	var txID *int64
	if len(ops) == 0 {
		return txID, nil
	}
	res, err := dial.Admit(ctx, ops, scope, nil)
	if err != nil {
		return txID, fmt.Errorf("%w", err)
	}
	if !res.Admitted {
		return txID, &DeleteNotesError{
			Code:       admitRefused,
			Detail:     "the gate refused the restore; nothing was written",
			Violations: res.Violations,
		}
	}

	return res.Tx, nil
}

// Visible is items without the suppressed ids, keeping its order.
func Visible[T any](items []T, hidden IDSet, idOf func(T) string) []T {
	out := make([]T, 0, len(items))
	for _, item := range items {
		if !hidden.Has(idOf(item)) {
			out = append(out, item)
		}
	}

	return out
}
