package chaosdial

import "git.notusmi.com/rob/calliope/internal/instant"

// LiteralTarget is the literal target for a write of value under predicate:
// typed when it is a time fact, else the bare literal. A wallclock goes in
// canonical form; an instant goes as the offset-bearing text (the gate
// normalises it).
func LiteralTarget(predicate, value string) Target {
	dtype := instant.TimeDtype(predicate, value)
	if dtype == "" {
		return Literal(value)
	}
	literal := value
	if dtype == instant.DtypeWallclock {
		if canon, ok := instant.CanonicalWallclock(value); ok {
			literal = canon
		}
	}

	return TypedLiteral(literal, dtype)
}

// RetractTargets is every literal target that retracts a fact read back as
// value: the read-back text untyped (a legacy fact), plus, for a time fact, the
// same text typed (an instant fact is stored as microseconds, not as the
// rendering read). A retract of an absent fact is a no-op in chaos.
func RetractTargets(predicate, value string) []Target {
	out := []Target{Literal(value)}
	if dtype := instant.TimeDtype(predicate, value); dtype != "" {
		out = append(out, TypedLiteral(value, dtype))
	}

	return out
}
