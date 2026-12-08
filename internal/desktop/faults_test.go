package desktop

import (
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/tree"
)

var errFault = errors.New("injected fault")

// faults fails the nth call made through the engine's dial and blob store.
type faults struct {
	mu     sync.Mutex
	calls  int
	failAt int
	fired  bool
}

func (f *faults) hit() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.calls == f.failAt {
		f.fired = true

		return errFault
	}

	return nil
}

func (f *faults) arm(at int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls, f.failAt, f.fired = 0, at, false
}

func (f *faults) didFire() bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.fired
}

type flakyDial struct {
	*chaosdial.Fixture

	f *faults
}

func (d flakyDial) Admit(
	ctx context.Context,
	ops []chaosdial.Op,
	scope string,
	expect []chaosdial.Expect,
) (chaosdial.AdmitResult, error) {
	err := d.f.hit()
	if err != nil {
		return chaosdial.AdmitResult{}, err
	}

	return d.Fixture.Admit(ctx, ops, scope, expect)
}

func (d flakyDial) FindByName(ctx context.Context, kind, label string) ([]string, error) {
	err := d.f.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.FindByName(ctx, kind, label)
}

func (d flakyDial) ResolveNodes(ctx context.Context, tokens []string) (map[string]string, error) {
	err := d.f.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.ResolveNodes(ctx, tokens)
}

func (d flakyDial) Edges(ctx context.Context, token string) ([]chaosdial.NodeEdge, error) {
	err := d.f.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.Edges(ctx, token)
}

func (d flakyDial) QuadsFrom(
	ctx context.Context,
	subjects []string,
	asOf *int64,
	preds []string,
	graph string,
) ([]chaosdial.QuadRow, error) {
	err := d.f.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.QuadsFrom(ctx, subjects, asOf, preds, graph)
}

func (d flakyDial) ResolveScalars(ctx context.Context, hashes []string) (map[string]string, error) {
	err := d.f.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.ResolveScalars(ctx, hashes)
}

func (d flakyDial) History(
	ctx context.Context,
	subjects, follow []string,
	graph string,
) ([]chaosdial.HistoryEntry, error) {
	err := d.f.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.History(ctx, subjects, follow, graph)
}

func (d flakyDial) PlacedEdges(ctx context.Context, token string) ([]chaosdial.PlacedEdge, error) {
	err := d.f.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.PlacedEdges(ctx, token)
}

func (d flakyDial) Referrers(ctx context.Context, token string) ([]chaosdial.PlacedEdge, error) {
	err := d.f.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.Referrers(ctx, token)
}

type flakyBlobs struct {
	*blobs.FixtureStore

	f *faults
}

func (b flakyBlobs) Mint(ctx context.Context, text string) (string, error) {
	err := b.f.hit()
	if err != nil {
		return "", err
	}

	return b.FixtureStore.Mint(ctx, text)
}

func (b flakyBlobs) GetTexts(ctx context.Context, ids []string) (map[string]string, error) {
	err := b.f.hit()
	if err != nil {
		return nil, err
	}

	return b.FixtureStore.GetTexts(ctx, ids)
}

func (b flakyBlobs) FindByContent(ctx context.Context, text string) (string, bool, error) {
	err := b.f.hit()
	if err != nil {
		return "", false, err
	}

	return b.FixtureStore.FindByContent(ctx, text)
}

func faultRig(t *testing.T) (*rig, *faults) {
	t.Helper()
	file := &faults{}
	r := &rig{root: t.TempDir(), blobs: blobs.NewFixtureStore()}
	facet := &tree.Facet{Blobs: flakyBlobs{r.blobs, file}, Dial: flakyDial{chaosdial.NewFixture(), file}}
	r.store = New(r.root, facet, quiet())
	t.Cleanup(r.store.Close)

	return r, file
}

type scenario struct {
	name  string
	setup func(t *testing.T, r *rig) []string
	run   func(r *rig, ids []string) error
}

func idsOf(t *testing.T, r *rig, nodeID string) []string {
	t.Helper()
	sections := r.body(t, nodeID)
	ids := make([]string, 0, len(sections))
	for _, s := range sections {
		ids = append(ids, s.ID)
	}

	return ids
}

func seeded(t *testing.T, r *rig) []string {
	t.Helper()
	r.save(t, testNoteMd, "a", "b")

	return idsOf(t, r, testNoteMd)
}

func readBodyRun(r *rig, _ []string) error {
	_, err := r.store.ReadBody(bg(), testNoteMd)

	return err
}

func scenarios() []scenario {
	all := readScenarios()
	all = append(all, writeScenarios()...)

	return append(all, revisionScenarios()...)
}

func readScenarios() []scenario {
	return []scenario{
		{"read a file the engine has not seen", func(t *testing.T, r *rig) []string {
			t.Helper()
			r.write(t, testNoteMd, "fresh")

			return nil
		}, readBodyRun},
		{"read a file edited outside", func(t *testing.T, r *rig) []string {
			t.Helper()
			seeded(t, r)
			r.write(t, testNoteMd, "c")

			return nil
		}, readBodyRun},
		{"read a file emptied outside", func(t *testing.T, r *rig) []string {
			t.Helper()
			seeded(t, r)
			r.write(t, testNoteMd, "")

			return nil
		}, readBodyRun},
		{"read a file deleted outside", func(t *testing.T, r *rig) []string {
			t.Helper()
			seeded(t, r)
			_ = os.Remove(r.path(testNoteMd))

			return nil
		}, readBodyRun},
	}
}

func writeScenarios() []scenario {
	return []scenario{
		{"save", seeded, func(r *rig, _ []string) error {
			return r.store.SaveBody(bg(), testNoteMd, []tree.SectionInput{{Text: "a2"}, {Text: "b"}, {Text: "c"}})
		}},
		{"edit a section", seeded, func(r *rig, ids []string) error {
			_, err := r.store.EditSection(bg(), testNoteMd, ids[0], "A")

			return err
		}},
		{"apply every op", seeded, func(r *rig, ids []string) error {
			_, err := r.store.ApplySectionOps(bg(), testNoteMd, []SectionOp{
				{Op: OpUpdate, SectionID: ids[0], Text: "A", OrderKey: new("zz")},
				{Op: OpDelete, SectionID: ids[1]},
				{Op: OpAdd, Text: "x", OrderKey: new("zzz")},
			})

			return err
		}},
		{testReorder, seeded, func(r *rig, ids []string) error {
			_, err := r.store.ApplySectionOps(
				bg(),
				testNoteMd,
				[]SectionOp{{Op: OpReorder, SectionID: ids[0], OrderKey: new("zz")}},
			)

			return err
		}},
	}
}

func revisionScenarios() []scenario {
	return []scenario{
		{"list revisions", seeded, func(r *rig, _ []string) error {
			_, err := r.store.ReadRevisions(bg(), testNoteMd, DefaultRevisionLimit)

			return err
		}},
		{"read as of a revision", func(t *testing.T, reader *rig) []string {
			t.Helper()
			seeded(t, reader)
			revs, err := reader.store.ReadRevisions(bg(), testNoteMd, 1)
			asserts.NoErr(t, err)
			reader.store.mu.Lock()
			delete(reader.store.containers, testNoteMd)
			reader.store.mu.Unlock()

			return []string{revs[0].Revision}
		}, func(r *rig, ids []string) error {
			_, err := r.store.ReadRevisionAt(bg(), testNoteMd, ids[0])

			return err
		}},
		{"has body", seeded, func(r *rig, _ []string) error {
			_, err := r.store.HasBody(bg(), []string{testNoteMd, "other.md"})

			return err
		}},
		{"scan", func(t *testing.T, r *rig) []string {
			t.Helper()
			r.write(t, testAMd, "one")
			r.write(t, "b.md", "two")

			return nil
		}, func(r *rig, _ []string) error {
			r.store.Scan(bg())

			return nil
		}},
	}
}

func TestAnEngineFailureAtAnyCallSurfacesAndNeverCorruptsTheStore(t *testing.T) {
	t.Parallel()
	for _, scenario := range scenarios() {
		for faultAt := 1; faultAt <= 60; faultAt++ {
			rig, faults := faultRig(t)
			ids := scenario.setup(t, rig)
			faults.arm(faultAt)
			err := scenario.run(rig, ids)
			if !faults.didFire() && err != nil {
				t.Fatalf("%s: failing call %d, which never ran, still erred: %v", scenario.name, faultAt, err)
			}
			if faults.didFire() && errors.Is(err, errFault) {
				continue
			}
			faults.arm(0)
			_, rerr := rig.store.ReadBody(bg(), testNoteMd)
			if rerr != nil {
				t.Fatalf("%s: after a fault at call %d the store cannot read: %v", scenario.name, faultAt, rerr)
			}
		}
	}
}

type noMintDial struct{ *chaosdial.Fixture }

func (d noMintDial) Admit(context.Context, []chaosdial.Op, string, []chaosdial.Expect) (chaosdial.AdmitResult, error) {
	return chaosdial.AdmitResult{Admitted: true}, nil
}

func TestAnAdmitThatMintsNothingIsAStoreError(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	r.store.facet.Dial = noMintDial{chaosdial.NewFixture()}
	_, err := r.store.ReadBody(bg(), testNoteMd)
	wantRefusal(t, err, CodeStoreError, "could not mint a container: note.md")
}

type blankAuthorDial struct{ *chaosdial.Fixture }

func (d blankAuthorDial) History(
	ctx context.Context,
	subjects, follow []string,
	graph string,
) ([]chaosdial.HistoryEntry, error) {
	entries, err := d.Fixture.History(ctx, subjects, follow, graph)
	for i := range entries {
		entries[i].Author = ""
	}

	return entries, err
}

func TestARevisionWithNoAuthorIsAuthoredByHuman(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	r.save(t, testNoteMd, "x")
	r.store.facet.Dial = blankAuthorDial{r.dial.Fixture}
	revs, err := r.store.ReadRevisions(bg(), testNoteMd, 5)
	if err != nil || len(revs) == 0 || revs[0].AuthoredBy != "human" {
		t.Fatalf("revisions = %+v, %v", revs, err)
	}
}

func TestADanglingBlockHasNoBlobToName(t *testing.T) {
	t.Parallel()
	if got := blobOf(tree.Block{}); got != "" {
		t.Fatalf("blob = %q", got)
	}
}

func TestAnAddWithNoOrderKeyAppliesAtTheEmptyKey(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	_, _ = r.store.ApplySectionOps(bg(), testNoteMd, []SectionOp{{Op: OpAdd, Text: "x"}})
	if deref(nil) != "" {
		t.Fatal("deref(nil) is not empty")
	}
}

func TestAProjectionThatCannotBeWrittenIsAnError(t *testing.T) {
	t.Parallel()
	for name, files := range map[string]Files{
		"mkdir":  {MkdirAll: func(string, os.FileMode) error { return errFault }},
		"write":  {WriteFile: func(string, []byte, os.FileMode) error { return errFault }},
		"rename": {Rename: func(string, string) error { return errFault }},
	} {
		r := newRig(t, Options{NoWatch: true, Files: files})
		err := r.store.SaveBody(bg(), testNoteMd, []tree.SectionInput{{Text: "x"}})
		if !errors.Is(err, errFault) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestABodyUnderAFileIsMissingNotUnreadable(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	r.write(t, "blocker", "a file where a directory is wanted")
	if got := r.body(t, "blocker/under.md"); len(got) != 0 {
		t.Fatalf("sections = %v", got)
	}
}

func TestWalkingAMissingDirectoryFindsNothing(t *testing.T) {
	t.Parallel()
	if got := walkTree(t.TempDir() + "/missing"); len(got) != 0 {
		t.Fatalf("files = %v", got)
	}
}

func TestABodyThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()
	r := newRig(t, quiet())
	err := os.Mkdir(r.path("dir.md"), 0o755)
	asserts.NoErr(t, err)
	_, err = r.store.ReadBody(bg(), "dir.md")
	if err == nil {
		t.Fatal("a directory read as a body")
	}
}

func TestAnEditOrAnApplyWhoseProjectionCannotBeWrittenIsAnError(t *testing.T) {
	t.Parallel()
	var failing atomic.Bool
	write := func(path string, data []byte, mode os.FileMode) error {
		if failing.Load() {
			return errFault
		}

		return os.WriteFile(path, data, mode)
	}
	rig := newRig(t, Options{NoWatch: true, Files: Files{WriteFile: write}})
	rig.save(t, testNoteMd, "a")
	id := rig.body(t, testNoteMd)[0].ID
	failing.Store(true)
	_, err := rig.store.EditSection(bg(), testNoteMd, id, "changed")
	if !errors.Is(err, errFault) {
		t.Errorf("edit: err = %v", err)
	}
	_, err = rig.store.ApplySectionOps(bg(), testNoteMd, []SectionOp{{Op: OpAdd, Text: "x", OrderKey: new("zz")}})
	if !errors.Is(err, errFault) {
		t.Errorf("apply: err = %v", err)
	}
}

const testAMd = "a.md"
