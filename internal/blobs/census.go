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
	report.Held = len(held)
	if !report.Complete {
		return report, nil
	}

	stored := []string{}
	if hasSnapshot {
		stored, err = deps.GC.ListIDsUpTo(ctx, snapshot)
		if err != nil {
			return report, fmt.Errorf("blobs.GcStore.ListIDsUpTo: %w", err)
		}
	}
	storedSet := make(map[string]struct{}, len(stored))
	for _, id := range stored {
		storedSet[id] = struct{}{}
	}
	for _, id := range heldOrder {
		if _, ok := storedSet[id]; !ok {
			report.Dangling = append(report.Dangling, id)
		}
	}
	slices.SortFunc(report.Dangling, CompareIDs)

	unheld := []string{}
	for _, id := range stored {
		if _, ok := held[id]; !ok {
			unheld = append(unheld, id)
		}
	}
	previous, err := deps.GC.ReadMarks(ctx)
	if err != nil {
		return report, fmt.Errorf("blobs.GcStore.ReadMarks: %w", err)
	}
	reapable := []string{}
	for _, id := range unheld {
		if slices.Contains(previous, id) {
			reapable = append(reapable, id)
		}
	}

	if opts.Execute {
		_, err = deps.GC.Reap(ctx, reapable)
		if err != nil {
			return report, fmt.Errorf("blobs.GcStore.Reap: %w", err)
		}
		report.Reaped = reapable
		report.Executed = true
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
