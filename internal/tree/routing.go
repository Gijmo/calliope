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
	plan := &routePlan{
		facet: facet, container: container, tenant: tenant,
		routing: &Routing{
			Routed: map[int]string{}, Places: map[int]Place{}, Unplaces: map[int]string{},
			Orphaning: map[int]bool{}, Tenant: tenant,
		},
		tenants:  []string{},
		edited:   map[string]int{},
		removing: map[string]bool{},
	}
	for index, operation := range ops {
		err := plan.planOp(ctx, index, operation)
		if err != nil {
			return nil, err
		}
	}
	err := plan.settleOriginRemoves(ctx)
	if err != nil {
		return nil, err
	}
	if len(plan.tenants) > 1 {
		return nil, placementErr(CodeBadArgs,
			"write_container: this save spans tenants %s (an edit through a placement lands in its origin's tenant); one save "+
				"admits in one tenant, so split it",
			strings.Join(plan.tenants, ", "))
	}
	if len(plan.tenants) == 1 {
		plan.routing.Tenant = plan.tenants[0]
	}

	return plan.routing, nil
}

func (p *routePlan) planOp(ctx context.Context, index int, operation Op) error {
	switch {
	case operation.Kind == KindAdd && operation.Ref != nil:
		return p.planPlace(ctx, index, operation)
	case operation.Kind == KindUpdate:
		return p.planUpdate(ctx, index, operation)
	case operation.Kind == KindRemove:
		return p.planRemove(ctx, index, operation)
	default:
		p.addTenant(p.tenant)

		return nil
	}
}

type originRemove struct {
	index  int
	slot   string
	orphan bool
}

type routePlan struct {
	facet         *Facet
	container     string
	tenant        string
	routing       *Routing
	tenants       []string
	edited        map[string]int
	removing      map[string]bool
	originRemoves []originRemove
}

func (p *routePlan) addTenant(t string) {
	if !slices.Contains(p.tenants, t) {
		p.tenants = append(p.tenants, t)
	}
}

func (p *routePlan) planPlace(ctx context.Context, index int, operation Op) error {
	dial := p.facet.Dial
	ref := *operation.Ref
	if !chaosdial.IsNodeToken(ref) {
		return placementErr(CodeBadArgs, "write_container: ref %s is not a 64-hex slot token", ref)
	}
	if operation.Facts != nil {
		return placementErr(CodeBadArgs,
			"write_container: an add with ref carries no facts (the content's facts live on the origin)")
	}
	origin, err := StateOf(ctx, dial, ref)
	if err != nil {
		return err
	}
	if origin.Ref != nil {
		return placementErr(CodeBadArgs,
			"write_container: %s is itself a placement of %s; place the origin instead (chains are refused)", ref, *origin.Ref)
	}
	if origin.BlobID == nil {
		return placementErr(CodeNotFound, "write_container: ref %s names no slot holding content", ref)
	}
	dest, err := TenantOfSlot(ctx, dial, ref, p.tenant, p.facet.scopeOf)
	if err != nil {
		return err
	}
	err = p.facet.policy()(PlacementRequest{
		Action: ActionPlace, FromTenant: p.tenant, ToTenant: dest, Origin: ref, Container: p.container,
	})
	if err != nil {
		return err
	}
	p.routing.Places[index] = Place{Origin: ref, BlobID: *origin.BlobID}
	p.addTenant(p.tenant)

	return nil
}

func (p *routePlan) planUpdate(ctx context.Context, index int, operation Op) error {
	state, err := StateOf(ctx, p.facet.Dial, operation.Slot)
	if err != nil {
		return err
	}
	target := operation.Slot
	if state.Ref != nil {
		target = *state.Ref
		err = p.routeThrough(ctx, index, operation, target)
		if err != nil {
			return err
		}
	} else {
		p.addTenant(p.tenant)
	}
	if prior, ok := p.edited[target]; ok {
		return placementErr(CodeBadArgs,
			"write_container: ops %d and %d both rewrite slot %s (a placement edits its origin); send "+
				"one", prior, index, target)
	}
	p.edited[target] = index

	return nil
}

func (p *routePlan) routeThrough(ctx context.Context, index int, operation Op, target string) error {
	extra := []string{}
	for _, f := range operation.Facts {
		if f.Predicate != contenthash {
			extra = append(extra, f.Predicate)
		}
	}
	if len(extra) > 0 {
		return placementErr(CodeBadArgs,
			"write_container: %s is a placement; an edit through it may carry only contentHash (the origin's), not %s",
			operation.Slot, strings.Join(extra, ", "))
	}
	dest, err := TenantOfSlot(ctx, p.facet.Dial, target, p.tenant, p.facet.scopeOf)
	if err != nil {
		return err
	}
	err = p.facet.policy()(PlacementRequest{
		Action: ActionWriteThrough, FromTenant: p.tenant, ToTenant: dest, Origin: target,
		Placement: operation.Slot, Container: p.container,
	})
	if err != nil {
		return err
	}
	p.routing.Routed[index] = target
	p.addTenant(dest)

	return nil
}

func (p *routePlan) planRemove(ctx context.Context, index int, operation Op) error {
	p.addTenant(p.tenant)
	p.removing[operation.Slot] = true
	state, err := StateOf(ctx, p.facet.Dial, operation.Slot)
	if err != nil {
		return err
	}
	if state.Ref != nil {
		p.routing.Unplaces[index] = *state.Ref
	} else {
		p.originRemoves = append(
			p.originRemoves,
			originRemove{index: index, slot: operation.Slot, orphan: operation.Placements == PlacementsOrphan},
		)
	}

	return nil
}

func (p *routePlan) settleOriginRemoves(ctx context.Context) error {
	for _, remove := range p.originRemoves {
		placements, err := PlacementsOf(ctx, p.facet.Dial, remove.slot)
		if err != nil {
			return err
		}
		live := []string{}
		for _, pl := range placements {
			if !p.removing[pl.Slot] {
				live = append(live, pl.Slot)
			}
		}
		if len(live) == 0 {
			continue
		}
		if !remove.orphan {
			return placementErr(CodeHasPlacements,
				"write_container: slot %s is placed by %s; remove those first, or send placements: \"orphan\" to leave them "+
					"dangling",
				remove.slot, strings.Join(live, ", "))
		}
		p.routing.Orphaning[remove.index] = true
	}

	return nil
}
