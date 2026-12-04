package notes

import (
	"slices"
	"testing"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func bSuppress(t *testing.T, r *bRig, dry bool, ids ...string) SuppressNotesResult {
	t.Helper()
	res, err := SuppressNotes(bg, r.fx, scope, SuppressInput{IDs: ids, DryRun: ptr(dry)}, nil)
	if err != nil {
		t.Fatalf("suppress: %v", err)
	}
	return res
}

func bRestore(t *testing.T, r *bRig, ids ...string) RestoreNotesResult {
	t.Helper()
	res, err := RestoreNotes(bg, r.fx, scope, ids, nil)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	return res
}

func bMarker(a string) chaosdial.Op {
	return chaosdial.OpAdd(a, SuppressedPredicate, chaosdial.Literal(SuppressedValue))
}

func TestSuppressHidesAndRestoreBringsBackEveryEdge(t *testing.T) {
	r := newBRig(t)
	parent := r.note("Parent", nil, nil)
	a := r.note("A", []string{"t"}, &parent)
	referrer := r.note("Ref", nil, nil)
	r.edge(referrer, "related", chaosdial.Node(a))
	r.edge(a, "status", chaosdial.Literal("seed"))
	out, _ := r.fx.PlacedEdges(bg, a)
	in, _ := r.fx.Referrers(bg, a)

	res := bSuppress(t, r, false, a)
	bEq(t, "notes", res.Notes, []NoteSuppression{{NodeID: a, Status: "suppressed"}})
	bEq(t, "totals", res.Totals, SuppressTotals{Suppressed: 1})
	bEq(t, "mode", res.Mode, "suppress")
	if res.Tx == nil {
		t.Error("no tx on a write")
	}
	if !r.suppressed().Has(a) {
		t.Error("the note is not in the suppressed set")
	}
	during, _ := r.fx.PlacedEdges(bg, a)
	bEq(t, "during out", during, append(slices.Clone(out), chaosdial.PlacedEdge{
		Subject: a, Predicate: SuppressedPredicate, Value: SuppressedValue, Domain: chaosdial.DomainScalar, Graph: chaosdial.ScopeHash(scope),
	}))
	duringIn, _ := r.fx.Referrers(bg, a)
	bEq(t, "during in", duringIn, in)
	last := r.fx.Admits[len(r.fx.Admits)-1]
	bEq(t, "marker admit", last, chaosdial.AdmitCall{Ops: []chaosdial.Op{bMarker(a)}, Scope: scope})

	back := bRestore(t, r, a)
	bEq(t, "restored", back.Notes, []NoteRestore{{NodeID: a, Status: "restored"}})
	bEq(t, "restore totals", back.Totals, RestoreTotals{Restored: 1})
	after, _ := r.fx.PlacedEdges(bg, a)
	bEq(t, "after out", after, out)
	afterIn, _ := r.fx.Referrers(bg, a)
	bEq(t, "after in", afterIn, in)
	last = r.fx.Admits[len(r.fx.Admits)-1]
	bEq(t, "restore admit", last, chaosdial.AdmitCall{
		Ops:   []chaosdial.Op{chaosdial.OpRemove(a, SuppressedPredicate, chaosdial.Literal(SuppressedValue), chaosdial.ScopeHash(scope))},
		Scope: scope,
	})
	bEq(t, "set", len(r.suppressed()), 0)
}

func TestSuppressIsIdempotent(t *testing.T) {
	r := newBRig(t)
	a, b := r.note("A", nil, nil), r.note("B", nil, nil)
	bSuppress(t, r, false, a)
	admits := len(r.fx.Admits)

	again := bSuppress(t, r, false, a)
	bEq(t, "notes", again.Notes, []NoteSuppression{{NodeID: a, Status: "already_suppressed"}})
	bEq(t, "totals", again.Totals, SuppressTotals{AlreadySuppressed: 1})
	if again.Tx != nil {
		t.Error("tx on a no-op")
	}
	bEq(t, "admits", len(r.fx.Admits), admits)

	mixed := bSuppress(t, r, false, a, b)
	bEq(t, "mixed", mixed.Notes, []NoteSuppression{{NodeID: a, Status: "already_suppressed"}, {NodeID: b, Status: "suppressed"}})
	bEq(t, "mixed totals", mixed.Totals, SuppressTotals{Suppressed: 1, AlreadySuppressed: 1})
	if mixed.Tx == nil {
		t.Error("no tx on a write")
	}
	bEq(t, "one admit", len(r.fx.Admits), admits+1)
}

func TestRestoreIsIdempotent(t *testing.T) {
	r := newBRig(t)
	a := r.note("A", nil, nil)
	bSuppress(t, r, false, a)
	bRestore(t, r, a)
	admits := len(r.fx.Admits)
	again := bRestore(t, r, a)
	bEq(t, "notes", again.Notes, []NoteRestore{{NodeID: a, Status: "not_suppressed"}})
	bEq(t, "totals", again.Totals, RestoreTotals{NotSuppressed: 1})
	if again.Tx != nil {
		t.Error("tx on a no-op")
	}
	bEq(t, "admits", len(r.fx.Admits), admits)
}

func TestSuppressDryRunDefaultsAndWritesNothing(t *testing.T) {
	r := newBRig(t)
	a := r.note("A", []string{"t"}, nil)
	admits := len(r.fx.Admits)
	res, err := SuppressNotes(bg, r.fx, scope, SuppressInput{IDs: []string{a}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.DryRun || res.Tx != nil {
		t.Errorf("dry = %v tx = %v", res.DryRun, res.Tx)
	}
	bEq(t, "notes", res.Notes, []NoteSuppression{{NodeID: a, Status: "would_suppress"}})
	bEq(t, "totals", res.Totals, SuppressTotals{Suppressed: 1})
	bEq(t, "admits", len(r.fx.Admits), admits)
	bEq(t, "set", len(r.suppressed()), 0)
}

func TestSuppressProtectionRuleAppliesToBothVerbs(t *testing.T) {
	r := newBRig(t)
	a := r.note("A", nil, nil)
	thing := r.mintNode("Thing", "thing")
	r.edge(thing, "x", chaosdial.Literal("y"))
	archived := r.note("Archived", nil, nil)
	r.edge(archived, "isArchived", chaosdial.Literal("true"))
	claimed := r.note("Claimed", nil, nil)
	r.fx.Seed("Owner", "Mnemosyne", hex64("c"))
	r.edge(claimed, "ownedBy", chaosdial.Node(hex64("c")))
	p := r.note("Parent", nil, nil)
	c := r.note("Child", nil, &p)
	admits := len(r.fx.Admits)

	for _, k := range []struct {
		ids  []string
		code string
	}{
		{[]string{a, thing}, "not_a_note"},
		{[]string{archived}, "protected"},
		{[]string{claimed}, "protected"},
		{[]string{p}, "has_children"},
	} {
		_, err := SuppressNotes(bg, r.fx, scope, SuppressInput{IDs: k.ids, DryRun: ptr(false)}, nil)
		bEq(t, "suppress "+k.code, bRefusals(t, err).Refused[0].Code, k.code)
		_, err = bPurge(r, k.ids...)
		bEq(t, "purge "+k.code, bRefusals(t, err).Refused[0].Code, k.code)
	}
	bEq(t, "admits", len(r.fx.Admits), admits)

	res := bSuppress(t, r, false, p, c)
	bEq(t, "with the child", res.Totals.Suppressed, 2)
	bEq(t, "set", r.suppressed(), IDSet{p: {}, c: {}})
}

func TestRestoreRefusesANonNoteOrProtectedNote(t *testing.T) {
	r := newBRig(t)
	a := r.note("A", nil, nil)
	bSuppress(t, r, false, a)
	memory := r.mintNode("Memory", "m")
	r.edge(memory, SuppressedPredicate, chaosdial.Literal(SuppressedValue))
	admits := len(r.fx.Admits)

	_, err := RestoreNotes(bg, r.fx, scope, []string{a, memory}, nil)
	miss := bRefusals(t, err)
	bEq(t, "detail", miss.Detail, "1 of 2 id(s) refused; nothing was written")
	bEq(t, "refused", miss.Refused[0].Code, "not_a_note")
	bEq(t, "admits", len(r.fx.Admits), admits)
	if !r.suppressed().Has(a) {
		t.Error("the note was restored")
	}
}

func TestSuppressMarkerRules(t *testing.T) {
	r := newBRig(t)
	other := r.note("Other graph", nil, nil)
	res, err := r.fx.Admit(bg, []chaosdial.Op{bMarker(other)}, "mnemosyne", nil)
	if err != nil || !res.Admitted {
		t.Fatal(err)
	}
	admits := len(r.fx.Admits)
	back := bRestore(t, r, other)
	bEq(t, "other graph", back.Notes, []NoteRestore{{NodeID: other, Status: "not_suppressed"}})
	bEq(t, "admits", len(r.fx.Admits), admits)
	bEq(t, "dry", bSuppress(t, r, true, other).Notes, []NoteSuppression{{NodeID: other, Status: "would_suppress"}})

	a, b, pinned := r.note("A", nil, nil), r.note("B", nil, nil), r.note("Pinned", nil, nil)
	r.edge(a, SuppressedPredicate, chaosdial.Literal("false"))
	r.edge(b, SuppressedPredicate, chaosdial.Node(SuppressedValue))
	r.edge(pinned, "pinned", chaosdial.Literal(SuppressedValue))
	bEq(t, "not markers", bSuppress(t, r, true, a, b, pinned).Notes, []NoteSuppression{
		{NodeID: a, Status: "would_suppress"}, {NodeID: b, Status: "would_suppress"}, {NodeID: pinned, Status: "would_suppress"},
	})
	bEq(t, "restore", bRestore(t, r, a, b, pinned).Totals, RestoreTotals{NotSuppressed: 3})
}

func TestRestoreOfAPurgedNoteWithOnlyItsSystemEdgeIsNotFound(t *testing.T) {
	r := newBRig(t)
	a := r.note("Mine", nil, nil)
	r.fx.Seed("Owner", "unclaimed", hex64("d"))
	r.edge(a, "ownedBy", chaosdial.Node(hex64("d")))
	bMustPurge(t, r, a)
	bEq(t, "restore", bRestore(t, r, a).Notes, []NoteRestore{{NodeID: a, Status: "not_found"}})
}

func TestSuppressAnIdWithNoFactsIsNotFound(t *testing.T) {
	r := newBRig(t)
	ghost := hex64("a")
	res := bSuppress(t, r, false, ghost)
	bEq(t, "notes", res.Notes, []NoteSuppression{{NodeID: ghost, Status: "not_found"}})
	bEq(t, "totals", res.Totals, SuppressTotals{NotFound: 1})
	if res.Tx != nil {
		t.Error("tx with nothing written")
	}
}

func TestSuppressedNotesAnswersTheScopedLiteralLookup(t *testing.T) {
	fx := chaosdial.NewFixture()
	lo, hi := hex64("0"), hex64("f")
	admit := func(from, predicate, value string) {
		if _, err := fx.Admit(bg, []chaosdial.Op{chaosdial.OpAdd(from, predicate, chaosdial.Literal(value))}, scope, nil); err != nil {
			t.Fatal(err)
		}
	}
	admit(hi, SuppressedPredicate, SuppressedValue)
	admit(lo, SuppressedPredicate, SuppressedValue)
	admit(hi, "other", SuppressedValue)
	set, err := SuppressedNotes(bg, fx, scope)
	if err != nil {
		t.Fatal(err)
	}
	bEq(t, "set", set, IDSet{lo: {}, hi: {}})
	elsewhere, _ := SuppressedNotes(bg, fx, "elsewhere")
	bEq(t, "elsewhere", len(elsewhere), 0)
}

func TestSuppressOverADoorWhosePlacedEdgesCarryNoGraph(t *testing.T) {
	r := newBRig(t)
	a := r.note("A", nil, nil)
	live := graphlessDial{r.fx}
	res, err := SuppressNotes(bg, live, scope, SuppressInput{IDs: []string{a}, DryRun: ptr(false)}, nil)
	if err != nil || res.Notes[0].Status != "suppressed" {
		t.Fatalf("suppress: %v %+v", err, res)
	}
	res, err = SuppressNotes(bg, live, scope, SuppressInput{IDs: []string{a}, DryRun: ptr(false)}, nil)
	if err != nil || res.Notes[0].Status != "already_suppressed" {
		t.Fatalf("re-suppress: %v %+v", err, res)
	}
	back, err := RestoreNotes(bg, live, scope, []string{a}, nil)
	if err != nil || back.Notes[0].Status != "restored" {
		t.Fatalf("restore: %v %+v", err, back)
	}
	bEq(t, "set", len(r.suppressed()), 0)
	bEq(t, "ops", r.fx.Admits[len(r.fx.Admits)-1].Ops, []chaosdial.Op{
		chaosdial.OpRemove(a, SuppressedPredicate, chaosdial.Literal(SuppressedValue), chaosdial.ScopeHash(scope)),
	})
}

func TestSuppressAndRestoreArgumentsAndFailurePaths(t *testing.T) {
	r := newBRig(t)
	id := hex64("a")
	_, err := SuppressNotes(bg, r.fx, scope, SuppressInput{}, nil)
	bEq(t, "empty", asMiss[*DeleteNotesError](t, err).Detail, "ids is empty")
	_, err = RestoreNotes(bg, r.fx, scope, []string{id, id}, nil)
	bEq(t, "repeated", asMiss[*DeleteNotesError](t, err).Detail, id+" is repeated")

	bare := bareDial{r.fx}
	_, err = SuppressNotes(bg, bare, scope, SuppressInput{IDs: []string{id}}, nil)
	bEq(t, "suppress unsupported", err, error(errUnplaced))
	_, err = RestoreNotes(bg, bare, scope, []string{id}, nil)
	bEq(t, "restore unsupported", err, error(errUnplaced))

	a, b := r.note("A", nil, nil), r.note("B", nil, nil)
	bSuppress(t, r, false, b)
	violations := []any{map[string]any{"rule": "no"}}
	refusing := &scriptedDial{Fixture: r.fx, refuseFrom: 1, violations: violations}
	_, err = SuppressNotes(bg, refusing, scope, SuppressInput{IDs: []string{a}, DryRun: ptr(false)}, nil)
	miss := asMiss[*DeleteNotesError](t, err)
	bEq(t, "suppress refusal", [2]string{miss.Code, miss.Detail}, [2]string{"admit_refused", "the gate refused the suppression; nothing was written"})
	bEq(t, "suppress violations", miss.Violations, violations)
	_, err = RestoreNotes(bg, refusing, scope, []string{b}, nil)
	miss = asMiss[*DeleteNotesError](t, err)
	bEq(t, "restore refusal", [2]string{miss.Code, miss.Detail}, [2]string{"admit_refused", "the gate refused the restore; nothing was written"})
	bEq(t, "restore violations", miss.Violations, violations)
}

func TestSuppressWidenedTypes(t *testing.T) {
	r := newBRig(t)
	gov := "Governance"
	g, err := CreateNote(bg, r.fx, scope, CreateNoteInput{Title: "Rule", Type: &gov}, r.tags, nil)
	if err != nil {
		t.Fatal(err)
	}
	task := r.mintNode("Task", "task")
	r.edge(task, "hasType", chaosdial.Literal("Task"))
	widened := NoteTypeSet{"Note", "Governance"}

	_, err = SuppressNotes(bg, r.fx, scope, SuppressInput{IDs: []string{g.NodeID}}, nil)
	bEq(t, "default refuses", bRefusals(t, err).Refused[0].Detail, g.NodeID+" carries no hasType=Note edge")
	_, err = SuppressNotes(bg, r.fx, scope, SuppressInput{IDs: []string{task}}, widened)
	bEq(t, "names the types", bRefusals(t, err).Refused[0].Detail, task+" carries no hasType=Note|Governance edge")
	res, err := SuppressNotes(bg, r.fx, scope, SuppressInput{IDs: []string{g.NodeID}, DryRun: ptr(false)}, widened)
	if err != nil || res.Notes[0].Status != "suppressed" {
		t.Fatalf("widened suppress: %v %+v", err, res)
	}
	back, err := RestoreNotes(bg, r.fx, scope, []string{g.NodeID}, widened)
	if err != nil || back.Notes[0].Status != "restored" {
		t.Fatalf("widened restore: %v %+v", err, back)
	}
	bEq(t, "default types", NoteTypeSet(nil).OrDefault(), NoteTypes)
	bEq(t, "kept types", widened.OrDefault(), widened)
}

func TestVisibleKeepsOrderAndPassesEverythingWhenNothingHides(t *testing.T) {
	items := []string{"c", "a", "b"}
	id := func(x string) string { return x }
	bEq(t, "none hidden", Visible(items, IDSet{}, id), []string{"c", "a", "b"})
	bEq(t, "one hidden", Visible(items, IDSet{"a": {}}, id), []string{"c", "b"})
}

func bSuppressScenario(r *bRig) (suppressed, live string) {
	suppressed = r.note("Hidden", nil, nil)
	live = r.note("Live", nil, nil)
	r.fx.Seed("Owner", "calliope", hex64("c"))
	r.edge(live, "ownedBy", chaosdial.Node(hex64("c")))
	r.edge(suppressed, "ownedBy", chaosdial.Node(hex64("c")))
	_, _ = r.fx.Admit(bg, []chaosdial.Op{bMarker(suppressed)}, scope, nil)
	return suppressed, live
}

func TestSuppressFaultsAtEveryDialCall(t *testing.T) {
	var hidden, live string
	build := func() *chaosdial.Fixture {
		r := newBRig(t)
		hidden, live = bSuppressScenario(r)
		return r.fx
	}
	for _, dry := range []bool{true, false} {
		sweepFaults(t, build, func(d *faultDial) error {
			_, err := SuppressNotes(bg, d, scope, SuppressInput{IDs: []string{live, hidden}, DryRun: ptr(dry)}, nil)
			return err
		})
	}
	sweepFaults(t, build, func(d *faultDial) error {
		_, err := RestoreNotes(bg, d, scope, []string{hidden, live}, nil)
		return err
	})
}
