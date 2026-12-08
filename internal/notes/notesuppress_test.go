package notes

import (
	"slices"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func bSuppress(t *testing.T, r *bRig, dry bool, ids ...string) SuppressNotesResult {
	t.Helper()
	res, err := SuppressNotes(bg(), r.fx, scope, SuppressInput{IDs: ids, DryRun: new(dry)}, nil)
	if err != nil {
		t.Fatalf("suppress: %v", err)
	}

	return res
}

func bRestore(t *testing.T, r *bRig, ids ...string) RestoreNotesResult {
	t.Helper()
	res, err := RestoreNotes(bg(), r.fx, scope, ids, nil)
	if err != nil {
		t.Fatalf("restore: %v", err)
	}

	return res
}

func bMarker(a string) chaosdial.Op {
	return chaosdial.OpAdd(a, SuppressedPredicate, chaosdial.Literal(SuppressedValue))
}

func TestSuppressHidesAndRestoreBringsBackEveryEdge(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	parent := bRig.note("Parent", nil, nil)
	arg := bRig.note("A", []string{"t"}, &parent)
	referrer := bRig.note("Ref", nil, nil)
	bRig.edge(referrer, testRelated, chaosdial.Node(arg))
	bRig.edge(arg, "status", chaosdial.Literal("seed"))
	out, _ := bRig.fx.PlacedEdges(bg(), arg)
	placedEdge, _ := bRig.fx.Referrers(bg(), arg)

	res := bSuppress(t, bRig, false, arg)
	bEq(t, testNotes, res.Notes, []NoteSuppression{{NodeID: arg, Status: suppressed}})
	bEq(t, "totals", res.Totals, SuppressTotals{Suppressed: 1})
	bEq(t, "mode", res.Mode, "suppress")
	if res.Tx == nil {
		t.Error("no tx on a write")
	}
	if !bRig.suppressed().Has(arg) {
		t.Error("the note is not in the suppressed set")
	}
	during, _ := bRig.fx.PlacedEdges(bg(), arg)
	bEq(t, "during out", during, append(slices.Clone(out), chaosdial.PlacedEdge{
		Subject: arg, Predicate: SuppressedPredicate, Value: SuppressedValue, Domain: chaosdial.DomainScalar,
		Graph: chaosdial.ScopeHash(scope),
	}))
	duringIn, _ := bRig.fx.Referrers(bg(), arg)
	bEq(t, "during in", duringIn, placedEdge)
	last := bRig.fx.Admits[len(bRig.fx.Admits)-1]
	bEq(t, "marker admit", last, chaosdial.AdmitCall{Ops: []chaosdial.Op{bMarker(arg)}, Scope: scope})

	back := bRestore(t, bRig, arg)
	bEq(t, restored, back.Notes, []NoteRestore{{NodeID: arg, Status: restored}})
	bEq(t, "restore totals", back.Totals, RestoreTotals{Restored: 1})
	after, _ := bRig.fx.PlacedEdges(bg(), arg)
	bEq(t, "after out", after, out)
	afterIn, _ := bRig.fx.Referrers(bg(), arg)
	bEq(t, "after in", afterIn, placedEdge)
	last = bRig.fx.Admits[len(bRig.fx.Admits)-1]
	bEq(t, "restore admit", last, chaosdial.AdmitCall{
		Ops: []chaosdial.Op{chaosdial.OpRemove(
			arg,
			SuppressedPredicate,
			chaosdial.Literal(SuppressedValue),
			chaosdial.ScopeHash(scope),
		)},
		Scope: scope,
	})
	bEq(t, "set", len(bRig.suppressed()), 0)
}

func TestSuppressIsIdempotent(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	arg, buf := bRig.note("A", nil, nil), bRig.note("B", nil, nil)
	bSuppress(t, bRig, false, arg)
	admits := len(bRig.fx.Admits)

	again := bSuppress(t, bRig, false, arg)
	bEq(t, testNotes, again.Notes, []NoteSuppression{{NodeID: arg, Status: alreadySuppressed}})
	bEq(t, "totals", again.Totals, SuppressTotals{AlreadySuppressed: 1})
	if again.Tx != nil {
		t.Error("tx on a no-op")
	}
	bEq(t, "admits", len(bRig.fx.Admits), admits)

	mixed := bSuppress(t, bRig, false, arg, buf)
	bEq(
		t,
		"mixed",
		mixed.Notes,
		[]NoteSuppression{{NodeID: arg, Status: alreadySuppressed}, {NodeID: buf, Status: suppressed}},
	)
	bEq(t, "mixed totals", mixed.Totals, SuppressTotals{Suppressed: 1, AlreadySuppressed: 1})
	if mixed.Tx == nil {
		t.Error("no tx on a write")
	}
	bEq(t, "one admit", len(bRig.fx.Admits), admits+1)
}

func TestRestoreIsIdempotent(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	a := bRig.note("A", nil, nil)
	bSuppress(t, bRig, false, a)
	bRestore(t, bRig, a)
	admits := len(bRig.fx.Admits)
	again := bRestore(t, bRig, a)
	bEq(t, testNotes, again.Notes, []NoteRestore{{NodeID: a, Status: "not_suppressed"}})
	bEq(t, "totals", again.Totals, RestoreTotals{NotSuppressed: 1})
	if again.Tx != nil {
		t.Error("tx on a no-op")
	}
	bEq(t, "admits", len(bRig.fx.Admits), admits)
}

func TestSuppressDryRunDefaultsAndWritesNothing(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	arg := bRig.note("A", []string{"t"}, nil)
	admits := len(bRig.fx.Admits)
	res, err := SuppressNotes(bg(), bRig.fx, scope, SuppressInput{IDs: []string{arg}}, nil)
	asserts.NoErr(t, err)
	if !res.DryRun || res.Tx != nil {
		t.Errorf("dry = %v tx = %v", res.DryRun, res.Tx)
	}
	bEq(t, testNotes, res.Notes, []NoteSuppression{{NodeID: arg, Status: wouldSuppress}})
	bEq(t, "totals", res.Totals, SuppressTotals{Suppressed: 1})
	bEq(t, "admits", len(bRig.fx.Admits), admits)
	bEq(t, "set", len(bRig.suppressed()), 0)
}

func TestSuppressProtectionRuleAppliesToBothVerbs(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	arg := bRig.note("A", nil, nil)
	thing := bRig.mintNode("Thing", "thing")
	bRig.edge(thing, "x", chaosdial.Literal("y"))
	archived := bRig.note("Archived", nil, nil)
	bRig.edge(archived, "isArchived", chaosdial.Literal("true"))
	claimed := bRig.note("Claimed", nil, nil)
	bRig.fx.Seed("Owner", "Mnemosyne", hex64("c"))
	bRig.edge(claimed, ownedby, chaosdial.Node(hex64("c")))
	pool := bRig.note("Parent", nil, nil)
	client := bRig.note("Child", nil, &pool)
	admits := len(bRig.fx.Admits)

	for _, key := range []struct {
		ids  []string
		code string
	}{
		{[]string{arg, thing}, notANote},
		{[]string{archived}, protected},
		{[]string{claimed}, protected},
		{[]string{pool}, "has_children"},
	} {
		_, err := SuppressNotes(bg(), bRig.fx, scope, SuppressInput{IDs: key.ids, DryRun: new(false)}, nil)
		bEq(t, "suppress "+key.code, bRefusals(t, err).Refused[0].Code, key.code)
		_, err = bPurge(bRig, key.ids...)
		bEq(t, "purge "+key.code, bRefusals(t, err).Refused[0].Code, key.code)
	}
	bEq(t, "admits", len(bRig.fx.Admits), admits)

	res := bSuppress(t, bRig, false, pool, client)
	bEq(t, "with the child", res.Totals.Suppressed, 2)
	bEq(t, "set", bRig.suppressed(), IDSet{pool: {}, client: {}})
}

func TestRestoreRefusesANonNoteOrProtectedNote(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	arg := bRig.note("A", nil, nil)
	bSuppress(t, bRig, false, arg)
	memory := bRig.mintNode("Memory", "m")
	bRig.edge(memory, SuppressedPredicate, chaosdial.Literal(SuppressedValue))
	admits := len(bRig.fx.Admits)

	_, err := RestoreNotes(bg(), bRig.fx, scope, []string{arg, memory}, nil)
	miss := bRefusals(t, err)
	bEq(t, "detail", miss.Detail, "1 of 2 id(s) refused; nothing was written")
	bEq(t, "refused", miss.Refused[0].Code, notANote)
	bEq(t, "admits", len(bRig.fx.Admits), admits)
	if !bRig.suppressed().Has(arg) {
		t.Error("the note was restored")
	}
}

func TestSuppressMarkerRules(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	other := bRig.note("Other graph", nil, nil)
	res, err := bRig.fx.Admit(bg(), []chaosdial.Op{bMarker(other)}, "mnemosyne", nil)
	if err != nil || !res.Admitted {
		t.Fatal(err)
	}
	admits := len(bRig.fx.Admits)
	back := bRestore(t, bRig, other)
	bEq(t, "other graph", back.Notes, []NoteRestore{{NodeID: other, Status: "not_suppressed"}})
	bEq(t, "admits", len(bRig.fx.Admits), admits)
	bEq(t, "dry", bSuppress(t, bRig, true, other).Notes, []NoteSuppression{{NodeID: other, Status: wouldSuppress}})

	arg, buf, pinned := bRig.note("A", nil, nil), bRig.note("B", nil, nil), bRig.note("Pinned", nil, nil)
	bRig.edge(arg, SuppressedPredicate, chaosdial.Literal("false"))
	bRig.edge(buf, SuppressedPredicate, chaosdial.Node(SuppressedValue))
	bRig.edge(pinned, "pinned", chaosdial.Literal(SuppressedValue))
	bEq(t, "not markers", bSuppress(t, bRig, true, arg, buf, pinned).Notes, []NoteSuppression{
		{NodeID: arg, Status: wouldSuppress}, {NodeID: buf, Status: wouldSuppress}, {NodeID: pinned, Status: wouldSuppress},
	})
	bEq(t, "restore", bRestore(t, bRig, arg, buf, pinned).Totals, RestoreTotals{NotSuppressed: 3})
}

func TestRestoreOfAPurgedNoteWithOnlyItsSystemEdgeIsNotFound(t *testing.T) {
	t.Parallel()
	r := newBRig(t)
	a := r.note("Mine", nil, nil)
	r.fx.Seed("Owner", "unclaimed", hex64("d"))
	r.edge(a, ownedby, chaosdial.Node(hex64("d")))
	bMustPurge(t, r, a)
	bEq(t, "restore", bRestore(t, r, a).Notes, []NoteRestore{{NodeID: a, Status: notFound}})
}

func TestSuppressAnIdWithNoFactsIsNotFound(t *testing.T) {
	t.Parallel()
	r := newBRig(t)
	ghost := hex64("a")
	res := bSuppress(t, r, false, ghost)
	bEq(t, testNotes, res.Notes, []NoteSuppression{{NodeID: ghost, Status: notFound}})
	bEq(t, "totals", res.Totals, SuppressTotals{NotFound: 1})
	if res.Tx != nil {
		t.Error("tx with nothing written")
	}
}

func TestSuppressedNotesAnswersTheScopedLiteralLookup(t *testing.T) {
	t.Parallel()
	fixture := chaosdial.NewFixture()
	low, high := hex64("0"), hex64("f")
	admit := func(from, predicate, value string) {
		_, err := fixture.Admit(bg(), []chaosdial.Op{chaosdial.OpAdd(from, predicate, chaosdial.Literal(value))}, scope, nil)
		asserts.NoErr(t, err)
	}
	admit(high, SuppressedPredicate, SuppressedValue)
	admit(low, SuppressedPredicate, SuppressedValue)
	admit(high, testOther, SuppressedValue)
	set, err := SuppressedNotes(bg(), fixture, scope)
	asserts.NoErr(t, err)
	bEq(t, "set", set, IDSet{low: {}, high: {}})
	elsewhere, _ := SuppressedNotes(bg(), fixture, "elsewhere")
	bEq(t, "elsewhere", len(elsewhere), 0)
}

func TestSuppressOverADoorWhosePlacedEdgesCarryNoGraph(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	arg := bRig.note("A", nil, nil)
	live := graphlessDial{bRig.fx}
	res, err := SuppressNotes(bg(), live, scope, SuppressInput{IDs: []string{arg}, DryRun: new(false)}, nil)
	if err != nil || res.Notes[0].Status != suppressed {
		t.Fatalf("suppress: %v %+v", err, res)
	}
	res, err = SuppressNotes(bg(), live, scope, SuppressInput{IDs: []string{arg}, DryRun: new(false)}, nil)
	if err != nil || res.Notes[0].Status != alreadySuppressed {
		t.Fatalf("re-suppress: %v %+v", err, res)
	}
	back, err := RestoreNotes(bg(), live, scope, []string{arg}, nil)
	if err != nil || back.Notes[0].Status != restored {
		t.Fatalf("restore: %v %+v", err, back)
	}
	bEq(t, "set", len(bRig.suppressed()), 0)
	bEq(t, "ops", bRig.fx.Admits[len(bRig.fx.Admits)-1].Ops, []chaosdial.Op{
		chaosdial.OpRemove(arg, SuppressedPredicate, chaosdial.Literal(SuppressedValue), chaosdial.ScopeHash(scope)),
	})
}

func TestSuppressAndRestoreArgumentsAndFailurePaths(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	ident := hex64("a")
	_, err := SuppressNotes(bg(), bRig.fx, scope, SuppressInput{}, nil)
	bEq(t, "empty", asMiss[*DeleteNotesError](t, err).Detail, "ids is empty")
	_, err = RestoreNotes(bg(), bRig.fx, scope, []string{ident, ident}, nil)
	bEq(t, "repeated", asMiss[*DeleteNotesError](t, err).Detail, ident+" is repeated")

	bare := bareDial{bRig.fx}
	_, err = SuppressNotes(bg(), bare, scope, SuppressInput{IDs: []string{ident}}, nil)
	bEq(t, "suppress unsupported", err, error(errUnplaced))
	_, err = RestoreNotes(bg(), bare, scope, []string{ident}, nil)
	bEq(t, "restore unsupported", err, error(errUnplaced))

	a, buf := bRig.note("A", nil, nil), bRig.note("B", nil, nil)
	bSuppress(t, bRig, false, buf)
	violations := []any{map[string]any{testRule: "no"}}
	refusing := &scriptedDial{Fixture: bRig.fx, refuseFrom: 1, violations: violations}
	_, err = SuppressNotes(bg(), refusing, scope, SuppressInput{IDs: []string{a}, DryRun: new(false)}, nil)
	miss := asMiss[*DeleteNotesError](t, err)
	bEq(
		t,
		"suppress refusal",
		[2]string{miss.Code, miss.Detail},
		[2]string{admitRefused, "the gate refused the suppression; nothing was written"},
	)
	bEq(t, "suppress violations", miss.Violations, violations)
	_, err = RestoreNotes(bg(), refusing, scope, []string{buf}, nil)
	miss = asMiss[*DeleteNotesError](t, err)
	bEq(
		t,
		"restore refusal",
		[2]string{miss.Code, miss.Detail},
		[2]string{admitRefused, "the gate refused the restore; nothing was written"},
	)
	bEq(t, "restore violations", miss.Violations, violations)
}

func TestSuppressWidenedTypes(t *testing.T) {
	t.Parallel()
	bRig := newBRig(t)
	gov := testGovernance
	createNoteResult, err := CreateNote(bg(), bRig.fx, scope, CreateNoteInput{Title: "Rule", Type: &gov}, bRig.tags, nil)
	asserts.NoErr(t, err)
	task := bRig.mintNode("Task", "task")
	bRig.edge(task, hastype, chaosdial.Literal("Task"))
	widened := NoteTypeSet{testNote, testGovernance}

	_, err = SuppressNotes(bg(), bRig.fx, scope, SuppressInput{IDs: []string{createNoteResult.NodeID}}, nil)
	bEq(t, "default refuses", bRefusals(t, err).Refused[0].Detail, createNoteResult.NodeID+" carries no hasType=Note edge")
	_, err = SuppressNotes(bg(), bRig.fx, scope, SuppressInput{IDs: []string{task}}, widened)
	bEq(t, "names the types", bRefusals(t, err).Refused[0].Detail, task+" carries no hasType=Note|Governance edge")
	res, err := SuppressNotes(
		bg(),
		bRig.fx,
		scope,
		SuppressInput{IDs: []string{createNoteResult.NodeID}, DryRun: new(false)},
		widened,
	)
	if err != nil || res.Notes[0].Status != suppressed {
		t.Fatalf("widened suppress: %v %+v", err, res)
	}
	back, err := RestoreNotes(bg(), bRig.fx, scope, []string{createNoteResult.NodeID}, widened)
	if err != nil || back.Notes[0].Status != restored {
		t.Fatalf("widened restore: %v %+v", err, back)
	}
	bEq(t, "default types", NoteTypeSet(nil).OrDefault(), NoteTypes())
	bEq(t, "kept types", widened.OrDefault(), widened)
}

func TestVisibleKeepsOrderAndPassesEverythingWhenNothingHides(t *testing.T) {
	t.Parallel()
	items := []string{"c", "a", "b"}
	id := func(x string) string { return x }
	bEq(t, "none hidden", Visible(items, IDSet{}, id), []string{"c", "a", "b"})
	bEq(t, "one hidden", Visible(items, IDSet{"a": {}}, id), []string{"c", "b"})
}

func bSuppressScenario(reader *bRig) (string, string) {
	suppressed := reader.note("Hidden", nil, nil)
	live := reader.note("Live", nil, nil)
	reader.fx.Seed("Owner", "calliope", hex64("c"))
	reader.edge(live, ownedby, chaosdial.Node(hex64("c")))
	reader.edge(suppressed, ownedby, chaosdial.Node(hex64("c")))
	_, _ = reader.fx.Admit(bg(), []chaosdial.Op{bMarker(suppressed)}, scope, nil)

	return suppressed, live
}

func TestSuppressFaultsAtEveryDialCall(t *testing.T) {
	t.Parallel()
	var hidden, live string
	build := func() *chaosdial.Fixture {
		r := newBRig(t)
		hidden, live = bSuppressScenario(r)

		return r.fx
	}
	for _, dry := range []bool{true, false} {
		sweepFaults(t, build, func(d *faultDial) error {
			_, err := SuppressNotes(bg(), d, scope, SuppressInput{IDs: []string{live, hidden}, DryRun: new(dry)}, nil)

			return err
		})
	}
	sweepFaults(t, build, func(d *faultDial) error {
		_, err := RestoreNotes(bg(), d, scope, []string{hidden, live}, nil)

		return err
	})
}
