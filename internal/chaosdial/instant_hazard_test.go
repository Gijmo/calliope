package chaosdial

import (
	"slices"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"
)

func TestTheFixtureModelsTheRetractHazard(t *testing.T) {
	t.Parallel()
	const (
		zero    = "2026-10-17T22:11:45.188Z"
		eastern = "2026-10-17T18:11:45.188000-04:00"
	)
	fixture := NewFixture()
	minted, err := fixture.Admit(bg(), []Op{OpCreate(testNote, "H/a")}, scope, nil)
	if err != nil || len(minted.Minted) != 1 {
		t.Fatalf("mint = %+v, %v", minted, err)
	}
	node := minted.Minted[0]
	values := func() []string {
		edges, err := fixture.Edges(bg(), node)
		asserts.NoErr(t, err)
		out := []string{}
		for _, e := range edges {
			if e.Predicate == "mtime" {
				out = append(out, e.Value)
			}
		}

		return out
	}
	admit := func(op Op) {
		t.Helper()
		_, err := fixture.Admit(bg(), []Op{op}, scope, nil)
		asserts.NoErr(t, err)
	}
	admit(OpAdd(node, "mtime", TypedLiteral(zero, testInstant)))
	admit(OpRemove(node, "mtime", Literal(eastern), ""))
	if got := values(); !slices.Equal(got, []string{eastern}) {
		t.Fatalf("an untyped retract of the rendering removed the instant: %v", got)
	}
	admit(OpRemove(node, "mtime", TypedLiteral(eastern, testInstant), ""))
	if got := values(); len(got) != 0 {
		t.Fatalf("a typed retract missed: %v", got)
	}
}
