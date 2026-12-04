package chaosdial

import (
	"errors"
	"strings"
	"testing"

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
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func values(t *testing.T, f *Fixture, token string) []string {
	t.Helper()
	edges, err := f.Edges(bg, token)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range edges {
		out = append(out, e.Value)
	}
	return out
}

func TestFixtureConstruction(t *testing.T) {
	f := NewFixture()
	if len(f.FactLog) != 0 {
		t.Error("a new fixture has a fact log")
	}
	res := mustAdmit(t, f, []Op{OpCreate("Note", "a")})
	if !res.Admitted || len(res.Minted) != 1 || res.Minted[0] != strings.Repeat("0", 63)+"1" ||
		len(res.Violations) != 0 || res.Tx == nil || *res.Tx != 1 {
		t.Errorf("first admit = %+v", res)
	}
}

func TestFixtureMintsInOrderAndCountsTransactions(t *testing.T) {
	f := NewFixture()
	first := mustAdmit(t, f, []Op{OpCreate("Note", "a"), OpCreate("Note", "b")})
	second := mustAdmit(t, f, []Op{OpCreate("Note", "c")})
	same(t, "first batch", first.Minted, []string{strings.Repeat("0", 63) + "1", strings.Repeat("0", 63) + "2"})
	same(t, "second batch", second.Minted, []string{strings.Repeat("0", 63) + "3"})
	if *first.Tx != 1 || *second.Tx != 2 {
		t.Errorf("tx = %d, %d", *first.Tx, *second.Tx)
	}
	if len(f.Admits) != 2 || f.Admits[0].Scope != scope || len(f.Admits[0].Ops) != 2 {
		t.Errorf("Admits = %+v", f.Admits)
	}
}

func TestFixtureByNameIgnoresCaseAndSpace(t *testing.T) {
	f := NewFixture()
	res := mustAdmit(t, f, []Op{OpCreate("Note", "Hello")})
	got, _ := f.FindByName(bg, "Note", "  hELLO ")
	same(t, "case-insensitive find", got, res.Minted)
	other, _ := f.FindByName(bg, "Other", "hello")
	same(t, "other kind", other, []string{})
}

func TestFixtureRefusing(t *testing.T) {
	f := NewFixture()
	f.RefuseAll([]any{map[string]any{"r": 1}})
	res := mustAdmit(t, f, []Op{OpCreate("Note", "a")})
	if res.Admitted || len(res.Minted) != 0 || len(res.Violations) != 1 || res.Tx != nil {
		t.Errorf("refusing admit = %+v", res)
	}
	f.AcceptAll()
	if !mustAdmit(t, f, []Op{OpCreate("Note", "a")}).Admitted {
		t.Error("AcceptAll did not lift the refusal")
	}
}

func TestFixtureWireFieldsCoerceThroughAsStr(t *testing.T) {
	f := NewFixture()
	res := mustAdmit(t, f, []Op{
		{"op": "createNode", "kind": 5, "label": true},
		{"op": "createNode", "kind": nil, "label": nil},
		{"op": "createNode", "kind": map[string]any{}, "label": []any{}},
		{"op": "createNode", "kind": "Note", "label": "x"},
	})
	rows, err := f.ResolveNodeRefs(bg, res.Minted)
	if err != nil {
		t.Fatal(err)
	}
	want := []NodeRefRow{
		{Ref: res.Minted[0], Label: "true", Kind: "5"},
		{Ref: res.Minted[1], Label: "", Kind: ""},
		{Ref: res.Minted[2], Label: "", Kind: ""},
		{Ref: res.Minted[3], Label: "x", Kind: "Note"},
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
	return f.Admit(bg, nil, scope, []Expect{e})
}

func TestFixtureHeldSetIsOrderFreeAndExact(t *testing.T) {
	f := slot(t)
	held := func(h ...Held) (AdmitResult, error) {
		return expectOn(f, Expect{S: "s1", Predicate: "p", Held: h})
	}
	if res, err := held(HeldLiteral("y"), HeldLiteral("x")); err != nil || !res.Admitted {
		t.Errorf("order-free held set: %+v, %v", res, err)
	}
	if _, err := held(HeldLiteral("x"), HeldLiteral("zz")); !IsConflict(err) {
		t.Errorf("a wrong member: %v", err)
	}
	if _, err := held(HeldLiteral("x")); !IsConflict(err) {
		t.Errorf("a short set: %v", err)
	}
}

func TestFixtureHeldNodeAndBlobDomains(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{OpAdd("s3", "p", Node("N")), OpAdd("s3", "p", Blob("5"))})
	if res, err := expectOn(f, Expect{S: "s3", Predicate: "p", Held: []Held{HeldNode("N"), HeldBlob("5")}}); err != nil || !res.Admitted {
		t.Errorf("own-domain held: %+v, %v", res, err)
	}
	if _, err := expectOn(f, Expect{S: "s3", Predicate: "p", Held: []Held{HeldLiteral("N"), HeldBlob("5")}}); !IsConflict(err) {
		t.Errorf("a literal held against a node edge: %v", err)
	}
}

func TestFixtureConflictNamesTheSlotAndItsRevisions(t *testing.T) {
	f := slot(t)
	_, err := expectOn(f, Expect{S: "s1", Predicate: "p", Held: []Held{HeldLiteral("no")}})
	wantErr(t, err, CodeConflict, "admit: conflict: expect[0] s=s1 predicate=p g=* want=held have=rev:2")
	named := "abc"
	_, err = expectOn(f, Expect{S: "s2", Predicate: "p", G: &named, Held: []Held{HeldLiteral("no")}})
	wantErr(t, err, CodeConflict, "admit: conflict: expect[0] s=s2 predicate=p g=abc want=held have=rev:1")
}

func TestFixtureExpectOnAnUntouchedSlot(t *testing.T) {
	f := NewFixture()
	_, err := expectOn(f, Expect{S: "never", Predicate: "p", Held: []Held{HeldLiteral("x")}})
	wantErr(t, err, CodeConflict, "admit: conflict: expect[0] s=never predicate=p g=* want=held have=rev:0")
	if res, err := expectOn(f, Expect{S: "never", Predicate: "p", Held: []Held{}}); err != nil || !res.Admitted {
		t.Errorf("an empty held set on an empty slot: %+v, %v", res, err)
	}
}

func TestFixtureBatchLabelsAndEdgeDomains(t *testing.T) {
	f := NewFixture()
	res := mustAdmit(t, f, []Op{
		OpCreate("K", "L"), OpCreate("K", "L"), OpCreate("K", ""),
		lit("L", "p", "v"), OpAdd("src", "to", Node("L")), lit("", "q", "e"),
	})
	first, second, third := res.Minted[0], res.Minted[1], res.Minted[2]
	edges, _ := f.Edges(bg, first)
	if len(edges) != 1 || edges[0].Predicate != "p" {
		t.Errorf("the first create of a label owns its edges: %+v", edges)
	}
	if e, _ := f.Edges(bg, second); len(e) != 0 {
		t.Errorf("the duplicate create has edges: %+v", e)
	}
	if e, _ := f.Edges(bg, third); len(e) != 0 {
		t.Errorf("the unlabelled create has edges: %+v", e)
	}
	src, _ := f.Edges(bg, "src")
	if len(src) != 1 || src[0].Value != first {
		t.Errorf("a node target resolves through the batch label: %+v", src)
	}
	empty, _ := f.Edges(bg, "")
	if len(empty) != 1 || empty[0].Predicate != "q" {
		t.Errorf("an empty label names no mint: %+v", empty)
	}
}

func TestFixtureEdgeDomains(t *testing.T) {
	f := NewFixture()
	nullBlob := lit("s", "null-blob", "x")
	nullBlob["to_blob"] = nil
	mustAdmit(t, f, []Op{OpAdd("s", "blob", Blob("5")), nullBlob, OpAdd("s", "node", Node("N")), lit("s", "lit", "v")})
	got, _ := f.Edges(bg, "s")
	same(t, "edges", got, []NodeEdge{
		{Predicate: "blob", Value: "5", IsNode: false, Domain: "blob"},
		{Predicate: "null-blob", Value: "x", IsNode: false, Domain: "scalar"},
		{Predicate: "node", Value: "N", IsNode: true, Domain: "node"},
		{Predicate: "lit", Value: "v", IsNode: false, Domain: "scalar"},
	})
}

func TestFixtureIgnoresAnOpThatIsNeitherAddNorRemove(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "p", "a")})
	mustAdmit(t, f, []Op{{"op": "noop", "from_id": "s", "predicate": "p", "to_literal": "a"}})
	same(t, "values", values(t, f, "s"), []string{"a"})
}

func TestFixtureTypedLiteralsReadBackStored(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{
		OpAdd("s", "mtime", TypedLiteral(zInstant, "instant")),
		OpAdd("s", "ctime", TypedLiteral("2026-10-17T18:11:45.5", "wallclock")),
	})
	same(t, "typed values", values(t, f, "s"), []string{rendered(t, zInstant), "2026-10-17T18:11:45.500000"})
}

func TestFixtureDtypeOnNodeOrBlobEdgeIsNotALiteral(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{
		OpAdd("s", "n", Target{ToNode: ptr("N"), Dtype: "instant"}),
		OpAdd("s", "b", Target{ToBlob: ptr("5"), Dtype: "instant"}),
		lit("s", "plain", "free text"),
	})
	same(t, "values", values(t, f, "s"), []string{"N", "5", "free text"})
}

func TestFixtureRefusesAnInvalidTypedLiteral(t *testing.T) {
	for _, c := range [][2]string{
		{"nope", "instant"},
		{"2026-10-17T18:11:45", "instant"},
		{zInstant, "wallclock"},
		{"2026-10-17T18:11:45", "bogus"},
	} {
		f := NewFixture()
		_, err := f.Admit(bg, []Op{OpAdd("s", "p", TypedLiteral(c[0], c[1]))}, scope, nil)
		wantErr(t, err, CodeBadResult, `fixture: "`+c[0]+`" is not a valid `+c[1]+` literal`)
	}
}

func TestFixtureUntypedRetractTakesOnlyThatText(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "p", "a"), lit("s", "p", "b")})
	mustAdmit(t, f, []Op{OpRemove("s", "p", Literal("a"), "")})
	same(t, "left", values(t, f, "s"), []string{"b"})
}

func TestFixtureUntypedRetractLeavesATypedFactThatReadsTheSame(t *testing.T) {
	f := NewFixture()
	text := rendered(t, zInstant)
	mustAdmit(t, f, []Op{OpAdd("s", "t", TypedLiteral(zInstant, "instant")), lit("s", "t", text)})
	mustAdmit(t, f, []Op{OpRemove("s", "t", Literal(text), "")})
	same(t, "left", values(t, f, "s"), []string{text})
	mustAdmit(t, f, []Op{OpRemove("s", "t", TypedLiteral(zInstant, "instant"), "")})
	same(t, "after the typed retract", values(t, f, "s"), []string{})
}

func TestFixtureTypedRetractSkipsUntypedAndOtherValues(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{
		lit("s", "t", "plain"),
		OpAdd("s", "t", TypedLiteral(zInstant, "instant")),
		OpAdd("s", "t", TypedLiteral(z2Instant, "instant")),
	})
	mustAdmit(t, f, []Op{OpRemove("s", "t", TypedLiteral(zInstant, "instant"), "")})
	same(t, "left", values(t, f, "s"), []string{"plain", rendered(t, z2Instant)})
}

func TestFixtureTypedRetractOfAnotherDtypeHitsNothing(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{OpAdd("s", "t", TypedLiteral("2026-10-17T18:11:45", "wallclock"))})
	mustAdmit(t, f, []Op{OpRemove("s", "t", TypedLiteral(zInstant, "instant"), "")})
	if len(values(t, f, "s")) != 1 {
		t.Error("a typed retract of another dtype removed the fact")
	}
}

func TestFixtureBlobRetractAndTheLog(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{OpAdd("s", "b", Blob("5"))})
	mustAdmit(t, f, []Op{OpRemove("s", "b", Blob("5"), "")})
	same(t, "left", values(t, f, "s"), []string{})
	last := f.FactLog[len(f.FactLog)-1]
	if last.Tx != 2 || last.S != "s" || last.Predicate != "b" || last.Value != "5" || last.Domain != "blob" || last.Added {
		t.Errorf("last log entry = %+v", last)
	}
}

func TestFixtureNodeRetractAndGhost(t *testing.T) {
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
	f := NewFixture()
	f.GraphScoped = true
	mustAdmit(t, f, []Op{lit("s", "p", "a")})
	if _, err := f.Admit(bg, []Op{OpRemove("s", "p", Literal("a"), "")}, "elsewhere", nil); err != nil {
		t.Fatal(err)
	}
	same(t, "a retraction in another scope", values(t, f, "s"), []string{"a"})
	if _, err := f.Admit(bg, []Op{OpRemove("s", "p", Literal("a"), ScopeHash(scope))}, "elsewhere", nil); err != nil {
		t.Fatal(err)
	}
	same(t, "a pinned retraction", values(t, f, "s"), []string{})
}

func TestFixtureRefResolution(t *testing.T) {
	hex := strings.Repeat("ab", 32)
	seeded := func() (*Fixture, string) {
		f := NewFixture()
		return f, mustAdmit(t, f, []Op{OpCreate("Note", "Hello")}).Minted[0]
	}
	t.Run("a token resolves to its dictionary row", func(t *testing.T) {
		f, token := seeded()
		rows, _ := f.ResolveNodeRefs(bg, []string{token})
		same(t, "rows", rows, map[string]NodeRefRow{token: {Ref: token, Label: "Hello", Kind: "Note"}})
	})
	t.Run("a seeded node resolves with its kind and label", func(t *testing.T) {
		f := NewFixture()
		f.Seed("Note", "Seeded", hex)
		rows, _ := f.ResolveNodeRefs(bg, []string{hex})
		same(t, "rows", rows, map[string]NodeRefRow{hex: {Ref: hex, Label: "Seeded", Kind: "Note"}})
		labels, _ := f.ResolveNodes(bg, []string{hex})
		same(t, "labels", labels, map[string]string{hex: "Seeded"})
		echo, _ := f.ResolveRefsEcho(bg, []string{hex})
		same(t, "echo", echo, RefsEcho{Refs: []NodeRefRow{{Ref: hex, Label: "Seeded", Kind: "Note"}}, Missing: []string{}})
	})
	t.Run("an unknown token is omitted and an unknown address refuses the call", func(t *testing.T) {
		f, _ := seeded()
		rows, err := f.ResolveNodeRefs(bg, []string{hex})
		if err != nil || len(rows) != 0 {
			t.Errorf("unknown hex: %v, %v", rows, err)
		}
		_, err = f.ResolveNodeRefs(bg, []string{"nope"})
		wantErr(t, err, CodeWireError, "resolve_node_refs: bad_args: nope resolves to no live node")
		for _, bad := range []string{"q-" + hex, hex + "-x"} {
			if _, err := f.ResolveNodeRefs(bg, []string{bad}); CodeOf(err) != CodeWireError {
				t.Errorf("%q: %v", bad, err)
			}
		}
	})
	t.Run("styx addresses resolve with or without the scheme, even around hex", func(t *testing.T) {
		f, token := seeded()
		f.AssignStyx(token, "q-"+hex)
		for _, ref := range []string{"q-" + hex, "styx://q-" + hex} {
			rows, _ := f.ResolveNodeRefs(bg, []string{ref})
			if _, ok := rows[token]; !ok || len(rows) != 1 {
				t.Errorf("%q resolved to %v", ref, rows)
			}
		}
		second := mustAdmit(t, f, []Op{OpCreate("Note", "Two")}).Minted[0]
		f.AssignStyx(second, hex+"-x")
		rows, _ := f.ResolveNodeRefs(bg, []string{hex + "-x"})
		if _, ok := rows[second]; !ok {
			t.Errorf("hex-led address resolved to %v", rows)
		}
	})
	t.Run("two refs naming one node answer the first ref sent", func(t *testing.T) {
		f, token := seeded()
		f.AssignStyx(token, "abc")
		a, _ := f.ResolveNodeRefs(bg, []string{"abc", token})
		b, _ := f.ResolveNodeRefs(bg, []string{token, "abc"})
		if a[token].Ref != "abc" || b[token].Ref != token {
			t.Errorf("refs = %q, %q", a[token].Ref, b[token].Ref)
		}
	})
}

func TestFixtureQuadsFromIsWireFormFilteredByPredicateAndTx(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "name", "v"), OpAdd("s", "kid", Node("N")), OpAdd("s", "file", Blob("7"))})
	mustAdmit(t, f, []Op{lit("s", "late", "z")})
	all, _ := f.QuadsFrom(bg, []string{"s"}, nil, nil, "")
	same(t, "all", all, []QuadRow{
		{S: "s", P: ScopeHash("name"), O: ScopeHash("v"), G: "00"},
		{S: "s", P: ScopeHash("kid"), O: "N", G: "00"},
		{S: "s", P: ScopeHash("file"), O: "blob:7", G: "00"},
		{S: "s", P: ScopeHash("late"), O: ScopeHash("z"), G: "00"},
	})
	asOf, _ := f.QuadsFrom(bg, []string{"s"}, ptr(int64(1)), nil, "")
	if len(asOf) != 3 || asOf[2].P != ScopeHash("file") {
		t.Errorf("as of tx 1 = %+v", asOf)
	}
	named, _ := f.QuadsFrom(bg, []string{"s"}, nil, []string{"kid", "late"}, "")
	if len(named) != 2 || named[0].O != "N" || named[1].O != ScopeHash("z") {
		t.Errorf("by predicate = %+v", named)
	}
	if other, _ := f.QuadsFrom(bg, []string{"other"}, nil, nil, ""); len(other) != 0 {
		t.Errorf("other subject = %+v", other)
	}
	if none, _ := f.QuadsFrom(bg, []string{"s"}, nil, []string{}, ""); len(none) != 0 {
		t.Errorf("an empty predicate list asks nothing, got %+v", none)
	}
}

func TestFixtureResolveScalarsInvertsOnlyRequestedScalars(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "p", "val"), lit("s", "p", "other"), OpAdd("s", "kid", Node("N"))})
	got, _ := f.ResolveScalars(bg, []string{ScopeHash("val"), ScopeHash("N"), "none"})
	same(t, "scalars", got, map[string]string{ScopeHash("val"): "val"})
}

func TestFixtureHeldBlobsInNumericOrder(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{OpAdd("s", "b", Blob("10")), OpAdd("s", "b", Blob("9")), OpAdd("s", "b", Blob("100")), lit("s", "p", "5")})
	got, _ := f.HeldBlobs(bg, "")
	same(t, "held", got, []string{"9", "10", "100"})
	f.FailHeldBlobs = true
	_, err := f.HeldBlobs(bg, "")
	wantErr(t, err, CodeWireError, "held_blobs: fixture refuses")
}

func TestFixtureHistoryClosure(t *testing.T) {
	f := NewFixture()
	for _, op := range []Op{
		OpAdd("A", "child", Node("B")), lit("B", "name", "b"),
		OpAdd("A", "other", Node("C")), lit("C", "name", "c"),
		OpAdd("D", "child", Node("E")), lit("E", "name", "e"),
		lit("A", "child", "F"), lit("F", "name", "f"),
		OpAdd("X", "child", Node("Y")), OpAdd("A", "child", Node("X")),
		OpRemove("X", "child", Node("Y"), ""), lit("Y", "name", "y"),
	} {
		mustAdmit(t, f, []Op{op})
	}
	got, _ := f.History(bg, []string{"A"}, []string{"child"}, "")
	txs := []int64{}
	for _, h := range got {
		txs = append(txs, h.Tx)
	}
	same(t, "txs", txs, []int64{1, 2, 3, 7, 9, 10, 11})
	if got[0] != (HistoryEntry{Tx: 1, At: nil, Author: FixtureAuthor, Note: ""}) {
		t.Errorf("first entry = %+v", got[0])
	}
}

func TestFixtureFindByValueIsScopedAndLiteralOnly(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("b", "hasType", "Note"), lit("a", "hasType", "Note"), OpAdd("n", "hasType", Node("Note"))})
	if _, err := f.Admit(bg, []Op{lit("c", "hasType", "Note")}, "elsewhere", nil); err != nil {
		t.Fatal(err)
	}
	for _, scopeName := range []string{scope, ScopeHash(scope)} {
		got, _ := f.FindByValue(bg, scopeName, "hasType", "Note")
		same(t, "find in "+scopeName, got, []string{"a", "b"})
	}
}

func TestFixturePlacedReadsCarryTheirScope(t *testing.T) {
	f := NewFixture()
	mustAdmit(t, f, []Op{lit("s", "p", "v"), OpAdd("r", "ref", Node("s"))})
	placed, _ := f.PlacedEdges(bg, "s")
	if len(placed) != 1 || placed[0].Graph != ScopeHash(scope) || placed[0].Domain != "scalar" {
		t.Errorf("placed = %+v", placed)
	}
	refs, _ := f.Referrers(bg, "s")
	if len(refs) != 1 || refs[0].Subject != "r" || !refs[0].IsNode {
		t.Errorf("referrers = %+v", refs)
	}
	reader, ok := AsPlaced(f)
	if !ok || reader == nil {
		t.Error("a Fixture is a PlacedReader")
	}
}

func TestFixtureRegisterGraph(t *testing.T) {
	f := NewFixture()
	if err := f.RegisterGraph(bg, "notes"); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.Graphs["notes"]; !ok {
		t.Error("graph not recorded")
	}
}

func TestFixtureErrorsAreTyped(t *testing.T) {
	f := NewFixture()
	_, err := f.Admit(bg, []Op{OpAdd("s", "p", TypedLiteral("nope", "instant"))}, scope, nil)
	var e *Error
	if !errors.As(err, &e) || e.Code != CodeBadResult {
		t.Errorf("err = %v", err)
	}
}
