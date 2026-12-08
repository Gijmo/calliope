package chaosdial

import (
	"context"
	"errors"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"
)

func silent(string) {}

func TestEnsureNotesRootMintsOnFirstEnsure(t *testing.T) {
	t.Parallel()
	fixture := NewFixture()
	root, err := EnsureNotesRoot(bg(), fixture, scope, silent)
	asserts.NoErr(t, err)
	if !IsNodeToken(root) || len(fixture.Admits) != 2 {
		t.Fatalf("root = %q, admits = %d", root, len(fixture.Admits))
	}
	same(t, "mint", asJSON(t, fixture.Admits[0].Ops), asJSON(t, []Op{OpCreate(NoteRootKind, NoteRootLabel)}))
	if fixture.Admits[0].Scope != scope {
		t.Errorf("scope = %q", fixture.Admits[0].Scope)
	}
	preds := []string{asStr(fixture.Admits[1].Ops[0][predicate2]), asStr(fixture.Admits[1].Ops[1][predicate2])}
	same(t, "edge predicates", preds, []string{hasname, AnchorsRole})
}

func TestEnsureNotesRootReturnsTheStandingRootWithoutAdmit(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	first, _ := EnsureNotesRoot(bg(), f, scope, silent)
	before := len(f.Admits)
	second, err := EnsureNotesRoot(bg(), f, scope, silent)
	if err != nil || second != first || len(f.Admits) != before {
		t.Errorf("second ensure = %q, %v; admits %d -> %d", second, err, before, len(f.Admits))
	}
}

func TestEnsureNotesRootHonoursASeededRoot(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	token := hex64("a")[:2] + hex64("b")[2:]
	f.Seed(NoteRootKind, NoteRootLabel, token)
	got, err := EnsureNotesRoot(bg(), f, scope, silent)
	if err != nil || got != token || len(f.Admits) != 0 {
		t.Errorf("got %q, %v, admits %d", got, err, len(f.Admits))
	}
}

func TestEnsureNotesRootRefusedMint(t *testing.T) {
	t.Parallel()
	f := NewFixture()
	f.RefuseAll([]any{map[string]any{"rule": testNope}})
	_, err := EnsureNotesRoot(bg(), f, scope, silent)
	wantErr(t, err, CodeAdmitRefused, "ensureNotesRoot: mint refused")
}

// scripted is a Dial that answers FindByName and Admit from queues.
type scripted struct {
	Dial

	finds    [][]string
	admits   []AdmitResult
	admitted []AdmitCall
}

func (s *scripted) FindByName(context.Context, string, string) ([]string, error) {
	if len(s.finds) == 0 {
		return []string{}, nil
	}
	next := s.finds[0]
	s.finds = s.finds[1:]

	return next, nil
}

func (s *scripted) Admit(_ context.Context, ops []Op, sc string, _ []Expect) (AdmitResult, error) {
	s.admitted = append(s.admitted, AdmitCall{Ops: ops, Scope: sc})
	if len(s.admits) == 0 {
		return AdmitResult{}, errNoScriptedAdmit
	}
	next := s.admits[0]
	s.admits = s.admits[1:]

	return next, nil
}

func okMint(minted ...string) AdmitResult {
	return AdmitResult{Admitted: true, Minted: minted, Violations: []any{}}
}

func TestEnsureNotesRootDecisionTree(t *testing.T) {
	t.Parallel()
	t.Run("several standing roots: the lowest wins and the twins are logged", ensureRootSeveralStandingRootsThe)
	t.Run("one standing root logs nothing", ensureRootOneStandingRootLogs)
	t.Run("a mint that is not exactly one admitted token is refused", ensureRootAMintThatIs)
	t.Run("a minted list holding no token is a bad_result", ensureRootAMintedListHolding)
	t.Run("the edge batch names the root and anchors its role, in scope", ensureRootTheEdgeBatchNames)
	t.Run("a refused edge batch is an admit_refused carrying the violations", ensureRootARefusedEdgeBatch)
	t.Run("a mint race: the lowest twin wins and the race is logged", ensureRootAMintRaceThe)
	t.Run("a re-find that names one other node adopts it, silently", ensureRootAReFindThat)
	t.Run("an empty re-find keeps this mint", ensureRootAnEmptyReFind)
}

func ensureRootSeveralStandingRootsThe(t *testing.T) {
	t.Parallel()
	var logged []string
	d := &scripted{finds: [][]string{{"bb", "aa", "cc"}}}
	got, err := EnsureNotesRoot(bg(), d, scope, func(m string) { logged = append(logged, m) })
	if err != nil || got != "aa" {
		t.Fatalf("got %q, %v", got, err)
	}
	same(t, "log", logged, []string{"ensureNotesRoot: 3 root twins on the dictionary — using lowest aa"})
}

func ensureRootOneStandingRootLogs(t *testing.T) {
	t.Parallel()
	var logged []string
	d := &scripted{finds: [][]string{{"bb"}}}
	got, _ := EnsureNotesRoot(bg(), d, scope, func(m string) { logged = append(logged, m) })
	if got != "bb" || len(logged) != 0 {
		t.Errorf("got %q, log %v", got, logged)
	}
}

func ensureRootAMintThatIs(t *testing.T) {
	t.Parallel()
	viol := []any{map[string]any{"r": 1}}
	for _, mint := range []AdmitResult{
		{Admitted: false, Minted: []string{"t"}, Violations: viol},
		{Admitted: true, Minted: []string{}, Violations: viol},
		{Admitted: true, Minted: []string{"a", "b"}, Violations: viol},
	} {
		d := &scripted{finds: [][]string{{}}, admits: []AdmitResult{mint}}
		_, err := EnsureNotesRoot(bg(), d, scope, silent)
		wantErr(t, err, CodeAdmitRefused, "ensureNotesRoot: mint refused")
		var e *Error
		if asError(err, &e) {
			same(t, "violations", e.Violations, viol)
		}
	}
}

func ensureRootAMintedListHolding(t *testing.T) {
	t.Parallel()
	d := &scripted{finds: [][]string{{}}, admits: []AdmitResult{okMint("")}}
	_, err := EnsureNotesRoot(bg(), d, scope, silent)
	wantErr(t, err, CodeBadResult, "ensureNotesRoot: no minted token")
}

func ensureRootTheEdgeBatchNames(t *testing.T) {
	t.Parallel()
	d := &scripted{finds: [][]string{{}, {}}, admits: []AdmitResult{okMint("tok"), okMint()}}
	got, err := EnsureNotesRoot(bg(), d, scope, silent)
	if err != nil || got != "tok" {
		t.Fatalf("got %q, %v", got, err)
	}
	same(t, "edge batch", asJSON(t, d.admitted[1]), asJSON(t, AdmitCall{Scope: scope, Ops: []Op{
		OpAdd("tok", hasname, Literal("Notes")),
		OpAdd("tok", AnchorsRole, Literal("Notes")),
	}}))
}

func ensureRootARefusedEdgeBatch(t *testing.T) {
	t.Parallel()
	viol := []any{map[string]any{"v": 2}}
	d := &scripted{
		finds:  [][]string{{}},
		admits: []AdmitResult{okMint("tok"), {Admitted: false, Minted: []string{}, Violations: viol}},
	}
	_, err := EnsureNotesRoot(bg(), d, scope, silent)
	wantErr(t, err, CodeAdmitRefused, "ensureNotesRoot: edge admit refused")
	var e *Error
	if asError(err, &e) {
		same(t, "violations", e.Violations, viol)
	}
}

func ensureRootAMintRaceThe(t *testing.T) {
	t.Parallel()
	var logged []string
	d := &scripted{finds: [][]string{{}, {"zz", "aa"}}, admits: []AdmitResult{okMint("tok"), okMint()}}
	got, _ := EnsureNotesRoot(bg(), d, scope, func(m string) { logged = append(logged, m) })
	if got != "aa" {
		t.Errorf("got %q", got)
	}
	same(t, "log", logged, []string{"ensureNotesRoot: mint race — 2 twins; winner aa, this mint tok"})
}

func ensureRootAReFindThat(t *testing.T) {
	t.Parallel()
	var logged []string
	d := &scripted{finds: [][]string{{}, {"only"}}, admits: []AdmitResult{okMint("tok"), okMint()}}
	got, _ := EnsureNotesRoot(bg(), d, scope, func(m string) { logged = append(logged, m) })
	if got != "only" || len(logged) != 0 {
		t.Errorf("got %q, log %v", got, logged)
	}
}

func ensureRootAnEmptyReFind(t *testing.T) {
	t.Parallel()
	d := &scripted{finds: [][]string{{}, {}}, admits: []AdmitResult{okMint("tok"), okMint()}}
	if got, _ := EnsureNotesRoot(bg(), d, scope, silent); got != "tok" {
		t.Errorf("got %q", got)
	}
}

func TestTenantScope(t *testing.T) {
	t.Parallel()
	env := func(vars map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) {
			v, ok := vars[k]

			return v, ok
		}
	}
	for _, tenant := range Tenants() {
		if got := TenantScope(tenant, env(nil)); got != tenant {
			t.Errorf("TenantScope(%s) = %q, want the bare name", tenant, got)
		}
	}
	same(t, "tenants", Tenants(), []string{notes, "documents", "comments", "governance", issues2, "threads"})
	vars := map[string]string{
		"CALLIOPE_NOTES_SCOPE": "n2", "CALLIOPE_DOCUMENTS_SCOPE": "d2", "CALLIOPE_COMMENTS_SCOPE": "c2",
		"CALLIOPE_GOVERNANCE_SCOPE": "g2", "CALLIOPE_ISSUES_SCOPE": "i2", "CALLIOPE_THREADS_SCOPE": "t2",
	}
	want := map[string]string{
		notes:        "n2",
		"documents":  "d2",
		"comments":   "c2",
		"governance": "g2",
		issues2:      "i2",
		"threads":    "t2",
	}
	for tenant, scopeName := range want {
		if got := TenantScope(tenant, env(vars)); got != scopeName {
			t.Errorf("TenantScope(%s) = %q, want %q", tenant, got, scopeName)
		}
	}
	if got := NotesScope(env(map[string]string{"CALLIOPE_NOTES_SCOPE": ""})); got != "" {
		t.Errorf("a variable set to the empty string is the scope, got %q", got)
	}
	if got := NotesScope(env(nil)); got != notes {
		t.Errorf("NotesScope = %q", got)
	}
}

var errNoScriptedAdmit = errors.New("no scripted admit")
