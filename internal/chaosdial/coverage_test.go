package chaosdial

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"

	"git.notusmi.com/rob/stellar-core-go/mcpclient"
)

func TestAsStrNumberSpellings(t *testing.T) {
	if got := asStr(float32(1.5)); got != "1.5" {
		t.Errorf("float32 = %q", got)
	}
	if got := asStr(json.Number("abc")); got != "abc" {
		t.Errorf("a number that does not parse is its text, got %q", got)
	}
	if got := asStr(math.Pow(2, 70)); got != "1180591620717411300000" {
		t.Errorf("a large float = %q", got)
	}
}

func TestAsPlacedOfNothing(t *testing.T) {
	if _, ok := AsPlaced(nil); ok {
		t.Error("AsPlaced(nil) answered a reader")
	}
}

func TestCompactJSONFallsBackToTheValueText(t *testing.T) {
	got := RefusalLike{Code: "c", Detail: "d", Violations: []any{make(chan int)}}.Body().Detail
	if got == "" || got[:2] != "d " {
		t.Errorf("detail = %q", got)
	}
}

func TestTenantScopeReadsTheProcessEnvironmentByDefault(t *testing.T) {
	t.Setenv("CALLIOPE_ISSUES_SCOPE", "issues-x")
	if got := TenantScope("issues", nil); got != "issues-x" {
		t.Errorf("TenantScope = %q", got)
	}
	if got := TenantScope("unknown", nil); got != "unknown" {
		t.Errorf("an unknown tenant is its own name, got %q", got)
	}
}

func TestFixturePlacedAndQuadReadsDropRetractedFacts(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "p", "a"), lit("s", "q", "b"), OpAdd("s", "n", Node("N"))})
	mustAdmit(t, f, []Op{OpRemove("s", "p", Literal("a"), ""), OpRemove("s", "n", Node("N"), "")})
	placed, _ := f.PlacedEdges(bg, "s")
	if len(placed) != 1 || placed[0].Predicate != "q" {
		t.Errorf("placed = %+v", placed)
	}
	quads, _ := f.QuadsFrom(bg, []string{"s"}, nil, nil, "")
	if len(quads) != 1 || quads[0].P != ScopeHash("q") {
		t.Errorf("quads = %+v", quads)
	}
	same(t, "edges", values(t, f, "s"), []string{"b"})
}

func TestFixtureRefusesATypedInstantItCannotRender(t *testing.T) {
	for _, text := range []string{"99999999999999999999", "-62135596800000000"} {
		_, err := NewFixture().Admit(bg, []Op{OpAdd("s", "p", TypedLiteral(text, "instant"))}, scope, nil)
		wantErr(t, err, CodeBadResult, `fixture: "`+text+`" is not a valid instant literal`)
	}
}

func TestFixtureRefusesATypedRetractThatIsNoLiteral(t *testing.T) {
	_, err := NewFixture().Admit(bg, []Op{OpRemove("s", "p", TypedLiteral("nope", "instant"), "")}, scope, nil)
	wantErr(t, err, CodeBadResult, `fixture: "nope" is not a valid instant literal`)
}

func TestFixtureRetractLeavesOtherPredicatesAlone(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "p", "a"), lit("s", "q", "a")})
	mustAdmit(t, f, []Op{OpRemove("s", "p", Literal("a"), "")})
	edges, _ := f.Edges(bg, "s")
	if len(edges) != 1 || edges[0].Predicate != "q" {
		t.Errorf("edges = %+v", edges)
	}
}

func TestFixtureHeldBlobsOrderEqualLengthIdsByDigits(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{OpAdd("s", "b", Blob("21")), OpAdd("s", "b", Blob("11")), OpAdd("s", "b", Blob("9"))})
	got, _ := f.HeldBlobs(bg, "")
	same(t, "held", got, []string{"9", "11", "21"})
}

func TestFixtureHistoryCountsATransactionOnce(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "p", "a"), lit("s", "q", "b")})
	got, _ := f.History(bg, []string{"s"}, nil, "")
	if len(got) != 1 || got[0].Tx != 1 {
		t.Errorf("history = %+v", got)
	}
}

func TestFixtureFindByValueNamesASubjectOnce(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "p", "v"), lit("s", "p", "v")})
	mustAdmit(t, f, []Op{lit("s", "q", "v"), lit("t", "p", "v")})
	got, _ := f.FindByValue(bg, scope, "p", "v")
	same(t, "subjects", got, []string{"s", "t"})
}

func TestShapeFromTextsRefusesAnUnparseableLaterText(t *testing.T) {
	if _, err := ShapeFromTexts([]string{"1", "not json"}); err == nil {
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

func everyRead(d *Live) map[string]func() error {
	token := hex64("a")
	return map[string]func() error{
		"FindByName":      func() error { _, err := d.FindByName(bg, "k", "l"); return err },
		"ResolveNodes":    func() error { _, err := d.ResolveNodes(bg, []string{token}); return err },
		"ResolveNodeRefs": func() error { _, err := d.ResolveNodeRefs(bg, []string{token}); return err },
		"ResolveRefsEcho": func() error { _, err := d.ResolveRefsEcho(bg, []string{token}); return err },
		"FindByValue":     func() error { _, err := d.FindByValue(bg, "g", "p", "v"); return err },
		"Edges":           func() error { _, err := d.Edges(bg, token); return err },
		"PlacedEdges":     func() error { _, err := d.PlacedEdges(bg, token); return err },
		"Referrers":       func() error { _, err := d.Referrers(bg, token); return err },
		"RegisterGraph":   func() error { return d.RegisterGraph(bg, "g") },
		"QuadsFrom":       func() error { _, err := d.QuadsFrom(bg, []string{token}, nil, nil, ""); return err },
		"ResolveScalars":  func() error { _, err := d.ResolveScalars(bg, []string{token}); return err },
		"History":         func() error { _, err := d.History(bg, []string{token}, nil, ""); return err },
		"HeldBlobs":       func() error { _, err := d.HeldBlobs(bg, ""); return err },
	}
}

func TestLiveReadsReturnATransportFailure(t *testing.T) {
	down := errors.New("down")
	for name, read := range everyRead(liveOn(t, errDoor(t, down), nil, false)) {
		if err := read(); !errors.Is(err, down) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestLiveReadsRefuseAnAnswerThatIsNoJSON(t *testing.T) {
	for _, reply := range []mcpclient.Reply{
		{Structured: []byte("{")},
		{Texts: []string{"{"}},
		{Texts: []string{"1", "{"}},
	} {
		for name, read := range everyRead(liveOn(t, rawDoor(t, reply), nil, false)) {
			if err := read(); err == nil {
				t.Errorf("%s: an answer that is no JSON was accepted (%+v)", name, reply)
			}
		}
	}
}

func TestLiveAdmitRefusesAnAnswerThatIsNoJSON(t *testing.T) {
	for _, reply := range []mcpclient.Reply{
		{Structured: []byte("{")},
		{Structured: []byte("null"), Texts: []string{"{"}},
	} {
		if _, err := liveOn(t, nil, rawDoor(t, reply), false).Admit(bg, ops1, "s", nil); err == nil {
			t.Errorf("themis admit accepted %+v", reply)
		}
		if _, err := liveOn(t, rawDoor(t, reply), nil, true).Admit(bg, ops1, "s", nil); err == nil {
			t.Errorf("direct capture accepted %+v", reply)
		}
	}
}

func TestLiveTxFromAFloatSpelling(t *testing.T) {
	for text, want := range map[string]int64{"5.0": 5, "7": 7} {
		themis := rawDoor(t, mcpclient.Reply{Structured: []byte(`{"admitted":true,"tx":` + text + `}`)})
		res, err := liveOn(t, nil, themis, false).Admit(bg, ops1, "s", nil)
		if err != nil || res.Tx == nil || *res.Tx != want {
			t.Errorf("tx %s = %+v, %v", text, res, err)
		}
	}
	themis := rawDoor(t, mcpclient.Reply{Structured: []byte(`{"admitted":true,"tx":1e999}`)})
	if res, err := liveOn(t, nil, themis, false).Admit(bg, ops1, "s", nil); err != nil || res.Tx != nil {
		t.Errorf("an unreadable tx = %+v, %v", res, err)
	}
}

func TestLiveNodeRefRowsCarryLocationAndOwner(t *testing.T) {
	d, _ := chaosAnswering(t, map[string]any{
		"t1": map[string]any{"label": "L", "kind": "K", "ref": "r", "location": "loc", "owner": "me"},
	})
	got, _ := d.ResolveNodeRefs(bg, []string{"t1"})
	same(t, "rows", got, map[string]NodeRefRow{"t1": {Ref: "r", Label: "L", Kind: "K", Location: "loc", Owner: "me"}})
}

func TestLiveRefsEchoReportsMissing(t *testing.T) {
	d, _ := chaosAnswering(t, map[string]any{"refs": []any{}, "missing": []any{"a-b-c", 7}})
	got, err := d.ResolveRefsEcho(bg, []string{"a-b-c"})
	if err != nil {
		t.Fatal(err)
	}
	same(t, "echo", got, RefsEcho{Refs: []NodeRefRow{}, Missing: []string{"a-b-c", "7"}})
}

// faulty is a Dial that fails the nth call of a method.
type faulty struct {
	Dial
	find, admit, echo, refs int
	calls                   map[string]int
	noRows                  bool
}

func (f *faulty) hit(method string, at int) bool {
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[method]++
	return at != 0 && f.calls[method] == at
}

func (f *faulty) FindByName(ctx context.Context, kind, label string) ([]string, error) {
	if f.hit("find", f.find) {
		return nil, errors.New("find down")
	}
	return f.Dial.FindByName(ctx, kind, label)
}

func (f *faulty) Admit(ctx context.Context, ops []Op, sc string, expect []Expect) (AdmitResult, error) {
	if f.hit("admit", f.admit) {
		return AdmitResult{}, errors.New("admit down")
	}
	return f.Dial.Admit(ctx, ops, sc, expect)
}

func (f *faulty) ResolveRefsEcho(ctx context.Context, refs []string) (RefsEcho, error) {
	if f.hit("echo", f.echo) {
		return RefsEcho{}, errors.New("echo down")
	}
	return f.Dial.ResolveRefsEcho(ctx, refs)
}

func (f *faulty) ResolveNodeRefs(ctx context.Context, tokens []string) (map[string]NodeRefRow, error) {
	if f.noRows {
		return map[string]NodeRefRow{}, nil
	}
	if f.hit("refs", f.refs) {
		return nil, errors.New("refs down")
	}
	return f.Dial.ResolveNodeRefs(ctx, tokens)
}

func TestEnsureNotesRootStopsAtEachFailingCall(t *testing.T) {
	for name, d := range map[string]*faulty{
		"the first find":    {Dial: NewFixture(), find: 1},
		"the mint":          {Dial: NewFixture(), admit: 1},
		"the edge batch":    {Dial: NewFixture(), admit: 2},
		"the settling find": {Dial: NewFixture(), find: 2},
	} {
		if _, err := EnsureNotesRoot(bg, d, scope, silent); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestEnsureNotesRootLogsToStderrByDefault(t *testing.T) {
	d := &scripted{finds: [][]string{{"bb", "aa"}}}
	if got, err := EnsureNotesRoot(bg, d, scope, nil); err != nil || got != "aa" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestResolveStyxStopsAtEachFailingCall(t *testing.T) {
	for name, d := range map[string]*faulty{
		"the echo":       {echo: 1},
		"the batch":      {refs: 1},
		"the single ask": {refs: 2},
	} {
		c := NewFixture()
		token := mustAdmit(t, c, []Op{OpCreate("Note", "n")}).Minted[0]
		c.AssignStyx(token, "alpha-bravo-charli")
		d.Dial = c
		_, err := ResolveStyx(bg, preEchoOf{d}, []string{"alpha-bravo-charli"})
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
	c := NewFixture()
	token := mustAdmit(t, c, []Op{OpCreate("Note", "n")}).Minted[0]
	c.AssignStyx(token, "alpha-bravo-charli")
	d := &faulty{Dial: c, noRows: true}
	r, err := ResolveStyx(bg, d, []string{"alpha-bravo-charli"})
	if err != nil {
		t.Fatal(err)
	}
	same(t, "missing", r.Missing, []string{"alpha-bravo-charli"})
	if len(r.Tokens) != 0 {
		t.Errorf("tokens = %v", r.Tokens)
	}
}
