package blobs

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

type rig struct {
	dial  *chaosdial.Fixture
	store *FixtureStore
	gc    *FixtureGc
}

func newRig() rig {
	store := NewFixtureStore()

	return rig{dial: chaosdial.NewFixture(), store: store, gc: NewFixtureGc(store)}
}

func (r rig) deps() Deps { return Deps{GC: r.gc, Dial: r.dial} }

// hold makes the graph name each blob id, as a saved block does.
func (r rig) hold(t *testing.T, ids ...string) {
	t.Helper()
	res, err := r.dial.Admit(bg(), []chaosdial.Op{chaosdial.OpCreate("Note", "doc")}, testNotes, nil)
	if err != nil || len(res.Minted) != 1 {
		t.Fatalf("mint: %v %v", res, err)
	}
	ops := make([]chaosdial.Op, 0, len(ids))
	for _, id := range ids {
		ops = append(ops, chaosdial.OpAdd(res.Minted[0], "tree_content", chaosdial.Blob(id)))
	}
	_, err = r.dial.Admit(bg(), ops, testNotes, nil)
	asserts.NoErr(t, err)
}

func census(t *testing.T, r rig, opts Options) Report {
	t.Helper()
	rep, err := RunCensus(bg(), r.deps(), opts)
	asserts.NoErr(t, err)

	return rep
}

func TestCensusMarksThenReapsAnOrphanAndNeverTouchesTheReferenced(t *testing.T) {
	t.Parallel()
	rig := newRig()
	kept := mustMint(t, rig.store, "referenced prose")
	rig.hold(t, kept)
	orphan := mustMint(t, rig.store, "orphaned by a crashed save")

	round1 := census(t, rig, Options{})
	if !round1.Complete || !reflect.DeepEqual(round1.Marked, []string{orphan}) || len(round1.Reaped) != 0 ||
		rig.store.Size() != 2 {
		t.Fatalf("round 1 = %+v with %d blobs", round1, rig.store.Size())
	}
	round2 := census(t, rig, Options{Execute: true})
	if !round2.Executed || !reflect.DeepEqual(round2.Reaped, []string{orphan}) || rig.store.Size() != 1 {
		t.Fatalf("round 2 = %+v with %d blobs", round2, rig.store.Size())
	}
	if _, ok, _ := rig.store.FindByContent(bg(), "referenced prose"); !ok {
		t.Fatal("the referenced blob was reaped")
	}
	if _, ok, _ := rig.store.GetText(bg(), orphan); ok {
		t.Fatal("the orphan survived the reap")
	}
}

func TestCensusSparesAMarkedBlobLaterReferenced(t *testing.T) {
	t.Parallel()
	rig := newRig()
	pending := mustMint(t, rig.store, "minted for a save in flight")
	if round1 := census(t, rig, Options{}); !reflect.DeepEqual(round1.Marked, []string{pending}) {
		t.Fatalf("round 1 marked %v", round1.Marked)
	}
	rig.hold(t, pending)
	round2 := census(t, rig, Options{Execute: true})
	if len(round2.Reaped) != 0 || len(round2.Marked) != 0 {
		t.Fatalf("round 2 = %+v, want nothing reaped or marked", round2)
	}
	if text, _, _ := rig.store.GetText(bg(), pending); text != "minted for a save in flight" {
		t.Fatal("the referenced blob was lost")
	}
}

func TestCensusIncompleteMarksAndReapsNothingAndNamesEveryReporter(t *testing.T) {
	t.Parallel()
	rig := newRig()
	mustMint(t, rig.store, "orphan under a broken reporter")
	rig.dial.FailHeldBlobs = true
	rep := census(t, rig, Options{Execute: true, Roster: []string{testNotes, testThreads}})
	want := []Reporter{
		{Graph: testNotes, Error: "held_blobs: fixture refuses"},
		{Graph: testThreads, Error: "held_blobs: fixture refuses"},
	}
	if rep.Complete || rep.Executed || len(rep.Marked) != 0 || len(rep.Reaped) != 0 ||
		!reflect.DeepEqual(rep.Reporters, want) {
		t.Fatalf("report = %+v", rep)
	}
	if marks, _ := rig.gc.ReadMarks(bg()); len(marks) != 0 {
		t.Fatalf("an incomplete census wrote marks %v", marks)
	}
}

func TestCensusReportsDanglingReferencesInNumericOrderAndNeverFixesThem(t *testing.T) {
	t.Parallel()
	rig := newRig()
	mustMint(t, rig.store, "only")
	rig.hold(t, "10", "9", "100", "2")
	rep := census(t, rig, Options{})
	if !rep.Complete || !reflect.DeepEqual(rep.Dangling, []string{"2", "9", "10", "100"}) {
		t.Fatalf("report = %+v", rep)
	}
	if rig.store.Size() != 1 {
		t.Fatal("the census altered the store")
	}
}

func TestCensusDistinguishesAnEmptyReportFromNoReport(t *testing.T) {
	t.Parallel()
	r := newRig()
	rep := census(t, r, Options{})
	if !rep.Complete || len(rep.Reporters) != 6 {
		t.Fatalf("report = %+v", rep)
	}
	for _, rp := range rep.Reporters {
		if !rp.OK || rp.Count != 0 {
			t.Fatalf("reporter %+v is not an empty report", rp)
		}
	}
}

func TestCensusOfAnEmptyStoreMarksNothingAndNeverListsCandidates(t *testing.T) {
	t.Parallel()
	r := newRig()
	rep := census(t, r, Options{Execute: true})
	if len(rep.Marked) != 0 || len(rep.Reaped) != 0 || len(rep.Dangling) != 0 {
		t.Fatalf("report = %+v", rep)
	}
	if marks, _ := r.gc.ReadMarks(bg()); len(marks) != 0 {
		t.Fatalf("marks = %v", marks)
	}
}

func TestCensusFirstCompleteRoundMarksButReapsNothingEvenWhenAskedToExecute(t *testing.T) {
	t.Parallel()
	r := newRig()
	id := mustMint(t, r.store, "orphan")
	rep := census(t, r, Options{Execute: true})
	if !rep.Executed || len(rep.Reaped) != 0 || !reflect.DeepEqual(rep.Marked, []string{id}) || r.store.Size() != 1 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestCensusSparesAMarkedOrphanUntilExecuteAndTheReapedLeaveTheMarks(t *testing.T) {
	t.Parallel()
	rig := newRig()
	ident := mustMint(t, rig.store, "orphan")
	census(t, rig, Options{})
	dry := census(t, rig, Options{})
	if dry.Executed || len(dry.Reaped) != 0 || !reflect.DeepEqual(dry.Marked, []string{ident}) || rig.store.Size() != 1 {
		t.Fatalf("dry run = %+v", dry)
	}
	wet := census(t, rig, Options{Execute: true})
	if !reflect.DeepEqual(wet.Reaped, []string{ident}) || len(wet.Marked) != 0 {
		t.Fatalf("wet run = %+v", wet)
	}
	if marks, _ := rig.gc.ReadMarks(bg()); len(marks) != 0 {
		t.Fatalf("marks = %v", marks)
	}
}

func TestCensusLeavesAHeldBlobTheStoreHasUnmarked(t *testing.T) {
	t.Parallel()
	r := newRig()
	id := mustMint(t, r.store, "kept")
	r.hold(t, id)
	rep := census(t, r, Options{})
	if rep.Held != 1 || len(rep.Dangling) != 0 || len(rep.Marked) != 0 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestCensusCountsABlobHeldByTwoGraphsOnce(t *testing.T) {
	t.Parallel()
	r := newRig()
	id := mustMint(t, r.store, "shared")
	r.hold(t, id)
	rep := census(t, r, Options{})
	if rep.Held != 1 {
		t.Fatalf("Held = %d across six graphs reporting one blob, want 1", rep.Held)
	}
}

// failingGc fails the call named.
type failingGc struct {
	GcStore

	fail string
}

func (g failingGc) MaxID(ctx context.Context) (string, bool, error) {
	err := g.err("max")
	if err != nil {
		return "", false, err
	}

	return g.GcStore.MaxID(ctx)
}

func (g failingGc) ListIDsUpTo(ctx context.Context, upTo string) ([]string, error) {
	err := g.err("list")
	if err != nil {
		return nil, err
	}

	return g.GcStore.ListIDsUpTo(ctx, upTo)
}

func (g failingGc) ReadMarks(ctx context.Context) ([]string, error) {
	err := g.err("marks")
	if err != nil {
		return nil, err
	}

	return g.GcStore.ReadMarks(ctx)
}

func (g failingGc) WriteMarks(ctx context.Context, ids []string) error {
	err := g.err("write")
	if err != nil {
		return err
	}

	return g.GcStore.WriteMarks(ctx, ids)
}

func (g failingGc) Reap(ctx context.Context, ids []string) (int, error) {
	err := g.err("reap")
	if err != nil {
		return 0, err
	}

	return g.GcStore.Reap(ctx, ids)
}

var errGcFault = errors.New("gc")

func (g failingGc) err(op string) error {
	if g.fail == op {
		return fmt.Errorf("%w %s", errGcFault, op)
	}

	return nil
}

func TestCensusPassesAStoreFailureThrough(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"max", "list", "marks", "reap", "write"} {
		r := newRig()
		mustMint(t, r.store, "x")
		_, err := RunCensus(bg(), Deps{GC: failingGc{GcStore: r.gc, fail: op}, Dial: r.dial}, Options{Execute: true})
		if err == nil || !strings.Contains(err.Error(), "gc "+op) {
			t.Errorf("%s: err = %v", op, err)
		}
	}
}

func TestCensusReportersFollowTheRosterOrder(t *testing.T) {
	t.Parallel()
	r := newRig()
	rep := census(t, r, Options{Roster: []string{testThreads, testNotes}})
	graphs := make([]string, 0, len(rep.Reporters))
	for _, rp := range rep.Reporters {
		graphs = append(graphs, rp.Graph)
	}
	if !slices.Equal(graphs, []string{testThreads, testNotes}) {
		t.Fatalf("reporters = %v", graphs)
	}
}

const testNotes = "notes"

const testThreads = "threads"
