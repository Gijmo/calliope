package tree

// PlacementRequest is what a PlacementPolicy is asked.
type PlacementRequest struct {
	// Action is place or write_through.
	Action string
	// FromTenant is the tenant of the container the call writes: the
	// placement's.
	FromTenant string
	// ToTenant is the tenant the origin slot's facts live in.
	ToTenant string
	Origin   string
	// Placement is the placement slot; empty on place, where it is not minted
	// yet.
	Placement string
	// Container is the container being written.
	Container string
}

// The actions a PlacementRequest names.
const (
	ActionPlace        = "place"
	ActionWriteThrough = "write_through"
)

// PlacementPolicy refuses a placement by returning a *PlacementError, and
// allows it by returning nil.
type PlacementPolicy func(req PlacementRequest) error

// DefaultPlacementPolicy refuses a placement across tenants, which stays closed
// until a permission check exists.
func DefaultPlacementPolicy(req PlacementRequest) error {
	if req.FromTenant != req.ToTenant {
		return placementErr(CodeCrossTenantPlacement,
			"write_container: %s from %s into a %s origin (%s) is refused: cross-tenant "+
				"placements are closed until a permission check exists "+
				"(placement-policy.ts)", req.Action, req.FromTenant, req.ToTenant, req.Origin)
	}

	return nil
}

// AllowAllPlacements allows every crossing.
func AllowAllPlacements(PlacementRequest) error { return nil }
