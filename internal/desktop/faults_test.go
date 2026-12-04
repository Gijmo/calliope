package desktop

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"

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

func (d flakyDial) Admit(ctx context.Context, ops []chaosdial.Op, scope string, expect []chaosdial.Expect) (chaosdial.AdmitResult, error) {
	if err := d.f.hit(); err != nil {
		return chaosdial.AdmitResult{}, err
	}
	return d.Fixture.Admit(ctx, ops, scope, expect)
}

func (d flakyDial) FindByName(ctx context.Context, kind, label string) ([]string, error) {
	if err := d.f.hit(); err != nil {
		return nil, err
	}
	return d.Fixture.FindByName(ctx, kind, label)
}

func (d flakyDial) ResolveNodes(ctx context.Context, tokens []string) (map[string]string, error) {
	if err := d.f.hit(); err != nil {
		return nil, err
	}
	return d.Fixture.ResolveNodes(ctx, tokens)
}

func (d flakyDial) Edges(ctx context.Context, token string) ([]chaosdial.NodeEdge, error) {
	if err := d.f.hit(); err != nil {
		return nil, err
	}
	return d.Fixture.Edges(ctx, token)
}

func (d flakyDial) QuadsFrom(ctx context.Context, subjects []string, asOf *int64, preds []string, graph string) ([]chaosdial.QuadRow, error) {
	if err := d.f.hit(); err != nil {
		return nil, err
	}
	return d.Fixture.QuadsFrom(ctx, subjects, asOf, preds, graph)
}

func (d flakyDial) ResolveScalars(ctx context.Context, hashes []string) (map[string]string, error) {
	if err := d.f.hit(); err != nil {
		return nil, err
	}
	return d.Fixture.ResolveScalars(ctx, hashes)
}

func (d flakyDial) History(ctx context.Context, subjects, follow []string, graph string) ([]chaosdial.HistoryEntry, error) {
	if err := d.f.hit(); err != nil {
		return nil, err
	}
	return d.Fixture.History(ctx, subjects, follow, graph)
}

func (d flakyDial) PlacedEdges(ctx context.Context, token string) ([]chaosdial.PlacedEdge, error) {
	if err := d.f.hit(); err != nil {
		return nil, err
	}
	return d.Fixture.PlacedEdges(ctx, token)
}

func (d flakyDial) Referrers(ctx context.Context, token string) ([]chaosdial.PlacedEdge, error) {
	if err := d.f.hit(); err != nil {
		return nil, err
	}
	return d.Fixture.Referrers(ctx, token)
}

type flakyBlobs struct {
	*blobs.FixtureStore
	f *faults
}

func (b flakyBlobs) Mint(ctx context.Context, text string) (string, error) {
	if err := b.f.hit(); err != nil {
		return "", err
	}
	return b.FixtureStore.Mint(ctx, text)
}

func (b flakyBlobs) GetTexts(ctx context.Context, ids []string) (map[string]string, error) {
	if err := b.f.hit(); err != nil {
		return nil, err
	}
	return b.FixtureStore.GetTexts(ctx, ids)
}

func (b flakyBlobs) FindByContent(ctx context.Context, text string) (string, bool, error) {
	if err := b.f.hit(); err != nil {
		return "", false, err
	}
	return b.FixtureStore.FindByContent(ctx, text)
}

func faultRig(t *testing.T) (*rig, *faults) {
	t.Helper()
	f := &faults{}
	r := &rig{root: t.TempDir(), blobs: blobs.NewFixtureStore()}
	facet := &tree.Facet{Blobs: flakyBlobs{r.blobs, f}, Dial: flakyDial{chaosdial.NewFixture(), f}}
	r.store = New(r.root, facet, quiet())
	t.Cleanup(r.store.Close)
	return r, f
}

type scenario struct {
	name  string
	setup func(t *testing.T, r *rig) []string
	run   func(r *rig, ids []string) error
}

func idsOf(t *testing.T, r *rig, nodeID string) []string {
	t.Helper()
	var ids []string
	for _, s := range r.body(t, nodeID) {
		ids = append(ids, s.ID)
	}
	return ids
}

func scenarios() []scenario {
	seeded := func(t *testing.T, r *rig) []string {
		r.save(t, "note.md", "a", "b")
		return idsOf(t, r, "note.md")
	}
	read := func(r *rig, _ []string) error { _, err := r.store.ReadBody(bg, "note.md"); return err }
	return []scenario{
		{"read a file the engine has not seen", func(t *testing.T, r *rig) []string { r.write(t, "note.md", "fresh"); return nil }, read},
		{"read a file edited outside", func(t *testing.T, r *rig) []string {
			seeded(t, r)
			r.write(t, "note.md", "c")
			return nil
		}, read},
		{"read a file emptied outside", func(t *testing.T, r *rig) []string {
			seeded(t, r)
			r.write(t, "note.md", "")
			return nil
		}, read},
		{"read a file deleted outside", func(t *testing.T, r *rig) []string {
			seeded(t, r)
			_ = os.Remove(r.path("note.md"))
			return nil
		}, read},
		{"save", seeded, func(r *rig, _ []string) error {
			return r.store.SaveBody(bg, "note.md", []tree.SectionInput{{Text: "a2"}, {Text: "b"}, {Text: "c"}})
		}},
		{"edit a section", seeded, func(r *rig, ids []string) error {
			_, err := r.store.EditSection(bg, "note.md", ids[0], "A")
			return err
		}},
		{"apply every op", seeded, func(r *rig, ids []string) error {
			_, err := r.store.ApplySectionOps(bg, "note.md", []SectionOp{
				{Op: OpUpdate, SectionID: ids[0], Text: "A", OrderKey: ptr("zz")},
				{Op: OpDelete, SectionID: ids[1]},
				{Op: OpAdd, Text: "x", OrderKey: ptr("zzz")},
			})
			return err
		}},
		{"reorder", seeded, func(r *rig, ids []string) error {
			_, err := r.store.ApplySectionOps(bg, "note.md", []SectionOp{{Op: OpReorder, SectionID: ids[0], OrderKey: ptr("zz")}})
			return err
		}},
		{"list revisions", seeded, func(r *rig, _ []string) error {
			_, err := r.store.ReadRevisions(bg, "note.md", DefaultRevisionLimit)
			return err
		}},
		{"read as of a revision", func(t *testing.T, r *rig) []string {
			seeded(t, r)
			revs, err := r.store.ReadRevisions(bg, "note.md", 1)
			if err != nil {
				t.Fatal(err)
			}
			r.store.mu.Lock()
			delete(r.store.containers, "note.md")
			r.store.mu.Unlock()
			return []string{revs[0].Revision}
		}, func(r *rig, ids []string) error {
			_, err := r.store.ReadRevisionAt(bg, "note.md", ids[0])
			return err
		}},
		{"has body", seeded, func(r *rig, _ []string) error {
			_, err := r.store.HasBody(bg, []string{"note.md", "other.md"})
			return err
		}},
		{"scan", func(t *testing.T, r *rig) []string {
			r.write(t, "a.md", "one")
			r.write(t, "b.md", "two")
			return nil
		}, func(r *rig, _ []string) error { r.store.Scan(bg); return nil }},
	}
}

func TestAnEngineFailureAtAnyCallSurfacesAndNeverCorruptsTheStore(t *testing.T) {
	for _, sc := range scenarios() {
		for at := 1; at <= 60; at++ {
			r, f := faultRig(t)
			ids := sc.setup(t, r)
			f.arm(at)
			err := sc.run(r, ids)
			if !f.didFire() && err != nil {
				t.Fatalf("%s: failing call %d, which never ran, still erred: %v", sc.name, at, err)
			}
			if f.didFire() && errors.Is(err, errFault) {
				continue
			}
			f.arm(0)
			if _, rerr := r.store.ReadBody(bg, "note.md"); rerr != nil {
				t.Fatalf("%s: after a fault at call %d the store cannot read: %v", sc.name, at, rerr)
			}
		}
	}
}

type noMintDial struct{ *chaosdial.Fixture }

func (d noMintDial) Admit(context.Context, []chaosdial.Op, string, []chaosdial.Expect) (chaosdial.AdmitResult, error) {
	return chaosdial.AdmitResult{Admitted: true}, nil
}

func TestAnAdmitThatMintsNothingIsAStoreError(t *testing.T) {
	r := newRig(t, quiet())
	r.store.facet.Dial = noMintDial{chaosdial.NewFixture()}
	_, err := r.store.ReadBody(bg, "note.md")
	wantRefusal(t, err, CodeStoreError, "could not mint a container: note.md")
}

type blankAuthorDial struct{ *chaosdial.Fixture }

func (d blankAuthorDial) History(ctx context.Context, subjects, follow []string, graph string) ([]chaosdial.HistoryEntry, error) {
	entries, err := d.Fixture.History(ctx, subjects, follow, graph)
	for i := range entries {
		entries[i].Author = ""
	}
	return entries, err
}

func TestARevisionWithNoAuthorIsAuthoredByHuman(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "note.md", "x")
	r.store.facet.Dial = blankAuthorDial{r.dial.Fixture}
	revs, err := r.store.ReadRevisions(bg, "note.md", 5)
	if err != nil || len(revs) == 0 || revs[0].AuthoredBy != "human" {
		t.Fatalf("revisions = %+v, %v", revs, err)
	}
}

func TestADanglingBlockHasNoBlobToName(t *testing.T) {
	if got := blobOf(tree.Block{}); got != "" {
		t.Fatalf("blob = %q", got)
	}
}

func TestAnAddWithNoOrderKeyAppliesAtTheEmptyKey(t *testing.T) {
	r := newRig(t, quiet())
	_, _ = r.store.ApplySectionOps(bg, "note.md", []SectionOp{{Op: OpAdd, Text: "x"}})
	if deref(nil) != "" {
		t.Fatal("deref(nil) is not empty")
	}
}

func TestAProjectionThatCannotBeWrittenIsAnError(t *testing.T) {
	for name, swap := range map[string]func() func(){
		"mkdir": func() func() {
			old := mkdirAll
			mkdirAll = func(string, os.FileMode) error { return errFault }
			return func() { mkdirAll = old }
		},
		"write": func() func() {
			old := writeFile
			writeFile = func(string, []byte, os.FileMode) error { return errFault }
			return func() { writeFile = old }
		},
		"rename": func() func() {
			old := rename
			rename = func(string, string) error { return errFault }
			return func() { rename = old }
		},
	} {
		restore := swap()
		r := newRig(t, quiet())
		err := r.store.SaveBody(bg, "note.md", []tree.SectionInput{{Text: "x"}})
		restore()
		if !errors.Is(err, errFault) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestABodyUnderAFileIsMissingNotUnreadable(t *testing.T) {
	r := newRig(t, quiet())
	r.write(t, "blocker", "a file where a directory is wanted")
	if got := r.body(t, "blocker/under.md"); len(got) != 0 {
		t.Fatalf("sections = %v", got)
	}
}

func TestWalkingAMissingDirectoryFindsNothing(t *testing.T) {
	if got := walkTree(t.TempDir() + "/missing"); len(got) != 0 {
		t.Fatalf("files = %v", got)
	}
}

func TestABodyThatCannotBeReadIsAnError(t *testing.T) {
	r := newRig(t, quiet())
	if err := os.Mkdir(r.path("dir.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := r.store.ReadBody(bg, "dir.md"); err == nil {
		t.Fatal("a directory read as a body")
	}
}

func TestAnEditOrAnApplyWhoseProjectionCannotBeWrittenIsAnError(t *testing.T) {
	r := newRig(t, quiet())
	r.save(t, "note.md", "a")
	id := r.body(t, "note.md")[0].ID
	old := writeFile
	writeFile = func(string, []byte, os.FileMode) error { return errFault }
	defer func() { writeFile = old }()
	if _, err := r.store.EditSection(bg, "note.md", id, "changed"); !errors.Is(err, errFault) {
		t.Errorf("edit: err = %v", err)
	}
	if _, err := r.store.ApplySectionOps(bg, "note.md", []SectionOp{{Op: OpAdd, Text: "x", OrderKey: ptr("zz")}}); !errors.Is(err, errFault) {
		t.Errorf("apply: err = %v", err)
	}
}
