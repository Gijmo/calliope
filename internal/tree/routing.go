package tree

import (
	"context"
	"slices"
	"strings"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

// Place is where an add with ref lands: the origin and the blob it holds now,
// which the write holds as its expectation.
type Place struct {
	Origin string
	BlobID string
}

// Routing is where each op of a save lands, keyed by its index in the ops.
type Routing struct {
	// Routed is update on a placement to the origin it rewrites.
	Routed map[int]string
	// Places is add with ref to its origin and the blob it holds now.
	Places map[int]Place
	// Unplaces is remove on a placement to its origin.
	Unplaces map[int]string
	// Orphaning is the removes of an origin with placements whose caller asked
	// to orphan them.
	Orphaning map[int]bool
	// Tenant is the one tenant the whole batch admits in.
	Tenant string
}

// PlanRouting plans a save's transclusion. It answers a *PlacementError to
// refuse, and nothing has been minted or written when it does.
func PlanRouting(ctx context.Context, facet *Facet, container string, ops []Op, tenant string) (*Routing, error) {
	routing := &Routing{
		Routed: map[int]string{}, Places: map[int]Place{}, Unplaces: map[int]string{},
		Orphaning: map[int]bool{}, Tenant: tenant,
	}
	dial := facet.Dial
	tenants := []string{}
	addTenant := func(t string) {
		if !slices.Contains(tenants, t) {
			tenants = append(tenants, t)
		}
	}
	edited := map[string]int{}
	removing := map[string]bool{}
	type originRemove struct {
		index  int
		slot   string
		orphan bool
	}
	originRemoves := []originRemove{}

	for index, operation := range ops {
		switch {
		case operation.Kind == KindAdd && operation.Ref != nil:
			ref := *operation.Ref
			if !chaosdial.IsNodeToken(ref) {
				return nil, placementErr(CodeBadArgs, "write_container: ref %s is not a 64-hex slot token", ref)
			}
			if operation.Facts != nil {
				return nil, placementErr(CodeBadArgs,
					"write_container: an add with ref carries no facts (the content's facts live on the origin)")
			}
			origin, err := StateOf(ctx, dial, ref)
			if err != nil {
				return nil, err
			}
			if origin.Ref != nil {
				return nil, placementErr(CodeBadArgs,
					"write_container: %s is itself a placement of %s; place the origin instead (chains are refused)", ref, *origin.Ref)
			}
			if origin.BlobID == nil {
				return nil, placementErr(CodeNotFound, "write_container: ref %s names no slot holding content", ref)
			}
			dest, err := TenantOfSlot(ctx, dial, ref, tenant, facet.scopeOf)
			if err != nil {
				return nil, err
			}
			err = facet.policy()(PlacementRequest{
				Action: ActionPlace, FromTenant: tenant, ToTenant: dest, Origin: ref, Container: container,
			})
			if err != nil {
				return nil, err
			}
			routing.Places[index] = Place{Origin: ref, BlobID: *origin.BlobID}
			addTenant(tenant)
		case operation.Kind == KindUpdate:
			state, err := StateOf(ctx, dial, operation.Slot)
			if err != nil {
				return nil, err
			}
			target := operation.Slot
			if state.Ref != nil {
				target = *state.Ref
				extra := []string{}
				for _, f := range operation.Facts {
					if f.Predicate != contenthash {
						extra = append(extra, f.Predicate)
					}
				}
				if len(extra) > 0 {
					return nil, placementErr(CodeBadArgs,
						"write_container: %s is a placement; an edit through it may carry only contentHash (the origin's), not %s",
						operation.Slot, strings.Join(extra, ", "))
				}
				dest, err := TenantOfSlot(ctx, dial, target, tenant, facet.scopeOf)
				if err != nil {
					return nil, err
				}
				err = facet.policy()(PlacementRequest{
					Action: ActionWriteThrough, FromTenant: tenant, ToTenant: dest, Origin: target,
					Placement: operation.Slot, Container: container,
				})
				if err != nil {
					return nil, err
				}
				routing.Routed[index] = target
				addTenant(dest)
			} else {
				addTenant(tenant)
			}
			if prior, ok := edited[target]; ok {
				return nil, placementErr(CodeBadArgs,
					"write_container: ops %d and %d both rewrite slot %s (a placement edits its origin); send "+
						"one", prior, index, target)
			}
			edited[target] = index
		case operation.Kind == KindRemove:
			addTenant(tenant)
			removing[operation.Slot] = true
			state, err := StateOf(ctx, dial, operation.Slot)
			if err != nil {
				return nil, err
			}
			if state.Ref != nil {
				routing.Unplaces[index] = *state.Ref
			} else {
				originRemoves = append(
					originRemoves,
					originRemove{index: index, slot: operation.Slot, orphan: operation.Placements == PlacementsOrphan},
				)
			}
		default:
			addTenant(tenant)
		}
	}

	for _, originRemove := range originRemoves {
		placements, err := PlacementsOf(ctx, dial, originRemove.slot)
		if err != nil {
			return nil, err
		}
		live := []string{}
		for _, p := range placements {
			if !removing[p.Slot] {
				live = append(live, p.Slot)
			}
		}
		if len(live) == 0 {
			continue
		}
		if !originRemove.orphan {
			return nil, placementErr(CodeHasPlacements,
				"write_container: slot %s is placed by %s; remove those first, or send placements: \"orphan\" to leave them "+
					"dangling",
				originRemove.slot, strings.Join(live, ", "))
		}
		routing.Orphaning[originRemove.index] = true
	}

	if len(tenants) > 1 {
		return nil, placementErr(CodeBadArgs,
			"write_container: this save spans tenants %s (an edit through a placement lands in its origin's tenant); one save "+
				"admits in one tenant, so split it",
			strings.Join(tenants, ", "))
	}
	if len(tenants) == 1 {
		routing.Tenant = tenants[0]
	}

	return routing, nil
}
