package notes

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"testing"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/tree"
)

// bMinter is an in-memory prose store: byte-identical text keeps its id, ids
// count from 1 unless preset.
type bMinter struct {
	ids  map[string]string
	next int
}

func newBMinter() *bMinter { return &bMinter{ids: map[string]string{}} }

func (m *bMinter) Mint(_ context.Context, text string) (string, error) {
	if id, ok := m.ids[text]; ok {
		return id, nil
	}
	m.next++
	id := strconv.Itoa(m.next)
	m.ids[text] = id

	return id, nil
}

func (m *bMinter) preset(text, id string) { m.ids[text] = id }

// bRig is a fixture dial with a tag mirror and a prose store, and the helpers
// the delete and suppress tests build notes with.
type bRig struct {
	t    *testing.T
	fx   *chaosdial.Fixture
	tags *FixtureTagStore
	mint *bMinter
}

func newBRig(t *testing.T) *bRig {
	t.Helper()

	return &bRig{t: t, fx: chaosdial.NewFixture(), tags: NewFixtureTagStore(), mint: newBMinter()}
}

func (r *bRig) note(title string, tags []string, parent *string) string {
	r.t.Helper()
	res, err := CreateNote(bg(), r.fx, scope, CreateNoteInput{Title: title, Parent: parent, Tags: tags}, r.tags, nil)
	if err != nil {
		r.t.Fatalf("create %s: %v", title, err)
	}

	return res.NodeID
}

func (r *bRig) edge(from, predicate string, target chaosdial.Target) {
	r.t.Helper()
	res, err := r.fx.Admit(bg(), []chaosdial.Op{chaosdial.OpAdd(from, predicate, target)}, scope, nil)
	if err != nil || !res.Admitted {
		r.t.Fatalf("edge %s %s: %v %+v", from, predicate, err, res)
	}
}

func (r *bRig) mintNode(kind, label string) string {
	r.t.Helper()
	res, err := r.fx.Admit(bg(), []chaosdial.Op{chaosdial.OpCreate(kind, label)}, scope, nil)
	if err != nil || len(res.Minted) != 1 {
		r.t.Fatalf("mint %s: %v %+v", kind, err, res)
	}

	return res.Minted[0]
}

// block gives container a slot holding text and answers the slot and its blob.
func (r *bRig) block(container, text string) (string, string) {
	r.t.Helper()
	blob, err := r.mint.Mint(bg(), text)
	if err != nil {
		r.t.Fatal(err)
	}
	position := "a" + strconv.Itoa(len(r.mint.ids))
	res, err := r.fx.Admit(bg(), tree.BirthOps(container, "slot-"+position, position, tree.ContentFact(blob)), scope, nil)
	if err != nil || len(res.Minted) != 1 {
		r.t.Fatalf("block: %v %+v", err, res)
	}

	return res.Minted[0], blob
}

func (r *bRig) live(ids ...string) bool {
	r.t.Helper()
	for _, id := range ids {
		edges, err := r.fx.Edges(bg(), id)
		if err != nil {
			r.t.Fatal(err)
		}
		if len(edges) == 0 {
			return false
		}
	}

	return true
}

func (r *bRig) suppressed() IDSet {
	r.t.Helper()
	set, err := SuppressedNotes(bg(), r.fx, scope)
	if err != nil {
		r.t.Fatal(err)
	}

	return set
}

func deleteMiss(t *testing.T, err error) *DeleteNotesError {
	t.Helper()
	var miss *DeleteNotesError
	if !errors.As(err, &miss) {
		t.Fatalf("error = %v, want a %T", err, miss)
	}

	return miss
}

func sinkMiss(t *testing.T, err error) *NotesSinkError {
	t.Helper()
	var miss *NotesSinkError
	if !errors.As(err, &miss) {
		t.Fatalf("error = %v, want a %T", err, miss)
	}

	return miss
}

// bareDial is a dial with no placed reads.
type bareDial struct{ chaosdial.Dial }

// graphlessDial is the live shape: placed edges carry no graph.
type graphlessDial struct{ *chaosdial.Fixture }

func (d graphlessDial) PlacedEdges(ctx context.Context, token string) ([]chaosdial.PlacedEdge, error) {
	edges, err := d.Fixture.PlacedEdges(ctx, token)
	for i := range edges {
		edges[i].Graph = ""
	}

	return edges, err
}

func (d graphlessDial) Referrers(ctx context.Context, token string) ([]chaosdial.PlacedEdge, error) {
	edges, err := d.Fixture.Referrers(ctx, token)
	for i := range edges {
		edges[i].Graph = ""
	}

	return edges, err
}

// scriptedDial is a Fixture whose admit answers can be replaced: from the
// refuseFrom-th admit on (1-based, zero never) it refuses with violations, and
// noTx drops the transaction number.
type scriptedDial struct {
	*chaosdial.Fixture

	refuseFrom int
	violations []any
	noTx       bool
	admits     int
	resolves   int
}

func (d *scriptedDial) Admit(
	ctx context.Context,
	ops []chaosdial.Op,
	scope string,
	expect []chaosdial.Expect,
) (chaosdial.AdmitResult, error) {
	d.admits++
	if d.refuseFrom > 0 && d.admits >= d.refuseFrom {
		return chaosdial.AdmitResult{Admitted: false, Minted: []string{}, Violations: d.violations}, nil
	}
	res, err := d.Fixture.Admit(ctx, ops, scope, expect)
	if d.noTx {
		res.Tx = nil
	}

	return res, err
}

func (d *scriptedDial) ResolveNodes(ctx context.Context, tokens []string) (map[string]string, error) {
	d.resolves++

	return d.Fixture.ResolveNodes(ctx, tokens)
}

// sweepFaultsLax is sweepFaults for a run that swallows some faults: a fault may
// answer nil, but never an error that is not errFault.
func sweepFaultsLax(t *testing.T, build func() *chaosdial.Fixture, run func(d *faultDial) error) {
	t.Helper()
	for key := 1; key < 200; key++ {
		d := newFaultDial(build(), key)
		err := run(d)
		if d.calls < key {
			return
		}
		if err != nil && !errors.Is(err, errFault) {
			t.Fatalf("fault at dial call %d: error = %v, want nil or errFault", key, err)
		}
	}
	t.Fatal("sweepFaultsLax: no run completed within 200 dial calls")
}

// nthBodies wraps memBodies, failing its failReadAt-th read (1-based).
type nthBodies struct {
	*memBodies

	failReadAt int
	reads      int
}

func (b *nthBodies) ReadBody(ctx context.Context, node string) ([]tree.Section, error) {
	b.reads++
	if b.reads == b.failReadAt {
		return nil, errFault
	}

	return b.memBodies.ReadBody(ctx, node)
}

func bEq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", what, got, want)
	}
}

// bRichNote is a note carrying every edge kind, in and out, plus a block and tags.
type bRichNote struct {
	a, target, referrer, collection, slot, blob string
}

// rich builds that note; owned also claims it for calliope (a system edge that
// stays after a purge).
func (r *bRig) rich(owned bool) bRichNote {
	r.t.Helper()
	target := r.note("Target", nil, nil)
	arg := r.note("Rich", []string{"Explicit/One", testInline}, nil)
	referrer := r.note("Referrer", nil, nil)
	slot, blob := r.block(arg, "prose with #inline")
	r.edge(arg, "status", chaosdial.Literal("seed"))
	r.edge(arg, testChildof, chaosdial.Node(target))
	r.edge(arg, "supersededBy", chaosdial.Node(target))
	r.edge(referrer, testRelated, chaosdial.Node(arg))
	collection := r.mintNode("Collection", "Collection-1")
	r.edge(collection, "hasMember", chaosdial.Node(arg))
	if owned {
		owner := hex64("c")
		r.fx.Seed("Owner", "calliope", owner)
		r.edge(arg, ownedby, chaosdial.Node(owner))
	}

	return bRichNote{a: arg, target: target, referrer: referrer, collection: collection, slot: slot, blob: blob}
}

// placedPair is a note holding an origin block and another note holding a
// placement of it.
type bPlaced struct {
	a, b, origin, placement string
}

func (r *bRig) placedPair() bPlaced {
	r.t.Helper()
	arg := r.note("Holder", nil, nil)
	buf := r.note("Placer", nil, nil)
	origin, _ := r.block(arg, "origin text")
	res, err := r.fx.Admit(bg(), tree.BirthOps(buf, "place", "a1", tree.RefFact(origin)), scope, nil)
	if err != nil || len(res.Minted) != 1 {
		r.t.Fatalf("placement: %v %+v", err, res)
	}

	return bPlaced{a: arg, b: buf, origin: origin, placement: res.Minted[0]}
}

const testInline = "inline"

const testChildof = "childOf"

const testRelated = "related"
