package chaosdial

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/stellar-core-go/mcpclient"
)

func TestAsStrNumberSpellings(t *testing.T) {
	t.Parallel()
	if got := asStr(float32(1.5)); got != "1.5" {
		t.Errorf("float32 = %q", got)
	}
	if got := asStr(json.Number(testAbc)); got != testAbc {
		t.Errorf("a number that does not parse is its text, got %q", got)
	}
	if got := asStr(math.Pow(2, 70)); got != "1180591620717411300000" {
		t.Errorf("a large float = %q", got)
	}
}

func TestAsPlacedOfNothing(t *testing.T) {
	t.Parallel()
	if _, ok := AsPlaced(nil); ok {
		t.Error("AsPlaced(nil) answered a reader")
	}
}

func TestCompactJSONFallsBackToTheValueText(t *testing.T) {
	t.Parallel()
	got := RefusalLike{Code: "c", Detail: "d", Violations: []any{make(chan int)}}.Body().Detail
	if got == "" || got[:2] != "d " {
		t.Errorf("detail = %q", got)
	}
}

func TestTenantScopeReadsTheProcessEnvironmentByDefault(t *testing.T) {
	t.Setenv("CALLIOPE_ISSUES_SCOPE", "issues-x")
	if got := TenantScope(issues2, nil); got != "issues-x" {
		t.Errorf("TenantScope = %q", got)
	}
	if got := TenantScope("unknown", nil); got != "unknown" {
		t.Errorf("an unknown tenant is its own name, got %q", got)
	}
}

func TestFixturePlacedAndQuadReadsDropRetractedFacts(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	mustAdmit(t, fixture, []Op{lit("s", "p", "a"), lit("s", "q", "b"), OpAdd("s", "n", Node("N"))})
	mustAdmit(t, fixture, []Op{OpRemove("s", "p", Literal("a"), ""), OpRemove("s", "n", Node("N"), "")})
	placed, _ := fixture.PlacedEdges(bg(), "s")
	if len(placed) != 1 || placed[0].Predicate != "q" {
		t.Errorf("placed = %+v", placed)
	}
	quads, _ := fixture.QuadsFrom(bg(), []string{"s"}, nil, nil, "")
	if len(quads) != 1 || quads[0].P != ScopeHash("q") {
		t.Errorf("quads = %+v", quads)
	}
	same(t, edges, values(t, fixture, "s"), []string{"b"})
}

func TestFixtureRefusesATypedInstantItCannotRender(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"99999999999999999999", "-62135596800000000"} {
		_, err := NewFixture().Admit(bg(), []Op{OpAdd("s", "p", TypedLiteral(text, testInstant))}, scope, nil)
		wantErr(t, err, CodeBadResult, `fixture: "`+text+`" is not a valid instant literal`)
	}
}

func TestFixtureRefusesATypedRetractThatIsNoLiteral(t *testing.T) {
	t.Parallel()
	_, err := NewFixture().Admit(bg(), []Op{OpRemove("s", "p", TypedLiteral(testNope, testInstant), "")}, scope, nil)
	wantErr(t, err, CodeBadResult, `fixture: "nope" is not a valid instant literal`)
}

func TestFixtureRetractLeavesOtherPredicatesAlone(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "p", "a"), lit("s", "q", "a")})
	mustAdmit(t, f, []Op{OpRemove("s", "p", Literal("a"), "")})
	edges, _ := f.Edges(bg(), "s")
	if len(edges) != 1 || edges[0].Predicate != "q" {
		t.Errorf("edges = %+v", edges)
	}
}

func TestFixtureHeldBlobsOrderEqualLengthIdsByDigits(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	mustAdmit(t, f, []Op{OpAdd("s", "b", Blob("21")), OpAdd("s", "b", Blob("11")), OpAdd("s", "b", Blob("9"))})
	got, _ := f.HeldBlobs(bg(), "")
	same(t, held, got, []string{"9", "11", "21"})
}

func TestFixtureHistoryCountsATransactionOnce(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "p", "a"), lit("s", "q", "b")})
	got, _ := f.History(bg(), []string{"s"}, nil, "")
	if len(got) != 1 || got[0].Tx != 1 {
		t.Errorf("history = %+v", got)
	}
}

func TestFixtureFindByValueNamesASubjectOnce(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "p", "v"), lit("s", "p", "v")})
	mustAdmit(t, f, []Op{lit("s", "q", "v"), lit("t", "p", "v")})
	got, _ := f.FindByValue(bg(), scope, "p", "v")
	same(t, subjects2, got, []string{"s", "t"})
}

func TestShapeFromTextsRefusesAnUnparseableLaterText(t *testing.T) {
	t.Parallel()
	_, err := ShapeFromTexts([]string{"1", "not json"})
	if err == nil {
		t.Error("a bad second text parsed")
	}
}

func errDoor(t *testing.T, err error) *fakeDoor {
	t.Helper()

	return &fakeDoor{t: t, answer: func(string, map[string]any) (mcpclient.Reply, error) { return mcpclient.Reply{}, err }}
}

func rawDoor(t *testing.T, reply mcpclient.Reply) *fakeDoor {
	t.Helper()

	return &fakeDoor{t: t, answer: func(string, map[string]any) (mcpclient.Reply, error) { return reply, nil }}
}

func everyRead(live *Live) map[string]func() error {
	reads := nodeReads(live)
	maps.Copy(reads, historyReads(live))

	return reads
}

func nodeReads(live *Live) map[string]func() error {
	token := hex64("a")

	return map[string]func() error{
		"FindByName": func() error {
			_, err := live.FindByName(bg(), "k", "l")

			return err
		},
		"ResolveNodes": func() error {
			_, err := live.ResolveNodes(bg(), []string{token})

			return err
		},
		"ResolveNodeRefs": func() error {
			_, err := live.ResolveNodeRefs(bg(), []string{token})

			return err
		},
		"ResolveRefsEcho": func() error {
			_, err := live.ResolveRefsEcho(bg(), []string{token})

			return err
		},
		"FindByValue": func() error {
			_, err := live.FindByValue(bg(), "g", "p", "v")

			return err
		},
		"Edges": func() error {
			_, err := live.Edges(bg(), token)

			return err
		},
		"PlacedEdges": func() error {
			_, err := live.PlacedEdges(bg(), token)

			return err
		},
		"Referrers": func() error {
			_, err := live.Referrers(bg(), token)

			return err
		},
		"RegisterGraph": func() error { return live.RegisterGraph(bg(), "g") },
	}
}

func historyReads(live *Live) map[string]func() error {
	token := hex64("a")

	return map[string]func() error{
		"QuadsFrom": func() error {
			_, err := live.QuadsFrom(bg(), []string{token}, nil, nil, "")

			return err
		},
		"ResolveScalars": func() error {
			_, err := live.ResolveScalars(bg(), []string{token})

			return err
		},
		"History": func() error {
			_, err := live.History(bg(), []string{token}, nil, "")

			return err
		},
		"HeldBlobs": func() error {
			_, err := live.HeldBlobs(bg(), "")

			return err
		},
	}
}

func TestLiveReadsReturnATransportFailure(t *testing.T) {
	t.Parallel()
	down := errDown
	for name, read := range everyRead(liveOn(t, errDoor(t, down), nil, false)) {
		err := read()
		if !errors.Is(err, down) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestLiveReadsRefuseAnAnswerThatIsNoJSON(t *testing.T) {
	t.Parallel()
	for _, reply := range []mcpclient.Reply{
		{Structured: []byte("{")},
		{Texts: []string{"{"}},
		{Texts: []string{"1", "{"}},
	} {
		for name, read := range everyRead(liveOn(t, rawDoor(t, reply), nil, false)) {
			err := read()
			if err == nil {
				t.Errorf("%s: an answer that is no JSON was accepted (%+v)", name, reply)
			}
		}
	}
}

func TestLiveAdmitRefusesAnAnswerThatIsNoJSON(t *testing.T) {
	t.Parallel()
	for _, reply := range []mcpclient.Reply{
		{Structured: []byte("{")},
		{Structured: []byte("null"), Texts: []string{"{"}},
	} {
		_, err := liveOn(t, nil, rawDoor(t, reply), false).Admit(bg(), ops1(), "s", nil)
		if err == nil {
			t.Errorf("themis admit accepted %+v", reply)
		}
		_, err = liveOn(t, rawDoor(t, reply), nil, true).Admit(bg(), ops1(), "s", nil)
		if err == nil {
			t.Errorf("direct capture accepted %+v", reply)
		}
	}
}

func TestLiveTxFromAFloatSpelling(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]int64{"5.0": 5, "7": 7} {
		themis := rawDoor(t, mcpclient.Reply{Structured: []byte(`{"admitted":true,"tx":` + text + `}`)})
		res, err := liveOn(t, nil, themis, false).Admit(bg(), ops1(), "s", nil)
		if err != nil || res.Tx == nil || *res.Tx != want {
			t.Errorf("tx %s = %+v, %v", text, res, err)
		}
	}
	themis := rawDoor(t, mcpclient.Reply{Structured: []byte(`{"admitted":true,"tx":1e999}`)})
	res, err := liveOn(t, nil, themis, false).Admit(bg(), ops1(), "s", nil)
	if err != nil || res.Tx != nil {
		t.Errorf("an unreadable tx = %+v, %v", res, err)
	}
}

func TestLiveNodeRefRowsCarryLocationAndOwner(t *testing.T) {
	t.Parallel()
	d, _ := chaosAnswering(t, map[string]any{
		"t1": map[string]any{label2: "L", kind2: "K", ref: "r", "location": "loc", "owner": "me"},
	})
	got, _ := d.ResolveNodeRefs(bg(), []string{"t1"})
	same(t, "rows", got, map[string]NodeRefRow{"t1": {Ref: "r", Label: "L", Kind: "K", Location: "loc", Owner: "me"}})
}

func TestLiveRefsEchoReportsMissing(t *testing.T) {
	t.Parallel()
	d, _ := chaosAnswering(t, map[string]any{refs2: []any{}, missing: []any{testABC, 7}})
	got, err := d.ResolveRefsEcho(bg(), []string{testABC})
	asserts.NoErr(t, err)
	same(t, "echo", got, RefsEcho{Refs: []NodeRefRow{}, Missing: []string{testABC, "7"}})
}

// faulty is a Dial that fails the nth call of a method.
type faulty struct {
	Dial

	find, admit, echo, refs int
	calls                   map[string]int
	noRows                  bool
}

func (f *faulty) FindByName(ctx context.Context, kind, label string) ([]string, error) {
	if f.hit("find", f.find) {
		return nil, errFindDown
	}

	return f.Dial.FindByName(ctx, kind, label)
}

func (f *faulty) Admit(ctx context.Context, ops []Op, sc string, expect []Expect) (AdmitResult, error) {
	if f.hit("admit", f.admit) {
		return AdmitResult{}, errAdmitDown
	}

	return f.Dial.Admit(ctx, ops, sc, expect)
}

func (f *faulty) ResolveRefsEcho(ctx context.Context, refs []string) (RefsEcho, error) {
	if f.hit("echo", f.echo) {
		return RefsEcho{}, errEchoDown
	}

	return f.Dial.ResolveRefsEcho(ctx, refs)
}

func (f *faulty) ResolveNodeRefs(ctx context.Context, tokens []string) (map[string]NodeRefRow, error) {
	if f.noRows {
		return map[string]NodeRefRow{}, nil
	}
	if f.hit(refs2, f.refs) {
		return nil, errRefsDown
	}

	return f.Dial.ResolveNodeRefs(ctx, tokens)
}

func (f *faulty) hit(method string, faultAt int) bool {
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[method]++

	return faultAt != 0 && f.calls[method] == faultAt
}

func TestEnsureNotesRootStopsAtEachFailingCall(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]*faulty{
		"the first find":    {Dial: NewFixture(), find: 1},
		"the mint":          {Dial: NewFixture(), admit: 1},
		"the edge batch":    {Dial: NewFixture(), admit: 2},
		"the settling find": {Dial: NewFixture(), find: 2},
	} {
		_, err := EnsureNotesRoot(bg(), data, scope, silent)
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestEnsureNotesRootLogsToStderrByDefault(t *testing.T) {
	t.Parallel()
	d := &scripted{finds: [][]string{{"bb", "aa"}}}
	got, err := EnsureNotesRoot(bg(), d, scope, nil)
	if err != nil || got != "aa" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestResolveStyxStopsAtEachFailingCall(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]*faulty{
		"the echo":       {echo: 1},
		"the batch":      {refs: 1},
		"the single ask": {refs: 2},
	} {
		c := NewFixture()
		token := mustAdmit(t, c, []Op{OpCreate(testNote, "n")}).Minted[0]
		c.AssignStyx(token, testAlphaBravoCharli)
		data.Dial = c
		_, err := ResolveStyx(bg(), preEchoOf{data}, []string{testAlphaBravoCharli})
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// preEchoOf strips the echoed ref from node-ref rows so the join falls back to a
// single ask.
type preEchoOf struct{ *faulty }

func (p preEchoOf) ResolveNodeRefs(ctx context.Context, tokens []string) (map[string]NodeRefRow, error) {
	rows, err := p.faulty.ResolveNodeRefs(ctx, tokens)
	for token, row := range rows {
		row.Ref = ""
		rows[token] = row
	}

	return rows, err
}

func TestResolveStyxReportsARefTheDictionaryEchoedButCannotResolve(t *testing.T) {
	t.Parallel()
	c := NewFixture()
	token := mustAdmit(t, c, []Op{OpCreate(testNote, "n")}).Minted[0]
	c.AssignStyx(token, testAlphaBravoCharli)
	d := &faulty{Dial: c, noRows: true}
	resolved, err := ResolveStyx(bg(), d, []string{testAlphaBravoCharli})
	asserts.NoErr(t, err)
	same(t, missing, resolved.Missing, []string{testAlphaBravoCharli})
	if len(resolved.Tokens) != 0 {
		t.Errorf("tokens = %v", resolved.Tokens)
	}
}

const testAbc = "abc"

const testABC = "a-b-c"

const testAlphaBravoCharli = "alpha-bravo-charli"

const testNope = "nope"

var errDown = errors.New("down")

var errFindDown = errors.New("find down")

var errAdmitDown = errors.New("admit down")

var errEchoDown = errors.New("echo down")

var errRefsDown = errors.New("refs down")
