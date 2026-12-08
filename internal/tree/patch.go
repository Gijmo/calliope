package tree

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// Replacement is one literal replacement.
type Replacement struct {
	Find    string `json:"find"`
	Replace string `json:"replace"`
	// ExpectedCount is the occurrences of Find the batch requires, summed over
	// the targets.
	ExpectedCount int `json:"expected_count"`
}

// PatchInput is a literal find-and-replace inside a container's blocks.
type PatchInput struct {
	Container string `json:"container"`
	// Slot is one slot's 64-hex token; empty is every block of the container.
	Slot         string        `json:"slot,omitempty"`
	Replacements []Replacement `json:"replacements"`
}

// PatchResult is a landed patch.
type PatchResult struct {
	Container string `json:"container"`
	// Noop is true when the replacements left every block byte-identical.
	Noop bool `json:"noop"`
	// Tx is the graph transaction the save landed as: nil on a noop, or when
	// the gate answered none.
	Tx     *int64       `json:"tx,omitempty"`
	Counts []PatchCount `json:"counts"`
	// SlotsChanged is the slots whose text changed, in position order.
	SlotsChanged []string `json:"slots_changed"`
}

// CountLiteral is the non-overlapping literal occurrences of find in text.
func CountLiteral(text, find string) int { return strings.Count(text, find) }

// PatchTarget is a block the batch targets: one that has prose, and so a blob.
type PatchTarget struct {
	Slot   string
	BlobID string
	Text   string
}

// PatchChange is a target the batch changed, with the text it read.
type PatchChange struct {
	PatchTarget

	From string
}

// PatchPlan is the planned texts: the new text for each block the batch
// changed.
type PatchPlan struct {
	Counts  []PatchCount
	Changed []PatchChange
}

// asTarget narrows a block to a target; a dangling block yields none.
func asTarget(b Block) []PatchTarget {
	if b.Text == nil || b.BlobID == nil {
		return nil
	}

	return []PatchTarget{{Slot: b.Slot, BlobID: *b.BlobID, Text: *b.Text}}
}

// PlanPatch applies the replacements to the targeted blocks in memory. It is
// pure: no reads and no writes. Every replacement runs, so a refusal reports
// the full tally, and the plan is refused with a *PatchError when any tally
// misses its expected count. slot, when not empty, names the one block to
// patch.
func PlanPatch(blocks []Block, slot string, replacements []Replacement) (PatchPlan, *PatchError) {
	for i, r := range replacements {
		if r.Find == "" {
			return PatchPlan{}, &PatchError{Code: PatchBadArgsCode, Detail: fmt.Sprintf("replacement %d has an empty find", i)}
		}
	}
	if len(blocks) == 0 {
		return PatchPlan{}, &PatchError{Code: PatchEmptyContainerCode, Detail: "the container has no blocks"}
	}
	targets, perr := patchTargets(blocks, slot)
	if perr != nil {
		return PatchPlan{}, perr
	}

	working := make([]PatchChange, len(targets))
	for i, t := range targets {
		working[i] = PatchChange{PatchTarget: t, From: t.Text}
	}
	counts := applyReplacements(working, replacements)
	misses := countMisses(counts)
	if len(misses) > 0 {
		return PatchPlan{}, &PatchError{Code: PatchCountMismatchCode, Detail: strings.Join(misses, "; "), Counts: counts}
	}
	changed := []PatchChange{}
	for _, w := range working {
		if w.Text != w.From {
			changed = append(changed, w)
		}
	}

	return PatchPlan{Counts: counts, Changed: changed}, nil
}

func countMisses(counts []PatchCount) []string {
	misses := []string{}
	for i, c := range counts {
		if c.Found != c.Expected {
			misses = append(misses, fmt.Sprintf("replacement %d: expected %d, found %d", i, c.Expected, c.Found))
		}
	}

	return misses
}

func applyReplacements(working []PatchChange, replacements []Replacement) []PatchCount {
	counts := make([]PatchCount, 0, len(replacements))
	for _, replacement := range replacements {
		found := 0
		for i := range working {
			found += CountLiteral(working[i].Text, replacement.Find)
			working[i].Text = strings.ReplaceAll(working[i].Text, replacement.Find, replacement.Replace)
		}
		counts = append(counts, PatchCount{Expected: replacement.ExpectedCount, Found: found})
	}

	return counts
}

func patchTargets(blocks []Block, slot string) ([]PatchTarget, *PatchError) {
	var targets []PatchTarget
	if slot == "" {
		for _, b := range blocks {
			targets = append(targets, asTarget(b)...)
		}

		return targets, nil
	}
	hit := slices.IndexFunc(blocks, func(b Block) bool { return b.Slot == slot })
	if hit < 0 {
		return nil, &PatchError{Code: PatchBadArgsCode, Detail: slot + " is not in the container"}
	}
	if targets = asTarget(blocks[hit]); len(targets) == 0 {
		return nil, &PatchError{
			Code:   PatchDanglingSlotCode,
			Detail: slot + " names an absent blob; there is no text to patch",
		}
	}

	return targets, nil
}

// PatchContainer reads, plans and saves. The save is one WriteContainer call:
// one admit batch of update ops, each repointing its slot from the blob it was
// read at to the patched text's blob. A refusal of the plan is a *PatchError,
// and a refused batch answers the gate's error, as a save does.
func PatchContainer(ctx context.Context, facet *Facet, input PatchInput, tenant string) (PatchResult, error) {
	read, err := ReadContainer(ctx, facet, input.Container, ReadOpts{})
	if err != nil {
		return PatchResult{}, err
	}
	plan, refusal := PlanPatch(read.Blocks, input.Slot, input.Replacements)
	if refusal != nil {
		return PatchResult{}, refusal
	}
	ops := make([]Op, 0, len(plan.Changed))
	slots := make([]string, 0, len(plan.Changed))
	for _, c := range plan.Changed {
		ops = append(ops, Op{Kind: KindUpdate, Slot: c.Slot, OldBlobID: c.BlobID, Text: c.Text})
		slots = append(slots, c.Slot)
	}
	res, err := WriteContainer(ctx, facet, input.Container, ops, tenant)
	if err != nil {
		return PatchResult{}, err
	}

	return PatchResult{
		Container:    input.Container,
		Noop:         res.Noop,
		Tx:           res.Tx,
		Counts:       plan.Counts,
		SlotsChanged: slots,
	}, nil
}
