package blobs

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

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
	res, err := r.dial.Admit(bg, []chaosdial.Op{chaosdial.OpCreate("Note", "doc")}, "notes", nil)
	if err != nil || len(res.Minted) != 1 {
		t.Fatalf("mint: %v %v", res, err)
	}
	ops := []chaosdial.Op{}
	for _, id := range ids {
		ops = append(ops, chaosdial.OpAdd(res.Minted[0], "tree_content", chaosdial.Blob(id)))
	}
	if _, err := r.dial.Admit(bg, ops, "notes", nil); err != nil {
		t.Fatal(err)
	}
}

func census(t *testing.T, r rig, opts Options) Report {
	t.Helper()
	rep, err := RunCensus(bg, r.deps(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestCensusMarksThenReapsAnOrphanAndNeverTouchesTheReferenced(t *testing.T) {
	r := newRig()
	kept := mustMint(t, r.store, "referenced prose")
	r.hold(t, kept)
	orphan := mustMint(t, r.store, "orphaned by a crashed save")

	round1 := census(t, r, Options{})
	if !round1.Complete || !reflect.DeepEqual(round1.Marked, []string{orphan}) || len(round1.Reaped) != 0 || r.store.Size() != 2 {
		t.Fatalf("round 1 = %+v with %d blobs", round1, r.store.Size())
	}
	round2 := census(t, r, Options{Execute: true})
	if !round2.Executed || !reflect.DeepEqual(round2.Reaped, []string{orphan}) || r.store.Size() != 1 {
		t.Fatalf("round 2 = %+v with %d blobs", round2, r.store.Size())
	}
	if _, ok, _ := r.store.FindByContent(bg, "referenced prose"); !ok {
		t.Fatal("the referenced blob was reaped")
	}
	if _, ok, _ := r.store.GetText(bg, orphan); ok {
		t.Fatal("the orphan survived the reap")
	}
}

func TestCensusSparesAMarkedBlobLaterReferenced(t *testing.T) {
	r := newRig()
	pending := mustMint(t, r.store, "minted for a save in flight")
	if round1 := census(t, r, Options{}); !reflect.DeepEqual(round1.Marked, []string{pending}) {
		t.Fatalf("round 1 marked %v", round1.Marked)
	}
	r.hold(t, pending)
	round2 := census(t, r, Options{Execute: true})
	if len(round2.Reaped) != 0 || len(round2.Marked) != 0 {
		t.Fatalf("round 2 = %+v, want nothing reaped or marked", round2)
	}
	if text, _, _ := r.store.GetText(bg, pending); text != "minted for a save in flight" {
		t.Fatal("the referenced blob was lost")
	}
}

func TestCensusIncompleteMarksAndReapsNothingAndNamesEveryReporter(t *testing.T) {
	r := newRig()
	mustMint(t, r.store, "orphan under a broken reporter")
	r.dial.FailHeldBlobs = true
	rep := census(t, r, Options{Execute: true, Roster: []string{"notes", "threads"}})
	want := []Reporter{
		{Graph: "notes", Error: "held_blobs: fixture refuses"},
		{Graph: "threads", Error: "held_blobs: fixture refuses"},
	}
	if rep.Complete || rep.Executed || len(rep.Marked) != 0 || len(rep.Reaped) != 0 || !reflect.DeepEqual(rep.Reporters, want) {
		t.Fatalf("report = %+v", rep)
	}
	if marks, _ := r.gc.ReadMarks(bg); len(marks) != 0 {
		t.Fatalf("an incomplete census wrote marks %v", marks)
	}
}

func TestCensusReportsDanglingReferencesInNumericOrderAndNeverFixesThem(t *testing.T) {
	r := newRig()
	mustMint(t, r.store, "only")
	r.hold(t, "10", "9", "100", "2")
	rep := census(t, r, Options{})
	if !rep.Complete || !reflect.DeepEqual(rep.Dangling, []string{"2", "9", "10", "100"}) {
		t.Fatalf("report = %+v", rep)
	}
	if r.store.Size() != 1 {
		t.Fatal("the census altered the store")
	}
}

func TestCensusDistinguishesAnEmptyReportFromNoReport(t *testing.T) {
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
	r := newRig()
	rep := census(t, r, Options{Execute: true})
	if len(rep.Marked) != 0 || len(rep.Reaped) != 0 || len(rep.Dangling) != 0 {
		t.Fatalf("report = %+v", rep)
	}
	if marks, _ := r.gc.ReadMarks(bg); len(marks) != 0 {
		t.Fatalf("marks = %v", marks)
	}
}

func TestCensusFirstCompleteRoundMarksButReapsNothingEvenWhenAskedToExecute(t *testing.T) {
	r := newRig()
	id := mustMint(t, r.store, "orphan")
	rep := census(t, r, Options{Execute: true})
	if !rep.Executed || len(rep.Reaped) != 0 || !reflect.DeepEqual(rep.Marked, []string{id}) || r.store.Size() != 1 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestCensusSparesAMarkedOrphanUntilExecuteAndTheReapedLeaveTheMarks(t *testing.T) {
	r := newRig()
	id := mustMint(t, r.store, "orphan")
	census(t, r, Options{})
	dry := census(t, r, Options{})
	if dry.Executed || len(dry.Reaped) != 0 || !reflect.DeepEqual(dry.Marked, []string{id}) || r.store.Size() != 1 {
		t.Fatalf("dry run = %+v", dry)
	}
	wet := census(t, r, Options{Execute: true})
	if !reflect.DeepEqual(wet.Reaped, []string{id}) || len(wet.Marked) != 0 {
		t.Fatalf("wet run = %+v", wet)
	}
	if marks, _ := r.gc.ReadMarks(bg); len(marks) != 0 {
		t.Fatalf("marks = %v", marks)
	}
}

func TestCensusLeavesAHeldBlobTheStoreHasUnmarked(t *testing.T) {
	r := newRig()
	id := mustMint(t, r.store, "kept")
	r.hold(t, id)
	rep := census(t, r, Options{})
	if rep.Held != 1 || len(rep.Dangling) != 0 || len(rep.Marked) != 0 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestCensusCountsABlobHeldByTwoGraphsOnce(t *testing.T) {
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

func (g failingGc) err(op string) error {
	if g.fail == op {
		return errors.New("gc " + op)
	}
	return nil
}

func (g failingGc) MaxID(ctx context.Context) (string, bool, error) {
	if err := g.err("max"); err != nil {
		return "", false, err
	}
	return g.GcStore.MaxID(ctx)
}

func (g failingGc) ListIDsUpTo(ctx context.Context, upTo string) ([]string, error) {
	if err := g.err("list"); err != nil {
		return nil, err
	}
	return g.GcStore.ListIDsUpTo(ctx, upTo)
}

func (g failingGc) ReadMarks(ctx context.Context) ([]string, error) {
	if err := g.err("marks"); err != nil {
		return nil, err
	}
	return g.GcStore.ReadMarks(ctx)
}

func (g failingGc) WriteMarks(ctx context.Context, ids []string) error {
	if err := g.err("write"); err != nil {
		return err
	}
	return g.GcStore.WriteMarks(ctx, ids)
}

func (g failingGc) Reap(ctx context.Context, ids []string) (int, error) {
	if err := g.err("reap"); err != nil {
		return 0, err
	}
	return g.GcStore.Reap(ctx, ids)
}

func TestCensusPassesAStoreFailureThrough(t *testing.T) {
	for _, op := range []string{"max", "list", "marks", "reap", "write"} {
		r := newRig()
		mustMint(t, r.store, "x")
		_, err := RunCensus(bg, Deps{GC: failingGc{GcStore: r.gc, fail: op}, Dial: r.dial}, Options{Execute: true})
		if err == nil || !strings.Contains(err.Error(), "gc "+op) {
			t.Errorf("%s: err = %v", op, err)
		}
	}
}

func TestCensusReportersFollowTheRosterOrder(t *testing.T) {
	r := newRig()
	rep := census(t, r, Options{Roster: []string{"threads", "notes"}})
	graphs := []string{}
	for _, rp := range rep.Reporters {
		graphs = append(graphs, rp.Graph)
	}
	if !slices.Equal(graphs, []string{"threads", "notes"}) {
		t.Fatalf("reporters = %v", graphs)
	}
}
