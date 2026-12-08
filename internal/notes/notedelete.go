package notes

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/tree"
)

// DeleteNoteMax is the largest batch one call takes.
const DeleteNoteMax = 100

// SystemPredicates are the edges chaos writes itself: never retracted, never
// evidence of a note.
func SystemPredicates() IDSet {
	return IDSet{ownedby: {}, "hasKind": {}}
}

// DeletableOwners are the owner anchors whose notes this verb may delete:
// calliope's own mints carry no owner claim (chaos derives unclaimed). Any other
// owner is a star that claimed the note, and the note is that star's to delete.
func DeletableOwners() IDSet {
	return IDSet{"unclaimed": {}, "calliope": {}}
}

// NoteTypeSet is the hasType values that count as a note, in the order a
// refusal names them.
type NoteTypeSet []string

// NoteTypes is the types every caller may delete: a Note, and nothing else.
func NoteTypes() NoteTypeSet {
	return NoteTypeSet{NoteKind}
}

// OrDefault is t, or NoteTypes when t is nil.
func (t NoteTypeSet) OrDefault() NoteTypeSet {
	if t == nil {
		return NoteTypes()
	}

	return t
}

// DeleteNotesInput is delete_note's call.
type DeleteNotesInput struct {
	IDs []string
	// DryRun defaults to true when nil: report what would go and write nothing.
	DryRun *bool
	// Placements "orphan" purges a note holding an origin that slots outside the
	// call still place, leaving those placements dangling (ref kept); absent,
	// the note is refused has_placements.
	Placements string
}

// NoteDeletion is one note's plan, and after a real run its outcome.
type NoteDeletion struct {
	NodeID string `json:"node_id"`
	// Status is would_delete, deleted or not_found.
	Status string `json:"status"`
	// EdgesOut is the outbound facts retracted, by predicate.
	EdgesOut map[string]int `json:"edges_out"`
	// EdgesIn is the inbound facts retracted, by predicate.
	EdgesIn map[string]int `json:"edges_in"`
	// Blocks is the block slots whose facts are retracted.
	Blocks int `json:"blocks"`
	// SharedBlocks is the slots another container also holds: only the
	// membership goes.
	SharedBlocks int `json:"shared_blocks"`
	// Blobs is the blob ids the note's blocks referenced. None is deleted.
	Blobs []string `json:"blobs"`
	// Tags is the tag-mirror rows removed.
	Tags []string `json:"tags"`
	// Orphaned is the placements outside the call left dangling: planned on a
	// dry run; on a real run, what the post-commit detector found.
	Orphaned []tree.OrphanedPlacement `json:"orphaned,omitempty"`
	// Tx is the graph transaction the retraction landed as (real runs).
	Tx *int64 `json:"tx,omitempty"`
}

// DeleteRefusal is why one id may not be touched.
type DeleteRefusal struct {
	NodeID string `json:"node_id"`
	// Code is not_a_note, protected, has_children or has_placements.
	Code   string `json:"code"`
	Detail string `json:"detail"`
}

// DeleteTotals is the call's totals.
type DeleteTotals struct {
	Deleted         int            `json:"deleted"`
	NotFound        int            `json:"not_found"`
	EdgesOut        map[string]int `json:"edges_out"`
	EdgesIn         map[string]int `json:"edges_in"`
	Blocks          int            `json:"blocks"`
	SharedBlocks    int            `json:"shared_blocks"`
	BlobsReferenced int            `json:"blobs_referenced"`
	BlobsDeleted    int            `json:"blobs_deleted"`
	TagRows         int            `json:"tag_rows"`
}

// DeleteNotesResult is delete_note's success.
type DeleteNotesResult struct {
	DryRun bool           `json:"dry_run"`
	Notes  []NoteDeletion `json:"notes"`
	Totals DeleteTotals   `json:"totals"`
}

// DeleteNotesError is delete_note's, delete_note suppress's and restore_note's
// structured miss.
type DeleteNotesError struct {
	// Code is bad_args, unsupported, batch_refused or admit_refused.
	Code       string          `json:"code"`
	Detail     string          `json:"detail"`
	Refused    []DeleteRefusal `json:"refused,omitempty"`
	Violations []any           `json:"violations,omitempty"`
	// Notes, on admit_refused, is the notes that landed before the refusal.
	Notes []NoteDeletion `json:"notes,omitempty"`
}

func (e *DeleteNotesError) Error() string { return e.Code + ": " + e.Detail }

var errUnplaced = &DeleteNotesError{Code: "unsupported", Detail: "this backend's dial cannot read placed edges"}

// placedDial is a dial that also reads placed edges and referrers.
type placedDial struct {
	chaosdial.Dial
	chaosdial.PlacedReader
}

func placedOf(dial chaosdial.Dial) (placedDial, bool) {
	p, ok := chaosdial.AsPlaced(dial)

	return placedDial{Dial: dial, PlacedReader: p}, ok
}

type plan struct {
	deletion NoteDeletion
	ops      []chaosdial.Op
	// origins is the note's own block slots (the origins the detector re-reads).
	origins []string
}

func targetsOf(placedEdge chaosdial.PlacedEdge) []chaosdial.Target {
	switch {
	case placedEdge.Domain == chaosdial.DomainBlob:
		return []chaosdial.Target{chaosdial.Blob(placedEdge.Value)}
	case placedEdge.IsNode:
		return []chaosdial.Target{chaosdial.Node(placedEdge.Value)}
	}

	return chaosdial.RetractTargets(placedEdge.Predicate, placedEdge.Value)
}

func semantic(edges []chaosdial.PlacedEdge) []chaosdial.PlacedEdge {
	out := []chaosdial.PlacedEdge{}
	for _, e := range edges {
		if !SystemPredicates().Has(e.Predicate) {
			out = append(out, e)
		}
	}

	return out
}

// guard is why out (a node's semantic outbound facts) may not be deleted; the
// bool is false when nothing forbids it.
func guard(
	ctx context.Context,
	dial placedDial,
	ident string,
	out, all []chaosdial.PlacedEdge,
	types NoteTypeSet,
) (DeleteRefusal, bool, error) {
	if !slices.ContainsFunc(out, func(e chaosdial.PlacedEdge) bool {
		return e.Predicate == hastype && !e.IsNode && slices.Contains(types, e.Value)
	}) {
		return DeleteRefusal{NodeID: ident, Code: notANote, Detail: fmt.Sprintf(
			"%s carries no hasType=%s edge",
			ident,
			strings.Join(types, "|"),
		)}, true, nil
	}
	if slices.ContainsFunc(out, func(e chaosdial.PlacedEdge) bool {
		return e.Predicate == "isArchived" && !e.IsNode && e.Value == "true"
	}) {
		return DeleteRefusal{
			NodeID: ident,
			Code:   protected,
			Detail: ident + " is in the frozen archive (isArchived=true)",
		}, true, nil
	}

	return guardOwners(ctx, dial, ident, all)
}

func guardOwners(
	ctx context.Context,
	dial placedDial,
	ident string,
	all []chaosdial.PlacedEdge,
) (DeleteRefusal, bool, error) {
	owners := []string{}
	for _, e := range all {
		if e.Predicate == ownedby && e.IsNode {
			owners = append(owners, e.Value)
		}
	}
	if len(owners) == 0 {
		return DeleteRefusal{}, false, nil
	}
	labels, err := dial.ResolveNodes(ctx, owners)
	if err != nil {
		return DeleteRefusal{}, false, fmt.Errorf("chaosdial.Dial.ResolveNodes: %w", err)
	}
	for _, owner := range owners {
		label, known := labels[owner]
		label = strings.ToLower(strings.TrimSpace(label))
		if known && !DeletableOwners().Has(label) {
			return DeleteRefusal{NodeID: ident, Code: protected, Detail: fmt.Sprintf(
				"%s is owned by %s, not calliope",
				ident,
				label,
			)}, true, nil
		}
	}

	return DeleteRefusal{}, false, nil
}

// checked is a note that passed the protection rule: its current semantic facts.
type checked struct {
	// out is the outbound semantic facts.
	out []chaosdial.PlacedEdge
	// inbound is the inbound semantic facts.
	inbound []chaosdial.PlacedEdge
}

// checkNote is the protection rule shared by every mode of delete_note (purge
// and suppress): read one id and decide, before anything is written, whether
// this call may touch it. A nil answer with a nil refusal is not_found (no
// current semantic fact). types widens what counts as a note (suppress, for
// nomos: Governance); purge never passes it. A refusal is a non-Note, a
// protected note (archived, or claimed by another star), or the parent of a
// note outside batch.
func checkNote(
	ctx context.Context,
	dial placedDial,
	ident string,
	batch IDSet,
	types NoteTypeSet,
) (*checked, *DeleteRefusal, error) {
	all, err := dial.PlacedEdges(ctx, ident)
	if err != nil {
		return nil, nil, fmt.Errorf("chaosdial.PlacedReader.PlacedEdges: %w", err)
	}
	out := semantic(all)
	if len(out) == 0 {
		return nil, nil, nil
	}
	refusal, refused, err := guard(ctx, dial, ident, out, all, types)
	if err != nil {
		return nil, nil, err
	}
	if refused {
		return nil, &refusal, nil
	}
	referrers, err := dial.Referrers(ctx, ident)
	if err != nil {
		return nil, nil, fmt.Errorf("chaosdial.PlacedReader.Referrers: %w", err)
	}
	inbound := semantic(referrers)
	strays := []string{}
	for _, e := range inbound {
		if e.Predicate == parent2 && !batch.Has(e.Subject) {
			strays = append(strays, e.Subject)
		}
	}
	if len(strays) > 0 {
		return nil, &DeleteRefusal{
			NodeID: ident,
			Code:   "has_children",
			Detail: fmt.Sprintf(
				"%s is the parent of %d note(s) outside this call (%s)",
				ident,
				len(strays),
				strings.Join(strays, ", "),
			),
		}, nil
	}

	return &checked{out: out, inbound: inbound}, nil, nil
}

func bump(counts map[string]int, predicate string) { counts[predicate]++ }

// planDeletion reads one note and composes its retraction. A refusal or
// not_found composes nothing.
func planDeletion(
	ctx context.Context,
	dial placedDial,
	ident string,
	batch IDSet,
	orphan bool,
) (*plan, *DeleteRefusal, error) {
	deletion := NoteDeletion{
		NodeID: ident, Status: "would_delete", EdgesOut: map[string]int{}, EdgesIn: map[string]int{},
		Blobs: []string{}, Tags: []string{},
	}
	checked, refusal, err := checkNote(ctx, dial, ident, batch, NoteTypes())
	if err != nil || refusal != nil {
		return nil, refusal, err
	}
	if checked == nil {
		deletion.Status = notFound

		return &plan{deletion: deletion, ops: []chaosdial.Op{}, origins: []string{}}, nil, nil
	}

	retract := noteEdgeRetractions(checked, &deletion)
	slots := memberSlotsOf(checked.out)
	blobs := []string{}
	for _, slot := range slots {
		held, refusal, err := planSlot(ctx, dial, ident, slot, batch, orphan, &deletion)
		if err != nil || refusal != nil {
			return nil, refusal, err
		}
		retract = append(retract, held.retract...)
		for _, blob := range held.blobs {
			if !slices.Contains(blobs, blob) {
				blobs = append(blobs, blob)
			}
		}
	}
	slices.SortFunc(blobs, compareDecimal)
	deletion.Blobs = blobs

	return &plan{deletion: deletion, ops: retractionOps(retract), origins: slots}, nil, nil
}

func noteEdgeRetractions(chk *checked, deletion *NoteDeletion) []chaosdial.PlacedEdge {
	retract := make([]chaosdial.PlacedEdge, 0, len(chk.out)+len(chk.inbound))
	for _, e := range chk.out {
		retract = append(retract, e)
		bump(deletion.EdgesOut, e.Predicate)
	}
	for _, e := range chk.inbound {
		retract = append(retract, e)
		bump(deletion.EdgesIn, e.Predicate)
	}

	return retract
}

func memberSlotsOf(out []chaosdial.PlacedEdge) []string {
	slots := []string{}
	for _, e := range out {
		if e.Predicate == tree.PredMember && e.IsNode {
			slots = append(slots, e.Value)
		}
	}

	return slots
}

// slotRetraction is what deleting one block of a note retracts.
type slotRetraction struct {
	retract []chaosdial.PlacedEdge
	blobs   []string
}

// planSlot composes the retraction of one block of a note; a block another
// note still holds is counted shared and retracts nothing.
func planSlot(
	ctx context.Context,
	dial placedDial,
	ident, slot string,
	batch IDSet,
	orphan bool,
	deletion *NoteDeletion,
) (slotRetraction, *DeleteRefusal, error) {
	referrers, err := dial.Referrers(ctx, slot)
	if err != nil {
		return slotRetraction{}, nil, fmt.Errorf("chaosdial.PlacedReader.Referrers: %w", err)
	}
	holders := semantic(referrers)
	if slices.ContainsFunc(holders, func(e chaosdial.PlacedEdge) bool {
		return e.Predicate == tree.PredMember && e.Subject != ident
	}) {
		deletion.SharedBlocks++

		return slotRetraction{}, nil, nil
	}
	deletion.Blocks++
	placements, err := tree.PlacementsOf(ctx, dial, slot)
	if err != nil {
		return slotRetraction{}, nil, fmt.Errorf("tree.PlacementsOf: %w", err)
	}
	outside := placementsOutside(placements, batch)
	if len(outside) > 0 && !orphan {
		return slotRetraction{}, placementRefusal(ident, slot, outside), nil
	}
	kept := IDSet{}
	for _, p := range outside {
		kept[p.Slot] = struct{}{}
		deletion.Orphaned = append(deletion.Orphaned, tree.OrphanedPlacement{Placement: p, Origin: slot})
	}
	slotEdges, err := dial.PlacedEdges(ctx, slot)
	if err != nil {
		return slotRetraction{}, nil, fmt.Errorf("chaosdial.PlacedReader.PlacedEdges: %w", err)
	}

	return heldRetraction(slotEdges, holders, kept), nil, nil
}

func placementsOutside(placements []tree.Placement, batch IDSet) []tree.Placement {
	outside := []tree.Placement{}
	for _, p := range placements {
		if !batch.Has(p.Container) {
			outside = append(outside, p)
		}
	}

	return outside
}

func placementRefusal(ident, slot string, outside []tree.Placement) *DeleteRefusal {
	names := make([]string, 0, len(outside))
	for _, p := range outside {
		names = append(names, p.Slot)
	}

	return &DeleteRefusal{
		NodeID: ident,
		Code:   "has_placements",
		Detail: fmt.Sprintf("%s holds block %s, placed by %s; delete or remove those first, or send placements: \"orphan\"",
			ident, slot, strings.Join(names, ", ")),
	}
}

func heldRetraction(slotEdges, holders []chaosdial.PlacedEdge, kept IDSet) slotRetraction {
	held := slotRetraction{}
	for _, e := range semantic(slotEdges) {
		held.retract = append(held.retract, e)
		if e.Predicate == tree.PredContent && e.Domain == chaosdial.DomainBlob && !slices.Contains(held.blobs, e.Value) {
			held.blobs = append(held.blobs, e.Value)
		}
	}
	for _, e := range holders {
		if e.Predicate == tree.PredRef && kept.Has(e.Subject) {
			continue
		}
		held.retract = append(held.retract, e)
	}

	return held
}

func retractionOps(retract []chaosdial.PlacedEdge) []chaosdial.Op {
	ops := []chaosdial.Op{}
	seen := IDSet{}
	for _, e := range retract {
		for _, target := range targetsOf(e) {
			op := chaosdial.OpRemove(e.Subject, e.Predicate, target, e.Graph)
			if k := opKey(op); !seen.Has(k) {
				seen[k] = struct{}{}
				ops = append(ops, op)
			}
		}
	}

	return ops
}

// opKey is an op's identity for de-duplication: its fields, key-sorted.
func opKey(op chaosdial.Op) string {
	return fmt.Sprint(map[string]any(op))
}

// compareDecimal orders decimal id strings numerically.
func compareDecimal(a, b string) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}

	return strings.Compare(a, b)
}

func validateIDs(ids []string) *DeleteNotesError {
	if len(ids) == 0 {
		return &DeleteNotesError{Code: badArgs, Detail: "ids is empty"}
	}
	if len(ids) > DeleteNoteMax {
		return &DeleteNotesError{Code: badArgs, Detail: fmt.Sprintf(
			"%d ids; one call takes at most %d",
			len(ids),
			DeleteNoteMax,
		)}
	}
	seen := IDSet{}
	for _, ident := range ids {
		if !chaosdial.IsNodeToken(ident) {
			return &DeleteNotesError{Code: badArgs, Detail: ident + " is not a 64-hex node token"}
		}
		if seen.Has(ident) {
			return &DeleteNotesError{Code: badArgs, Detail: ident + " is repeated"}
		}
		seen[ident] = struct{}{}
	}

	return nil
}

func totalsOf(notes []NoteDeletion) DeleteTotals {
	totals := DeleteTotals{EdgesOut: map[string]int{}, EdgesIn: map[string]int{}}
	blobs := IDSet{}
	for _, noteDeletion := range notes {
		if noteDeletion.Status == notFound {
			totals.NotFound++
		} else {
			totals.Deleted++
		}
		for p, c := range noteDeletion.EdgesOut {
			totals.EdgesOut[p] += c
		}
		for p, c := range noteDeletion.EdgesIn {
			totals.EdgesIn[p] += c
		}
		totals.Blocks += noteDeletion.Blocks
		totals.SharedBlocks += noteDeletion.SharedBlocks
		totals.TagRows += len(noteDeletion.Tags)
		for _, b := range noteDeletion.Blobs {
			blobs[b] = struct{}{}
		}
	}
	totals.BlobsReferenced = len(blobs)

	return totals
}

func batchOf(ids []string) IDSet {
	batch := make(IDSet, len(ids))
	for _, id := range ids {
		batch[id] = struct{}{}
	}

	return batch
}

func refusedBatch(refused []DeleteRefusal, total int) *DeleteNotesError {
	return &DeleteNotesError{
		Code:    "batch_refused",
		Detail:  fmt.Sprintf("%d of %d id(s) refused; nothing was written", len(refused), total),
		Refused: refused,
	}
}

// DeleteNotes is the delete_note purge body. A structured miss is a
// *DeleteNotesError; a wire fault is any other error.
func DeleteNotes(
	ctx context.Context,
	dial chaosdial.Dial,
	scope string,
	tags TagStore,
	input DeleteNotesInput,
) (DeleteNotesResult, error) {
	invalid := validateIDs(input.IDs)
	if invalid != nil {
		return DeleteNotesResult{}, invalid
	}
	placed, ok := placedOf(dial)
	if !ok {
		return DeleteNotesResult{}, errUnplaced
	}
	dryRun := input.DryRun == nil || *input.DryRun
	batch := batchOf(input.IDs)

	plans, refused, err := planBatch(ctx, placed, input, batch)
	if err != nil {
		return DeleteNotesResult{}, err
	}
	if len(refused) > 0 {
		return DeleteNotesResult{}, refusedBatch(refused, len(input.IDs))
	}
	err = loadPlanTags(ctx, tags, plans)
	if err != nil {
		return DeleteNotesResult{}, err
	}
	if dryRun {
		notes := make([]NoteDeletion, 0, len(plans))
		for _, p := range plans {
			notes = append(notes, p.deletion)
		}

		return DeleteNotesResult{DryRun: true, Notes: notes, Totals: totalsOf(notes)}, nil
	}

	landed, err := landPlans(ctx, dial, scope, tags, plans, batch)
	if err != nil {
		return DeleteNotesResult{}, err
	}

	return DeleteNotesResult{DryRun: false, Notes: landed, Totals: totalsOf(landed)}, nil
}

func planBatch(
	ctx context.Context,
	placed placedDial,
	input DeleteNotesInput,
	batch IDSet,
) ([]*plan, []DeleteRefusal, error) {
	plans := []*plan{}
	refused := []DeleteRefusal{}
	for _, id := range input.IDs {
		plan, refusal, err := planDeletion(ctx, placed, id, batch, input.Placements == orphan)
		if err != nil {
			return nil, nil, err
		}
		if refusal != nil {
			refused = append(refused, *refusal)
		} else {
			plans = append(plans, plan)
		}
	}

	return plans, refused, nil
}

func loadPlanTags(ctx context.Context, tags TagStore, plans []*plan) error {
	if tags == nil {
		return nil
	}
	for _, pool := range plans {
		if pool.deletion.Status == notFound {
			continue
		}
		rows, err := tags.ByNode(ctx, pool.deletion.NodeID)
		if err != nil {
			return fmt.Errorf("notes.TagStore.ByNode: %w", err)
		}
		for _, r := range rows {
			pool.deletion.Tags = append(pool.deletion.Tags, r.Tag)
		}
	}

	return nil
}

// landPlans admits each plan's retraction in order and answers what landed. A
// refusal carries the notes landed before it.
func landPlans(
	ctx context.Context,
	dial chaosdial.Dial,
	scope string,
	tags TagStore,
	plans []*plan,
	batch IDSet,
) ([]NoteDeletion, error) {
	done := IDSet{}
	landed := []NoteDeletion{}
	for _, plan := range plans {
		deletion := plan.deletion
		ops := []chaosdial.Op{}
		for _, op := range plan.ops {
			if !done.Has(opKey(op)) {
				ops = append(ops, op)
			}
		}
		if len(ops) > 0 {
			res, err := dial.Admit(ctx, ops, scope, nil)
			if err != nil {
				return nil, fmt.Errorf("%w", err)
			}
			if !res.Admitted {
				return nil, &DeleteNotesError{
					Code:       admitRefused,
					Detail:     "the gate refused the retraction of " + deletion.NodeID,
					Violations: res.Violations,
					Notes:      landed,
				}
			}
			if res.Tx != nil {
				deletion.Tx = res.Tx
			}
		}
		for _, op := range plan.ops {
			done[opKey(op)] = struct{}{}
		}
		err := settleLanded(ctx, dial, tags, plan, &deletion, batch)
		if err != nil {
			return nil, err
		}
		landed = append(landed, deletion)
	}

	return landed, nil
}

func settleLanded(
	ctx context.Context,
	dial chaosdial.Dial,
	tags TagStore,
	plan *plan,
	deletion *NoteDeletion,
	batch IDSet,
) error {
	if len(plan.origins) > 0 {
		found, err := tree.OrphanedPlacements(ctx, dial, plan.origins)
		if err != nil {
			return fmt.Errorf("tree.OrphanedPlacements: %w", err)
		}
		deletion.Orphaned = nil
		for _, o := range found {
			if !batch.Has(o.Container) {
				deletion.Orphaned = append(deletion.Orphaned, o)
			}
		}
	}
	if tags != nil && deletion.Status != notFound {
		for _, t := range deletion.Tags {
			err := tags.Remove(ctx, deletion.NodeID, t)
			if err != nil {
				return fmt.Errorf("notes.TagStore.Remove: %w", err)
			}
		}
	}
	if deletion.Status != notFound {
		deletion.Status = deleted
	}

	return nil
}
