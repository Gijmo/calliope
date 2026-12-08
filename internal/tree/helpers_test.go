package tree

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func bg() context.Context { return context.Background() }

const fallback = "￿"

type quadCall struct {
	subjects []string
	asOf     *int64
	preds    []string
}

type admitFunc func(
	ctx context.Context,
	ops []chaosdial.Op,
	scope string,
	expect []chaosdial.Expect,
) (chaosdial.AdmitResult, error)

// spy is a Fixture that records what each read asks of the dial and lets a test
// replace an answer.
type spy struct {
	*chaosdial.Fixture

	mu sync.Mutex

	expects     [][]chaosdial.Expect
	admit       admitFunc
	quads       []quadCall
	scalars     [][]string
	histories   [][2][]string
	referred    []string
	edgeCalls   int
	unresolved  bool
	historyStub func(subjects []string) []chaosdial.HistoryEntry
	placed      []chaosdial.PlacedEdge
	placedSet   bool
}

func newSpy() *spy { return &spy{Fixture: chaosdial.NewFixture()} }

func (s *spy) Admit(
	ctx context.Context,
	ops []chaosdial.Op,
	scope string,
	expect []chaosdial.Expect,
) (chaosdial.AdmitResult, error) {
	s.mu.Lock()
	s.expects = append(s.expects, expect)
	override := s.admit
	s.mu.Unlock()
	if override != nil {
		return override(ctx, ops, scope, expect)
	}

	return s.Fixture.Admit(ctx, ops, scope, expect)
}

func (s *spy) Edges(ctx context.Context, token string) ([]chaosdial.NodeEdge, error) {
	s.mu.Lock()
	s.edgeCalls++
	s.mu.Unlock()

	return s.Fixture.Edges(ctx, token)
}

func (s *spy) QuadsFrom(
	ctx context.Context,
	subjects []string,
	asOfTx *int64,
	preds []string,
	graph string,
) ([]chaosdial.QuadRow, error) {
	s.mu.Lock()
	s.quads = append(s.quads, quadCall{subjects: slices.Clone(subjects), asOf: asOfTx, preds: slices.Clone(preds)})
	s.mu.Unlock()

	return s.Fixture.QuadsFrom(ctx, subjects, asOfTx, preds, graph)
}

func (s *spy) ResolveScalars(ctx context.Context, hashes []string) (map[string]string, error) {
	s.mu.Lock()
	s.scalars = append(s.scalars, slices.Clone(hashes))
	s.mu.Unlock()
	if s.unresolved {
		return map[string]string{}, nil
	}

	return s.Fixture.ResolveScalars(ctx, hashes)
}

func (s *spy) History(ctx context.Context, subjects, follow []string, graph string) ([]chaosdial.HistoryEntry, error) {
	s.mu.Lock()
	s.histories = append(s.histories, [2][]string{slices.Clone(subjects), slices.Clone(follow)})
	s.mu.Unlock()
	if s.historyStub != nil {
		return s.historyStub(subjects), nil
	}

	return s.Fixture.History(ctx, subjects, follow, graph)
}

func (s *spy) Referrers(ctx context.Context, token string) ([]chaosdial.PlacedEdge, error) {
	s.mu.Lock()
	s.referred = append(s.referred, token)
	s.mu.Unlock()

	return s.Fixture.Referrers(ctx, token)
}

func (s *spy) PlacedEdges(ctx context.Context, token string) ([]chaosdial.PlacedEdge, error) {
	if !s.placedSet {
		return s.Fixture.PlacedEdges(ctx, token)
	}
	out := []chaosdial.PlacedEdge{}
	for _, e := range s.placed {
		if e.Subject == token {
			out = append(out, e)
		}
	}

	return out, nil
}

func (s *spy) realAdmit(
	ctx context.Context,
	ops []chaosdial.Op,
	scope string,
	expect []chaosdial.Expect,
) (chaosdial.AdmitResult, error) {
	return s.Fixture.Admit(ctx, ops, scope, expect)
}

func (s *spy) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.quads, s.scalars, s.histories, s.referred = nil, nil, nil, nil
}

func (s *spy) lastScope(t *testing.T) string {
	t.Helper()
	if len(s.Admits) == 0 {
		t.Fatal("no admit yet")
	}

	return s.Admits[len(s.Admits)-1].Scope
}

func (s *spy) lastOps() []chaosdial.Op { return s.Admits[len(s.Admits)-1].Ops }

func (s *spy) lastExpects() []chaosdial.Expect { return s.expects[len(s.expects)-1] }

func (s *spy) lastTx() int64 { return s.FactLog[len(s.FactLog)-1].Tx }

// plainDial is a Dial that cannot say where an edge lives.
type plainDial struct{ chaosdial.Dial }

// everywhere is a prose store that answers a text for every id it is asked
// about and records the ids: a read must never lean on the store to say no.
type everywhere struct {
	*blobs.FixtureStore

	fetched [][]string
}

func (e *everywhere) GetTexts(_ context.Context, ids []string) (map[string]string, error) {
	e.fetched = append(e.fetched, slices.Clone(ids))
	out := map[string]string{}
	for _, id := range ids {
		out[id] = "x"
	}

	return out, nil
}

// counting is a prose store that counts its batched fetches.
type counting struct {
	*blobs.FixtureStore

	fetches int
}

func (c *counting) GetTexts(ctx context.Context, ids []string) (map[string]string, error) {
	c.fetches++

	return c.FixtureStore.GetTexts(ctx, ids)
}

type rig struct {
	t     *testing.T
	dial  *spy
	blobs *blobs.FixtureStore
	facet *Facet
}

func newRig(t *testing.T) *rig {
	t.Helper()
	d, b := newSpy(), blobs.NewFixtureStore()

	return &rig{t: t, dial: d, blobs: b, facet: &Facet{Blobs: b, Dial: d}}
}

// note mints a Note container and answers its token; tenant names the scope.
func (r *rig) note(label string, tenant ...string) string {
	r.t.Helper()
	scope := testNotes
	if len(tenant) > 0 {
		scope = tenant[0]
	}
	res, err := r.dial.Admit(bg(), []chaosdial.Op{chaosdial.OpCreate("Note", label)}, scope, nil)
	if err != nil || len(res.Minted) != 1 {
		r.t.Fatalf("mint %s: %v %v", label, res, err)
	}

	return res.Minted[0]
}

func (r *rig) write(container string, ops []Op, tenant ...string) WriteResult {
	r.t.Helper()

	return r.writeCtx(bg(), container, ops, tenant...)
}

func (r *rig) writeCtx(ctx context.Context, container string, ops []Op, tenant ...string) WriteResult {
	r.t.Helper()
	t := ""
	if len(tenant) > 0 {
		t = tenant[0]
	}
	res, err := WriteContainer(ctx, r.facet, container, ops, t)
	if err != nil {
		r.t.Fatalf("WriteContainer: %v", err)
	}

	return res
}

// withBlock is a container holding one block of text at a0, and the block's
// slot.
func (r *rig) withBlock(label, text string) (string, string) {
	r.t.Helper()
	c := r.note(label)

	return c, r.write(c, []Op{add(text, "a0")}).Minted[0]
}

// place places origin in container and answers the placement slot.
func (r *rig) place(container, origin, position string, tenant ...string) string {
	r.t.Helper()

	return r.write(container, []Op{addRef(origin, position)}, tenant...).Minted[0]
}

func (r *rig) read(container string, opts ReadOpts) ReadResult {
	r.t.Helper()
	res, err := ReadContainer(bg(), r.facet, container, opts)
	if err != nil {
		r.t.Fatalf("ReadContainer: %v", err)
	}

	return res
}

func (r *rig) block(container, slot string) Block {
	r.t.Helper()
	for _, b := range r.read(container, ReadOpts{}).Blocks {
		if b.Slot == slot {
			return b
		}
	}
	r.t.Fatalf("no block %s in %s", slot, container)

	return Block{}
}

func (r *rig) tree(container string) []Slot {
	r.t.Helper()
	slots, err := ReadTree(bg(), r.dial, container, false)
	if err != nil {
		r.t.Fatalf("ReadTree: %v", err)
	}

	return slots
}

// seed lays blocks of the given texts at the given positions.
func (r *rig) seed(container string, tag string, positions ...string) {
	r.t.Helper()
	if len(positions) == 0 {
		return
	}
	ops := []Op{}
	for i, p := range positions {
		ops = append(ops, add(tag+string(rune('0'+i)), p))
	}
	r.write(container, ops)
}

func add(text, position string) Op { return Op{Kind: KindAdd, Text: text, Position: position} }

func addFacts(text, position string, facts ...SlotFact) Op {
	return Op{Kind: KindAdd, Text: text, Position: position, Facts: facts}
}

func addRef(origin, position string) Op {
	return Op{Kind: KindAdd, Ref: new(origin), Position: position}
}

func update(slot, old, text string, facts ...SlotFact) Op {
	return Op{Kind: KindUpdate, Slot: slot, OldBlobID: old, Text: text, Facts: facts}
}

func reorder(slot, oldPos, pos string) Op {
	return Op{Kind: KindReorder, Slot: slot, OldPosition: oldPos, Position: pos}
}

func remove(slot, position, blob string) Op {
	return Op{Kind: KindRemove, Slot: slot, Position: position, BlobID: blob}
}

func lit(predicate, value string) SlotFact { return LiteralFact(predicate, value) }

func nodeFact(predicate, token string) SlotFact {
	return SlotFact{Predicate: predicate, Node: new(token)}
}

func blobOf(t *testing.T, slot Slot) string {
	t.Helper()
	if slot.BlobID == nil {
		t.Fatalf("slot %s is dangling", slot.Slot)
	}

	return *slot.BlobID
}

func deref(p *string) string {
	if p == nil {
		return "<nil>"
	}

	return *p
}

func texts(blocks []Block) []string {
	out := make([]string, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, deref(b.Text))
	}

	return out
}

func positions(blocks []Block) []string {
	out := make([]string, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, b.Position)
	}

	return out
}

func eq(t *testing.T, got, want any, what string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %#v\nwant %#v", what, got, want)
	}
}

func noErr(t *testing.T, err error) {
	t.Helper()
	asserts.NoErr(t, err)
}

func hasSub(t *testing.T, err error, sub string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), sub) {
		t.Fatalf("err = %v, want one containing %q", err, sub)
	}
}

func asCode(t *testing.T, err error, code string) *chaosdial.Error {
	t.Helper()
	var ce *chaosdial.Error
	if !errors.As(err, &ce) || ce.Code != code {
		t.Fatalf("err = %v, want a chaos error of code %s", err, code)
	}

	return ce
}

func placementCode(t *testing.T, err error, code string) *PlacementError {
	t.Helper()
	var pe *PlacementError
	if !errors.As(err, &pe) || pe.Code != code {
		t.Fatalf("err = %v, want a placement refusal of code %s", err, code)
	}

	return pe
}

func heldBlobExpect(s, blob string) chaosdial.Expect {
	return chaosdial.ExpectHeldBlob(s, PredContent, blob)
}

func heldNodeExpect(s, node string) chaosdial.Expect {
	return chaosdial.Expect{S: s, Predicate: PredRef, Held: []chaosdial.Held{chaosdial.HeldNode(node)}}
}

func heldLiteralExpect(s, v string) chaosdial.Expect {
	return chaosdial.Expect{S: s, Predicate: PredPosition, Held: []chaosdial.Held{chaosdial.HeldLiteral(v)}}
}

func sorted(xs []string) []string {
	out := slices.Clone(xs)
	slices.Sort(out)

	return out
}

func factsOf(t *testing.T, r *rig, container string) []BlockFact {
	t.Helper()

	return r.read(container, ReadOpts{Facts: true}).Blocks[0].Facts
}

// withoutTx drops the transaction from an admit answer: a gate that names none.
func withoutTx(next admitFunc) admitFunc {
	return func(
		ctx context.Context,
		ops []chaosdial.Op,
		scope string,
		expect []chaosdial.Expect,
	) (chaosdial.AdmitResult, error) {
		res, err := next(ctx, ops, scope, expect)
		res.Tx = nil

		return res, err
	}
}
