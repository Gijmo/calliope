package blobs

import (
	"context"
	"fmt"
	"slices"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

// Reporter is one rostered tenant graph's answer to the census. A count of 0 is
// a report, distinct from a failure.
type Reporter struct {
	Graph string `json:"graph"`
	OK    bool   `json:"ok"`
	Count int    `json:"count"`
	Error string `json:"error,omitempty"`
}

// Report is one census round.
type Report struct {
	// Complete is true when every rostered reporter answered. Nothing is
	// marked or reaped otherwise.
	Complete  bool       `json:"complete"`
	Reporters []Reporter `json:"reporters"`
	Held      int        `json:"held"`
	// Dangling is facts naming absent blobs, surfaced and never fixed.
	Dangling []string `json:"dangling"`
	// Marked is the unheld ids up to the snapshot not reaped this round
	// (complete only).
	Marked []string `json:"marked"`
	// Reaped is the ids reaped this round: previously marked, still unheld,
	// execute only.
	Reaped []string `json:"reaped"`
	// Executed is true when execute was requested and the census was complete.
	Executed bool `json:"executed"`
}

// Deps is what a census reads: the store-side surface and the dial whose graphs
// report the held set.
type Deps struct {
	GC   GcStore
	Dial chaosdial.Dial
}

// Options shape a census round.
type Options struct {
	// Execute reaps what a previous complete round marked and this one still
	// finds unheld.
	Execute bool
	// Roster is the reporting tenants; empty is every tenant, so the quorum is
	// never vacuous.
	Roster []string
}

// RunCensus is one round of the two-round mark-then-reap: it asks every rostered
// tenant graph for the blob ids its facts name, and only when all of them
// answer marks the stored ids none holds; a blob is reaped when a later complete
// round finds it still unheld.
func RunCensus(ctx context.Context, deps Deps, opts Options) (Report, error) {
	roster := opts.Roster
	if len(roster) == 0 {
		roster = chaosdial.Tenants()
	}
	report := Report{Complete: true, Reporters: []Reporter{}, Dangling: []string{}, Marked: []string{}, Reaped: []string{}}

	snapshot, hasSnapshot, err := deps.GC.MaxID(ctx)
	if err != nil {
		return report, fmt.Errorf("blobs.GcStore.MaxID: %w", err)
	}

	held, heldOrder := collectHeld(ctx, deps, roster, &report)
	report.Held = len(held)
	if !report.Complete {
		return report, nil
	}

	stored, err := storedIDs(ctx, deps, snapshot, hasSnapshot)
	if err != nil {
		return report, err
	}
	report.Dangling = danglingIDs(heldOrder, stored)
	unheld := unheldIDs(stored, held)
	reapable, err := reapableIDs(ctx, deps, unheld)
	if err != nil {
		return report, err
	}

	err = reapRound(ctx, deps, opts, &report, reapable)
	if err != nil {
		return report, err
	}
	for _, id := range unheld {
		if !slices.Contains(report.Reaped, id) {
			report.Marked = append(report.Marked, id)
		}
	}

	err = deps.GC.WriteMarks(ctx, report.Marked)
	if err != nil {
		return report, fmt.Errorf("write marks: %w", err)
	}

	return report, nil
}

func storedIDs(ctx context.Context, deps Deps, snapshot string, hasSnapshot bool) ([]string, error) {
	if !hasSnapshot {
		return []string{}, nil
	}
	stored, err := deps.GC.ListIDsUpTo(ctx, snapshot)
	if err != nil {
		return nil, fmt.Errorf("blobs.GcStore.ListIDsUpTo: %w", err)
	}

	return stored, nil
}

func collectHeld(ctx context.Context, deps Deps, roster []string, report *Report) (map[string]struct{}, []string) {
	held := map[string]struct{}{}
	heldOrder := []string{}
	for _, graph := range roster {
		heldIDs, heldErr := deps.Dial.HeldBlobs(ctx, chaosdial.TenantScope(graph, nil))
		if heldErr != nil {
			report.Reporters = append(report.Reporters, Reporter{Graph: graph, Error: heldErr.Error()})
			report.Complete = false

			continue
		}
		report.Reporters = append(report.Reporters, Reporter{Graph: graph, OK: true, Count: len(heldIDs)})
		for _, id := range heldIDs {
			if _, seen := held[id]; !seen {
				held[id] = struct{}{}
				heldOrder = append(heldOrder, id)
			}
		}
	}

	return held, heldOrder
}

func danglingIDs(heldOrder, stored []string) []string {
	storedSet := make(map[string]struct{}, len(stored))
	for _, id := range stored {
		storedSet[id] = struct{}{}
	}
	dangling := []string{}
	for _, id := range heldOrder {
		if _, ok := storedSet[id]; !ok {
			dangling = append(dangling, id)
		}
	}
	slices.SortFunc(dangling, CompareIDs)

	return dangling
}

func unheldIDs(stored []string, held map[string]struct{}) []string {
	unheld := []string{}
	for _, id := range stored {
		if _, ok := held[id]; !ok {
			unheld = append(unheld, id)
		}
	}

	return unheld
}

func reapableIDs(ctx context.Context, deps Deps, unheld []string) ([]string, error) {
	previous, err := deps.GC.ReadMarks(ctx)
	if err != nil {
		return nil, fmt.Errorf("blobs.GcStore.ReadMarks: %w", err)
	}
	reapable := []string{}
	for _, id := range unheld {
		if slices.Contains(previous, id) {
			reapable = append(reapable, id)
		}
	}

	return reapable, nil
}

func reapRound(ctx context.Context, deps Deps, opts Options, report *Report, reapable []string) error {
	if !opts.Execute {
		return nil
	}
	_, err := deps.GC.Reap(ctx, reapable)
	if err != nil {
		return fmt.Errorf("blobs.GcStore.Reap: %w", err)
	}
	report.Reaped = reapable
	report.Executed = true

	return nil
}
