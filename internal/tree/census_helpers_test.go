package tree

import (
	"testing"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func newGc(store *blobs.FixtureStore) *blobs.FixtureGc { return blobs.NewFixtureGc(store) }

func censusDeps(gc blobs.GcStore, dial chaosdial.Dial) blobs.Deps {
	return blobs.Deps{GC: gc, Dial: dial}
}

func census(t *testing.T, deps blobs.Deps, execute bool) blobs.Report {
	t.Helper()
	report, err := blobs.RunCensus(bg(), deps, blobs.Options{Execute: execute})
	noErr(t, err)

	return report
}
