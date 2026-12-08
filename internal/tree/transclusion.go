package tree

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

// blobPrefix marks a blob-valued quad object.
const blobPrefix = "blob:"

// ResolvePlacements fills each placement's BlobID with its origin's blob as of
// asOfTx (nil is head), in one quads read for every origin. A container with no
// placement costs nothing. An origin that holds no blob, whether removed or
// itself a placement, leaves the placement's BlobID nil: dangling.
func ResolvePlacements(ctx context.Context, dial chaosdial.Dial, slots []Slot, asOfTx *int64) ([]Slot, error) {
	origins := []string{}
	for _, s := range slots {
		if s.Ref != "" && !slices.Contains(origins, s.Ref) {
			origins = append(origins, s.Ref)
		}
	}
	if len(origins) == 0 {
		return slots, nil
	}
	rows, err := dial.QuadsFrom(ctx, origins, asOfTx, []string{PredContent, PredRef}, "")
	if err != nil {
		return nil, fmt.Errorf("chaosdial.Dial.QuadsFrom: %w", err)
	}
	blobOf, chained := originBlobs(rows)
	out := make([]Slot, len(slots))
	for i, s := range slots {
		if s.Ref != "" {
			blob, ok := blobOf[s.Ref]
			s.BlobID = orNil(blob, ok && !chained[s.Ref])
		}
		out[i] = s
	}

	return out, nil
}

func originBlobs(rows []chaosdial.QuadRow) (map[string]string, map[string]bool) {
	contentHash, refHash := chaosdial.ScopeHash(PredContent), chaosdial.ScopeHash(PredRef)
	blobOf := map[string]string{}
	chained := map[string]bool{}
	for _, r := range rows {
		if r.P == contentHash && strings.HasPrefix(r.O, blobPrefix) {
			blobOf[r.S] = strings.TrimPrefix(r.O, blobPrefix)
		} else if r.P == refHash {
			chained[r.S] = true
		}
	}

	return blobOf, chained
}

// ContainersOf is the container holding each slot now (tree_member inbound). A
// slot no container holds is absent from the map, and so is every slot when the
// dial cannot say.
func ContainersOf(ctx context.Context, dial chaosdial.Dial, slots []string) (map[string]string, error) {
	out := map[string]string{}
	placed, ok := chaosdial.AsPlaced(dial)
	if !ok {
		return out, nil
	}
	for _, slot := range slots {
		if _, done := out[slot]; done {
			continue
		}
		referrers, err := placed.Referrers(ctx, slot)
		if err != nil {
			return nil, fmt.Errorf("chaosdial.PlacedReader.Referrers: %w", err)
		}
		if i := slices.IndexFunc(referrers, func(e chaosdial.PlacedEdge) bool { return e.Predicate == PredMember }); i >= 0 {
			out[slot] = referrers[i].Subject
		}
	}

	return out, nil
}

// Placement is one placement of an origin: the placement slot and its
// container, which is empty when no container holds it.
type Placement struct {
	Slot      string `json:"slot"`
	Container string `json:"container,omitempty"`
}

// OrphanedPlacement is a placement whose origin holds no blob now.
type OrphanedPlacement struct {
	Placement

	Origin string `json:"origin"`
}

// PlacementsOf is the placements reverse index: every slot whose tree_ref names
// origin, with its container, sorted by slot. A dial that cannot say answers
// none.
func PlacementsOf(ctx context.Context, dial chaosdial.Dial, origin string) ([]Placement, error) {
	placed, ok := chaosdial.AsPlaced(dial)
	if !ok {
		return []Placement{}, nil
	}
	referrers, err := placed.Referrers(ctx, origin)
	if err != nil {
		return nil, fmt.Errorf("chaosdial.PlacedReader.Referrers: %w", err)
	}
	slots := []string{}
	for _, e := range referrers {
		if e.Predicate == PredRef && !slices.Contains(slots, e.Subject) {
			slots = append(slots, e.Subject)
		}
	}
	homes, err := ContainersOf(ctx, dial, slots)
	if err != nil {
		return nil, err
	}
	slices.Sort(slots)
	out := make([]Placement, 0, len(slots))
	for _, slot := range slots {
		out = append(out, Placement{Slot: slot, Container: homes[slot]})
	}

	return out, nil
}

// OrphanedPlacements is, of origins, every placement whose origin holds no
// blob now. It runs after a commit that removed origins: chaos expect sees only
// a subject's outbound facts, so a placement added between the pre-commit
// check and the commit is found here, after the fact. Read-only; a sweep calls
// it the same way.
func OrphanedPlacements(ctx context.Context, dial chaosdial.Dial, origins []string) ([]OrphanedPlacement, error) {
	out := []OrphanedPlacement{}
	seen := map[string]bool{}
	for _, origin := range origins {
		if seen[origin] {
			continue
		}
		seen[origin] = true
		edges, err := dial.Edges(ctx, origin)
		if err != nil {
			return nil, fmt.Errorf("chaosdial.Dial.Edges: %w", err)
		}
		if slices.ContainsFunc(edges, func(e chaosdial.NodeEdge) bool {
			return e.Predicate == PredContent && e.Domain == chaosdial.DomainBlob
		}) {
			continue
		}
		placements, err := PlacementsOf(ctx, dial, origin)
		if err != nil {
			return nil, err
		}
		for _, p := range placements {
			out = append(out, OrphanedPlacement{Placement: p, Origin: origin})
		}
	}

	return out, nil
}

// SlotState is a slot's current tree state: its blob, or its origin. Either is
// nil when the slot holds none.
type SlotState struct {
	BlobID *string
	Ref    *string
}

// StateOf reads a slot's current tree state.
func StateOf(ctx context.Context, dial chaosdial.Dial, slot string) (SlotState, error) {
	edges, err := dial.Edges(ctx, slot)
	if err != nil {
		return SlotState{}, fmt.Errorf("chaosdial.Dial.Edges: %w", err)
	}
	blob, hasBlob := firstOf(edges, PredContent, chaosdial.DomainBlob)
	ref, hasRef := firstOf(edges, PredRef, chaosdial.DomainNode)

	return SlotState{BlobID: orNil(blob, hasBlob), Ref: orNil(ref, hasRef)}, nil
}

// TenantOfSlot is the tenant a slot's tree facts live in, read off the scope
// chaos placed them in. A dial that cannot say, or a fact in no named tenant's
// scope, answers fallback. scope maps a tenant to its graph scope.
func TenantOfSlot(
	ctx context.Context,
	dial chaosdial.Dial,
	slot, fallback string,
	scope func(string) string,
) (string, error) {
	placed, ok := chaosdial.AsPlaced(dial)
	if !ok {
		return fallback, nil
	}
	edges, err := placed.PlacedEdges(ctx, slot)
	if err != nil {
		return "", fmt.Errorf("chaosdial.PlacedReader.PlacedEdges: %w", err)
	}
	idx := slices.IndexFunc(edges, func(e chaosdial.PlacedEdge) bool {
		return (e.Predicate == PredContent || e.Predicate == PredRef) && e.Graph != ""
	})
	if idx < 0 {
		return fallback, nil
	}
	for _, t := range chaosdial.Tenants() {
		name := scope(t)
		if edges[idx].Graph == chaosdial.ScopeHash(name) || edges[idx].Graph == chaosdial.GraphToken(name) {
			return t, nil
		}
	}

	return fallback, nil
}

// FanOutContainers is the containers an edit to slots changed besides the one
// written: each edited slot resolves to its origin (a placement's ref, else
// itself), and every container holding that origin or a placement of it reads
// the new text. The write path republishes them so eros and the tag mirror do
// not go stale. Post-commit and read-only.
func FanOutContainers(ctx context.Context, dial chaosdial.Dial, slots []string, written string) ([]string, error) {
	out := map[string]bool{}
	for _, slot := range slots {
		err := fanOutSlot(ctx, dial, slot, out)
		if err != nil {
			return nil, err
		}
	}
	delete(out, written)
	list := make([]string, 0, len(out))
	for c := range out {
		list = append(list, c)
	}
	slices.Sort(list)

	return list, nil
}

func fanOutSlot(ctx context.Context, dial chaosdial.Dial, slot string, out map[string]bool) error {
	state, err := StateOf(ctx, dial, slot)
	if err != nil {
		return err
	}
	origin := slot
	if state.Ref != nil {
		origin = *state.Ref
	}
	placements, err := PlacementsOf(ctx, dial, origin)
	if err != nil {
		return err
	}
	if len(placements) == 0 && state.Ref == nil {
		return nil
	}
	homes, err := ContainersOf(ctx, dial, []string{origin})
	if err != nil {
		return err
	}
	for _, c := range homes {
		out[c] = true
	}
	for _, p := range placements {
		if p.Container != "" {
			out[p.Container] = true
		}
	}

	return nil
}
