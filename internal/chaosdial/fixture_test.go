package chaosdial

import (
	"errors"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/instant"
)

const (
	zInstant  = "2026-10-17T22:12:00+00:00"
	z2Instant = "2026-10-18T01:00:00+00:00"
)

func rendered(t *testing.T, text string) string {
	t.Helper()
	micros, ok := instant.ParseMicros(text)
	if !ok {
		t.Fatalf("bad test instant %q", text)
	}
	out, err := instant.RenderEastern(micros)
	asserts.NoErr(t, err)

	return out
}

func values(t *testing.T, f *Fixture, token string) []string {
	t.Helper()
	edges, err := f.Edges(bg(), token)
	asserts.NoErr(t, err)
	out := make([]string, 0, len(edges))
	for _, e := range edges {
		out = append(out, e.Value)
	}

	return out
}

func TestFixtureConstruction(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	if len(f.FactLog) != 0 {
		t.Error("a new fixture has a fact log")
	}
	res := mustAdmit(t, f, []Op{OpCreate(testNote, "a")})
	if !res.Admitted || len(res.Minted) != 1 || res.Minted[0] != strings.Repeat("0", 63)+"1" ||
		len(res.Violations) != 0 || res.Tx == nil || *res.Tx != 1 {
		t.Errorf("first admit = %+v", res)
	}
}

func TestFixtureMintsInOrderAndCountsTransactions(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	first := mustAdmit(t, fixture, []Op{OpCreate(testNote, "a"), OpCreate(testNote, "b")})
	second := mustAdmit(t, fixture, []Op{OpCreate(testNote, "c")})
	same(t, "first batch", first.Minted, []string{strings.Repeat("0", 63) + "1", strings.Repeat("0", 63) + "2"})
	same(t, "second batch", second.Minted, []string{strings.Repeat("0", 63) + "3"})
	if *first.Tx != 1 || *second.Tx != 2 {
		t.Errorf("tx = %d, %d", *first.Tx, *second.Tx)
	}
	if len(fixture.Admits) != 2 || fixture.Admits[0].Scope != scope || len(fixture.Admits[0].Ops) != 2 {
		t.Errorf("Admits = %+v", fixture.Admits)
	}
}

func TestFixtureByNameIgnoresCaseAndSpace(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	res := mustAdmit(t, f, []Op{OpCreate(testNote, "Hello")})
	got, _ := f.FindByName(bg(), testNote, "  hELLO ")
	same(t, "case-insensitive find", got, res.Minted)
	other, _ := f.FindByName(bg(), "Other", "hello")
	same(t, "other kind", other, []string{})
}

func TestFixtureRefusing(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	fixture.RefuseAll([]any{map[string]any{"r": 1}})
	res := mustAdmit(t, fixture, []Op{OpCreate(testNote, "a")})
	if res.Admitted || len(res.Minted) != 0 || len(res.Violations) != 1 || res.Tx != nil {
		t.Errorf("refusing admit = %+v", res)
	}
	fixture.AcceptAll()
	if !mustAdmit(t, fixture, []Op{OpCreate(testNote, "a")}).Admitted {
		t.Error("AcceptAll did not lift the refusal")
	}
}

func TestFixtureWireFieldsCoerceThroughAsStr(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	res := mustAdmit(t, fixture, []Op{
		{"op": createnode, kind2: 5, label2: true},
		{"op": createnode, kind2: nil, label2: nil},
		{"op": createnode, kind2: map[string]any{}, label2: []any{}},
		{"op": createnode, kind2: testNote, label2: "x"},
	})
	rows, err := fixture.ResolveNodeRefs(bg(), res.Minted)
	asserts.NoErr(t, err)
	want := []NodeRefRow{
		{Ref: res.Minted[0], Label: testTrue, Kind: "5"},
		{Ref: res.Minted[1], Label: "", Kind: ""},
		{Ref: res.Minted[2], Label: "", Kind: ""},
		{Ref: res.Minted[3], Label: "x", Kind: testNote},
	}
	for i, token := range res.Minted {
		if rows[token] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, rows[token], want[i])
		}
	}
}

func slot(t *testing.T) *Fixture {
	t.Helper()
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s1", "p", "x"), lit("s1", "p", "y"), lit("s2", "p", "z"), lit("s1", "q", "w")})

	return f
}

func expectOn(f *Fixture, e Expect) (AdmitResult, error) {
	return f.Admit(bg(), nil, scope, []Expect{e})
}

func TestFixtureHeldSetIsOrderFreeAndExact(t *testing.T) {
	t.Parallel()
	f := slot(t)
	held := func(h ...Held) (AdmitResult, error) {
		return expectOn(f, Expect{S: "s1", Predicate: "p", Held: h})
	}
	res, err := held(HeldLiteral("y"), HeldLiteral("x"))
	if err != nil || !res.Admitted {
		t.Errorf("order-free held set: %+v, %v", res, err)
	}
	_, err = held(HeldLiteral("x"), HeldLiteral("zz"))
	if !IsConflict(err) {
		t.Errorf("a wrong member: %v", err)
	}
	_, err = held(HeldLiteral("x"))
	if !IsConflict(err) {
		t.Errorf("a short set: %v", err)
	}
}

func TestFixtureHeldNodeAndBlobDomains(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	mustAdmit(t, fixture, []Op{OpAdd("s3", "p", Node("N")), OpAdd("s3", "p", Blob("5"))})
	res, err := expectOn(fixture, Expect{S: "s3", Predicate: "p", Held: []Held{HeldNode("N"), HeldBlob("5")}})
	if err != nil || !res.Admitted {
		t.Errorf("own-domain held: %+v, %v", res, err)
	}
	_, err = expectOn(fixture, Expect{S: "s3", Predicate: "p", Held: []Held{HeldLiteral("N"), HeldBlob("5")}})
	if !IsConflict(err) {
		t.Errorf("a literal held against a node edge: %v", err)
	}
}

func TestFixtureConflictNamesTheSlotAndItsRevisions(t *testing.T) {
	t.Parallel()
	f := slot(t)
	_, err := expectOn(f, Expect{S: "s1", Predicate: "p", Held: []Held{HeldLiteral("no")}})
	wantErr(t, err, CodeConflict, "admit: conflict: expect[0] s=s1 predicate=p g=* want=held have=rev:2")
	named := testAbc
	_, err = expectOn(f, Expect{S: "s2", Predicate: "p", G: &named, Held: []Held{HeldLiteral("no")}})
	wantErr(t, err, CodeConflict, "admit: conflict: expect[0] s=s2 predicate=p g=abc want=held have=rev:1")
}

func TestFixtureExpectOnAnUntouchedSlot(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	_, err := expectOn(f, Expect{S: "never", Predicate: "p", Held: []Held{HeldLiteral("x")}})
	wantErr(t, err, CodeConflict, "admit: conflict: expect[0] s=never predicate=p g=* want=held have=rev:0")
	res, err := expectOn(f, Expect{S: "never", Predicate: "p", Held: []Held{}})
	if err != nil || !res.Admitted {
		t.Errorf("an empty held set on an empty slot: %+v, %v", res, err)
	}
}

func TestFixtureBatchLabelsAndEdgeDomains(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	res := mustAdmit(t, fixture, []Op{
		OpCreate("K", "L"), OpCreate("K", "L"), OpCreate("K", ""),
		lit("L", "p", "v"), OpAdd("src", "to", Node("L")), lit("", "q", "e"),
	})
	first, second, third := res.Minted[0], res.Minted[1], res.Minted[2]
	edges, _ := fixture.Edges(bg(), first)
	if len(edges) != 1 || edges[0].Predicate != "p" {
		t.Errorf("the first create of a label owns its edges: %+v", edges)
	}
	if e, _ := fixture.Edges(bg(), second); len(e) != 0 {
		t.Errorf("the duplicate create has edges: %+v", e)
	}
	if e, _ := fixture.Edges(bg(), third); len(e) != 0 {
		t.Errorf("the unlabelled create has edges: %+v", e)
	}
	src, _ := fixture.Edges(bg(), "src")
	if len(src) != 1 || src[0].Value != first {
		t.Errorf("a node target resolves through the batch label: %+v", src)
	}
	empty, _ := fixture.Edges(bg(), "")
	if len(empty) != 1 || empty[0].Predicate != "q" {
		t.Errorf("an empty label names no mint: %+v", empty)
	}
}

func TestFixtureEdgeDomains(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	nullBlob := lit("s", "null-blob", "x")
	nullBlob["to_blob"] = nil
	mustAdmit(t, f, []Op{OpAdd("s", testBlob, Blob("5")), nullBlob, OpAdd("s", node2, Node("N")), lit("s", "lit", "v")})
	got, _ := f.Edges(bg(), "s")
	same(t, edges, got, []NodeEdge{
		{Predicate: testBlob, Value: "5", IsNode: false, Domain: testBlob},
		{Predicate: "null-blob", Value: "x", IsNode: false, Domain: testScalar},
		{Predicate: node2, Value: "N", IsNode: true, Domain: node2},
		{Predicate: "lit", Value: "v", IsNode: false, Domain: testScalar},
	})
}

func TestFixtureIgnoresAnOpThatIsNeitherAddNorRemove(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "p", "a")})
	mustAdmit(t, f, []Op{{"op": "noop", fromID2: "s", predicate2: "p", toLiteral: "a"}})
	same(t, "values", values(t, f, "s"), []string{"a"})
}

func TestFixtureTypedLiteralsReadBackStored(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	mustAdmit(t, f, []Op{
		OpAdd("s", "mtime", TypedLiteral(zInstant, testInstant)),
		OpAdd("s", "ctime", TypedLiteral("2026-10-17T18:11:45.5", testWallclock)),
	})
	same(t, "typed values", values(t, f, "s"), []string{rendered(t, zInstant), test20261017t1811})
}

func TestFixtureDtypeOnNodeOrBlobEdgeIsNotALiteral(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	mustAdmit(t, fixture, []Op{
		OpAdd("s", "n", Target{ToNode: new("N"), Dtype: testInstant}),
		OpAdd("s", "b", Target{ToBlob: new("5"), Dtype: testInstant}),
		lit("s", "plain", "free text"),
	})
	same(t, "values", values(t, fixture, "s"), []string{"N", "5", "free text"})
}

func TestFixtureRefusesAnInvalidTypedLiteral(t *testing.T) {
	t.Parallel()
	for _, client := range [][2]string{
		{testNope, testInstant},
		{test20261017t18112, testInstant},
		{zInstant, testWallclock},
		{test20261017t18112, "bogus"},
	} {
		f := NewFixture()
		_, err := f.Admit(bg(), []Op{OpAdd("s", "p", TypedLiteral(client[0], client[1]))}, scope, nil)
		wantErr(t, err, CodeBadResult, `fixture: "`+client[0]+`" is not a valid `+client[1]+` literal`)
	}
}

func TestFixtureUntypedRetractTakesOnlyThatText(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "p", "a"), lit("s", "p", "b")})
	mustAdmit(t, f, []Op{OpRemove("s", "p", Literal("a"), "")})
	same(t, "left", values(t, f, "s"), []string{"b"})
}

func TestFixtureUntypedRetractLeavesATypedFactThatReadsTheSame(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	text := rendered(t, zInstant)
	mustAdmit(t, fixture, []Op{OpAdd("s", "t", TypedLiteral(zInstant, testInstant)), lit("s", "t", text)})
	mustAdmit(t, fixture, []Op{OpRemove("s", "t", Literal(text), "")})
	same(t, "left", values(t, fixture, "s"), []string{text})
	mustAdmit(t, fixture, []Op{OpRemove("s", "t", TypedLiteral(zInstant, testInstant), "")})
	same(t, "after the typed retract", values(t, fixture, "s"), []string{})
}

func TestFixtureTypedRetractSkipsUntypedAndOtherValues(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	mustAdmit(t, fixture, []Op{
		lit("s", "t", "plain"),
		OpAdd("s", "t", TypedLiteral(zInstant, testInstant)),
		OpAdd("s", "t", TypedLiteral(z2Instant, testInstant)),
	})
	mustAdmit(t, fixture, []Op{OpRemove("s", "t", TypedLiteral(zInstant, testInstant), "")})
	same(t, "left", values(t, fixture, "s"), []string{"plain", rendered(t, z2Instant)})
}

func TestFixtureTypedRetractOfAnotherDtypeHitsNothing(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	mustAdmit(t, f, []Op{OpAdd("s", "t", TypedLiteral(test20261017t18112, testWallclock))})
	mustAdmit(t, f, []Op{OpRemove("s", "t", TypedLiteral(zInstant, testInstant), "")})
	if len(values(t, f, "s")) != 1 {
		t.Error("a typed retract of another dtype removed the fact")
	}
}

func TestFixtureBlobRetractAndTheLog(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	mustAdmit(t, f, []Op{OpAdd("s", "b", Blob("5"))})
	mustAdmit(t, f, []Op{OpRemove("s", "b", Blob("5"), "")})
	same(t, "left", values(t, f, "s"), []string{})
	last := f.FactLog[len(f.FactLog)-1]
	if last.Tx != 2 || last.S != "s" || last.Predicate != "b" || last.Value != "5" || last.Domain != testBlob ||
		last.Added {
		t.Errorf("last log entry = %+v", last)
	}
}

func TestFixtureNodeRetractAndGhost(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	mustAdmit(t, f, []Op{OpAdd("s", "n", Node("N"))})
	mustAdmit(t, f, []Op{OpRemove("s", "n", Node("N"), "")})
	same(t, "left", values(t, f, "s"), []string{})
	g := NewFixture()
	mustAdmit(t, g, []Op{OpRemove("ghost", "p", Literal("a"), "")})
	same(t, "ghost", values(t, g, "ghost"), []string{})
	if len(g.FactLog) != 0 {
		t.Errorf("retracting from a node with no edges logged %+v", g.FactLog)
	}
}

func TestFixtureGraphScopedRetraction(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	fixture.GraphScoped = true
	mustAdmit(t, fixture, []Op{lit("s", "p", "a")})
	_, err := fixture.Admit(bg(), []Op{OpRemove("s", "p", Literal("a"), "")}, "elsewhere", nil)
	asserts.NoErr(t, err)
	same(t, "a retraction in another scope", values(t, fixture, "s"), []string{"a"})
	_, err = fixture.Admit(bg(), []Op{OpRemove("s", "p", Literal("a"), ScopeHash(scope))}, "elsewhere", nil)
	asserts.NoErr(t, err)
	same(t, "a pinned retraction", values(t, fixture, "s"), []string{})
}

func TestFixtureRefResolution(t *testing.T) {
	t.Parallel()
	t.Run("a token resolves to its dictionary row", fixtureRefATokenResolvesTo)
	t.Run("a seeded node resolves with its kind and label", fixtureRefASeededNodeResolves)
	t.Run("an unknown token is omitted and an unknown address refuses the call", fixtureRefAnUnknownTokenIs)
	t.Run("styx addresses resolve with or without the scheme, even around hex", fixtureRefStyxAddressesResolveWith)
	t.Run("two refs naming one node answer the first ref sent", fixtureRefTwoRefsNamingOne)
}

const refHex = "abababababababababababababababababababababababababababababababab"

func seededRef(t *testing.T) (*Fixture, string) {
	t.Helper()
	f := NewFixture()

	return f, mustAdmit(t, f, []Op{OpCreate(testNote, "Hello")}).Minted[0]
}

func fixtureRefATokenResolvesTo(t *testing.T) {
	t.Parallel()
	f, token := seededRef(t)
	rows, _ := f.ResolveNodeRefs(bg(), []string{token})
	same(t, "rows", rows, map[string]NodeRefRow{token: {Ref: token, Label: "Hello", Kind: testNote}})
}

func fixtureRefASeededNodeResolves(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	fixture.Seed(testNote, testSeeded, refHex)
	rows, _ := fixture.ResolveNodeRefs(bg(), []string{refHex})
	same(t, "rows", rows, map[string]NodeRefRow{refHex: {Ref: refHex, Label: testSeeded, Kind: testNote}})
	labels, _ := fixture.ResolveNodes(bg(), []string{refHex})
	same(t, "labels", labels, map[string]string{refHex: testSeeded})
	echo, _ := fixture.ResolveRefsEcho(bg(), []string{refHex})
	same(
		t,
		"echo",
		echo,
		RefsEcho{Refs: []NodeRefRow{{Ref: refHex, Label: testSeeded, Kind: testNote}}, Missing: []string{}},
	)
}

func fixtureRefAnUnknownTokenIs(t *testing.T) {
	t.Parallel()
	file, _ := seededRef(t)
	rows, err := file.ResolveNodeRefs(bg(), []string{refHex})
	if err != nil || len(rows) != 0 {
		t.Errorf("unknown refHex: %v, %v", rows, err)
	}
	_, err = file.ResolveNodeRefs(bg(), []string{testNope})
	wantErr(t, err, CodeWireError, "resolve_node_refs: bad_args: nope resolves to no live node")
	for _, bad := range []string{"q-" + refHex, refHex + "-x"} {
		_, err := file.ResolveNodeRefs(bg(), []string{bad})
		if CodeOf(err) != CodeWireError {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func fixtureRefStyxAddressesResolveWith(t *testing.T) {
	t.Parallel()
	fixture, token := seededRef(t)
	fixture.AssignStyx(token, "q-"+refHex)
	for _, ref := range []string{"q-" + refHex, "styx://q-" + refHex} {
		rows, _ := fixture.ResolveNodeRefs(bg(), []string{ref})
		if _, ok := rows[token]; !ok || len(rows) != 1 {
			t.Errorf("%q resolved to %v", ref, rows)
		}
	}
	second := mustAdmit(t, fixture, []Op{OpCreate(testNote, "Two")}).Minted[0]
	fixture.AssignStyx(second, refHex+"-x")
	rows, _ := fixture.ResolveNodeRefs(bg(), []string{refHex + "-x"})
	if _, ok := rows[second]; !ok {
		t.Errorf("refHex-led address resolved to %v", rows)
	}
}

func fixtureRefTwoRefsNamingOne(t *testing.T) {
	t.Parallel()
	f, token := seededRef(t)
	f.AssignStyx(token, testAbc)
	a, _ := f.ResolveNodeRefs(bg(), []string{testAbc, token})
	b, _ := f.ResolveNodeRefs(bg(), []string{token, testAbc})
	if a[token].Ref != testAbc || b[token].Ref != token {
		t.Errorf("refs = %q, %q", a[token].Ref, b[token].Ref)
	}
}

func TestFixtureQuadsFromIsWireFormFilteredByPredicateAndTx(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	mustAdmit(t, fixture, []Op{lit("s", "name", "v"), OpAdd("s", "kid", Node("N")), OpAdd("s", "file", Blob("7"))})
	mustAdmit(t, fixture, []Op{lit("s", "late", "z")})
	all, _ := fixture.QuadsFrom(bg(), []string{"s"}, nil, nil, "")
	same(t, "all", all, []QuadRow{
		{S: "s", P: ScopeHash("name"), O: ScopeHash("v"), G: "00"},
		{S: "s", P: ScopeHash("kid"), O: "N", G: "00"},
		{S: "s", P: ScopeHash("file"), O: "blob:7", G: "00"},
		{S: "s", P: ScopeHash("late"), O: ScopeHash("z"), G: "00"},
	})
	asOf, _ := fixture.QuadsFrom(bg(), []string{"s"}, new(int64(1)), nil, "")
	if len(asOf) != 3 || asOf[2].P != ScopeHash("file") {
		t.Errorf("as of tx 1 = %+v", asOf)
	}
	named, _ := fixture.QuadsFrom(bg(), []string{"s"}, nil, []string{"kid", "late"}, "")
	if len(named) != 2 || named[0].O != "N" || named[1].O != ScopeHash("z") {
		t.Errorf("by predicate = %+v", named)
	}
	if other, _ := fixture.QuadsFrom(bg(), []string{"other"}, nil, nil, ""); len(other) != 0 {
		t.Errorf("other subject = %+v", other)
	}
	if none, _ := fixture.QuadsFrom(bg(), []string{"s"}, nil, []string{}, ""); len(none) != 0 {
		t.Errorf("an empty predicate list asks nothing, got %+v", none)
	}
}

func TestFixtureResolveScalarsInvertsOnlyRequestedScalars(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "p", "val"), lit("s", "p", "other"), OpAdd("s", "kid", Node("N"))})
	got, _ := f.ResolveScalars(bg(), []string{ScopeHash("val"), ScopeHash("N"), "none"})
	same(t, "scalars", got, map[string]string{ScopeHash("val"): "val"})
}

func TestFixtureHeldBlobsInNumericOrder(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	mustAdmit(
		t,
		fixture,
		[]Op{OpAdd("s", "b", Blob("10")), OpAdd("s", "b", Blob("9")), OpAdd("s", "b", Blob("100")), lit("s", "p", "5")},
	)
	got, _ := fixture.HeldBlobs(bg(), "")
	same(t, held, got, []string{"9", "10", "100"})
	fixture.FailHeldBlobs = true
	_, err := fixture.HeldBlobs(bg(), "")
	wantErr(t, err, CodeWireError, "held_blobs: fixture refuses")
}

func TestFixtureHistoryClosure(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	for _, operation := range []Op{
		OpAdd("A", "child", Node("B")), lit("B", "name", "b"),
		OpAdd("A", "other", Node("C")), lit("C", "name", "c"),
		OpAdd("D", "child", Node("E")), lit("E", "name", "e"),
		lit("A", "child", "F"), lit("F", "name", "f"),
		OpAdd("X", "child", Node("Y")), OpAdd("A", "child", Node("X")),
		OpRemove("X", "child", Node("Y"), ""), lit("Y", "name", "y"),
	} {
		mustAdmit(t, fixture, []Op{operation})
	}
	got, _ := fixture.History(bg(), []string{"A"}, []string{"child"}, "")
	txs := make([]int64, 0, len(got))
	for _, h := range got {
		txs = append(txs, h.Tx)
	}
	same(t, "txs", txs, []int64{1, 2, 3, 7, 9, 10, 11})
	if got[0] != (HistoryEntry{Tx: 1, At: nil, Author: FixtureAuthor, Note: ""}) {
		t.Errorf("first entry = %+v", got[0])
	}
}

func TestFixtureFindByValueIsScopedAndLiteralOnly(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	mustAdmit(
		t,
		fixture,
		[]Op{lit("b", "hasType", testNote), lit("a", "hasType", testNote), OpAdd("n", "hasType", Node(testNote))},
	)
	_, err := fixture.Admit(bg(), []Op{lit("c", "hasType", testNote)}, "elsewhere", nil)
	asserts.NoErr(t, err)
	for _, scopeName := range []string{scope, ScopeHash(scope)} {
		got, _ := fixture.FindByValue(bg(), scopeName, "hasType", testNote)
		same(t, "find in "+scopeName, got, []string{"a", "b"})
	}
}

func TestFixturePlacedReadsCarryTheirScope(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	mustAdmit(t, fixture, []Op{lit("s", "p", "v"), OpAdd("r", ref, Node("s"))})
	placed, _ := fixture.PlacedEdges(bg(), "s")
	if len(placed) != 1 || placed[0].Graph != ScopeHash(scope) || placed[0].Domain != testScalar {
		t.Errorf("placed = %+v", placed)
	}
	refs, _ := fixture.Referrers(bg(), "s")
	if len(refs) != 1 || refs[0].Subject != "r" || !refs[0].IsNode {
		t.Errorf("referrers = %+v", refs)
	}
	reader, ok := AsPlaced(fixture)
	if !ok || reader.PlacedReader == nil {
		t.Error("a Fixture is a PlacedReader")
	}
}

func TestFixtureRegisterGraph(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	err := f.RegisterGraph(bg(), notes)
	asserts.NoErr(t, err)
	if _, ok := f.Graphs[notes]; !ok {
		t.Error("graph not recorded")
	}
}

func TestFixtureErrorsAreTyped(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	_, err := f.Admit(bg(), []Op{OpAdd("s", "p", TypedLiteral(testNope, testInstant))}, scope, nil)
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeBadResult {
		t.Errorf("err = %v", err)
	}
}

const testTrue = "true"

const testBlob = "blob"

const testScalar = "scalar"

const test20261017t18112 = "2026-10-17T18:11:45"

const testSeeded = "Seeded"
