package notes

import (
	"errors"
	"strings"
	"testing"
	"time"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func bRev() RevisionRow {
	return RevisionRow{
		ID: 101, SchemaType: ptr("FileRevision"), Repo: ptr("vault"), CommitSHA: ptr("abc123"),
		FilePath: "Brain Soup/A Note.md", ChangeType: ptr("modified"), Authorship: ptr("human"),
		Summary: ptr("Sharpened the thesis."), SummaryModel: ptr("m"), GitBlobSHA: ptr("blob1"), ParentBlobSHA: ptr("blob0"),
		CapturedAt: ptr("2026-05-20T12:00:00.000Z"),
	}
}

func bIDs(rows []RevisionRow) []int64 {
	out := []int64{}
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

func bMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestFixtureRevisionStoreImportsIdPreservedAndReimportIsANoop(t *testing.T) {
	s := NewFixtureRevisionStore()
	bMust(t, s.ImportRevision(bg, bRev()))
	again := bRev()
	again.Summary = ptr("OVERWRITE ATTEMPT")
	bMust(t, s.ImportRevision(bg, again))
	rows, err := s.Revisions(bg, RevisionQuery{ID: ptr(int64(101))})
	bMust(t, err)
	if len(rows) != 1 || *rows[0].Summary != "Sharpened the thesis." {
		t.Errorf("rows = %+v", rows)
	}
	counts, _ := s.Counts(bg)
	bEq(t, "counts", counts, RevisionCounts{Revisions: 1})
	missing, _ := s.Revisions(bg, RevisionQuery{ID: ptr(int64(7))})
	bEq(t, "missing", missing, []RevisionRow{})
}

func TestFixtureRevisionStoreQueriesNewestFirstWithBlobShasIntact(t *testing.T) {
	s := NewFixtureRevisionStore()
	bMust(t, s.ImportRevision(bg, bRev()))
	newer := bRev()
	newer.ID, newer.CapturedAt, newer.GitBlobSHA, newer.ParentBlobSHA = 102, ptr("2026-05-21T12:00:00.000Z"), ptr("blob2"), ptr("blob1")
	bMust(t, s.ImportRevision(bg, newer))
	rows, _ := s.Revisions(bg, RevisionQuery{FilePath: ptr("Brain Soup/A Note.md")})
	bEq(t, "ids", bIDs(rows), []int64{102, 101})
	bEq(t, "blob", *rows[0].GitBlobSHA, "blob2")
}

func TestFixtureRevisionStoreFiltersLimitsAndOrdersTies(t *testing.T) {
	s := NewFixtureRevisionStore()
	row := func(id int64, path string, repo *string, captured *string) RevisionRow {
		return RevisionRow{ID: id, FilePath: path, Repo: repo, CapturedAt: captured}
	}
	stamp := ptr("2026-05-20T12:00:00.000Z")
	for _, r := range []RevisionRow{
		row(1, "a.md", ptr("vault"), stamp), row(2, "a.md", ptr("vault"), stamp), row(3, "b.md", nil, nil),
		row(4, "b.md", ptr("other"), ptr("2026-05-22T00:00:00.000Z")),
	} {
		bMust(t, s.ImportRevision(bg, r))
	}
	all, _ := s.Revisions(bg, RevisionQuery{})
	bEq(t, "newest first, ties by id desc, unstamped last", bIDs(all), []int64{4, 2, 1, 3})
	vault, _ := s.Revisions(bg, RevisionQuery{Repo: ptr("vault")})
	bEq(t, "repo", bIDs(vault), []int64{2, 1})
	b, _ := s.Revisions(bg, RevisionQuery{FilePath: ptr("b.md"), Repo: ptr("other")})
	bEq(t, "path and repo", bIDs(b), []int64{4})
	two, _ := s.Revisions(bg, RevisionQuery{Limit: ptr(2)})
	bEq(t, "limit", bIDs(two), []int64{4, 2})
	none, _ := s.Revisions(bg, RevisionQuery{Limit: ptr(-1)})
	bEq(t, "negative limit", bIDs(none), []int64{})
}

func TestFixtureRevisionStoreServesDeltasInStoredOrder(t *testing.T) {
	s := NewFixtureRevisionStore()
	bMust(t, s.ImportRevision(bg, bRev()))
	delta := func(id int64, op, object string) RevisionDeltaRow {
		return RevisionDeltaRow{ID: id, RevisionID: 101, Op: ptr(op), Subject: ptr("A Note"), Predicate: ptr("links_to"), Object: ptr(object)}
	}
	bMust(t, s.ImportDelta(bg, delta(2, "add", "Another Note")))
	bMust(t, s.ImportDelta(bg, delta(1, "remove", "stale")))
	bMust(t, s.ImportDelta(bg, delta(1, "OVERWRITE", "x")))
	bMust(t, s.ImportDelta(bg, RevisionDeltaRow{ID: 3, RevisionID: 999}))
	deltas, _ := s.DeltasFor(bg, 101)
	if len(deltas) != 2 || deltas[0].ID != 1 || *deltas[0].Op != "remove" || *deltas[1].Object != "Another Note" {
		t.Errorf("deltas = %+v", deltas)
	}
	counts, _ := s.Counts(bg)
	bEq(t, "counts", counts, RevisionCounts{Revisions: 1, Deltas: 3})
}

func TestFixtureRevisionStoreRecordsAuthorshipOncePerTransaction(t *testing.T) {
	s := NewFixtureRevisionStore()
	row := func(scope string, tx int64, by string) chaosdial.Authorship {
		return chaosdial.Authorship{Tx: tx, Scope: scope, AuthoredBy: by, Via: "star/charon", Verb: "write_container", JTI: "j"}
	}
	for _, r := range []chaosdial.Authorship{row("notes", 3, "human/ada"), row("notes", 2, "human/bob"), row("notes", 2, "human/dup"), row("docs", 2, "human/eve"), row("notes", 9, "human/zed")} {
		bMust(t, s.RecordAuthorship(bg, r))
	}
	got, _ := s.AuthorshipFor(bg, "notes", []int64{1, 2, 3})
	bEq(t, "rows", got, []chaosdial.Authorship{row("notes", 2, "human/bob"), row("notes", 3, "human/ada")})
	empty, _ := s.AuthorshipFor(bg, "notes", nil)
	bEq(t, "none asked", empty, []chaosdial.Authorship{})
}

func TestFixtureRevisionStoreSpendsAJtiOnce(t *testing.T) {
	s := NewFixtureRevisionStore()
	exp := time.Now().Unix() + 60
	first, err := s.ClaimJti(bg, "j1", exp)
	bMust(t, err)
	second, _ := s.ClaimJti(bg, "j1", exp)
	bEq(t, "claims", [2]bool{first, second}, [2]bool{true, false})
}

func bRevRow() []any {
	return []any{
		int64(101), "FileRevision", "vault", "abc123", "Brain Soup/A Note.md", nil, "modified", "human",
		"Sharpened.", "m", nil, "blob1", "blob0", time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC),
	}
}

func bCollapse(sql string) string { return strings.Join(strings.Fields(sql), " ") }

func TestPgRevisionStoreEnsureSchemaRunsTheDDL(t *testing.T) {
	db := &fakeDB{}
	bMust(t, NewPgRevisionStore(db, nil).EnsureSchema(bg))
	bEq(t, "sql", db.calls[0].sql, bCollapse(RevisionSchemaSQL))

	db = &fakeDB{answers: []answer{{err: errFault}}}
	err := NewPgRevisionStore(db, nil).EnsureSchema(bg)
	bEq(t, "error", err.Error(), "notes: revision schema: "+errFault.Error())
}

func TestPgRevisionStoreImports(t *testing.T) {
	db := &fakeDB{}
	s := NewPgRevisionStore(db, nil)
	r := bRev()
	bMust(t, s.ImportRevision(bg, r))
	c := db.calls[0]
	for _, want := range []string{
		"INSERT INTO file_revisions (" + revColumns + ")", "VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)", "ON CONFLICT (id) DO NOTHING",
	} {
		if !strings.Contains(c.sql, want) {
			t.Errorf("sql lacks %q: %s", want, c.sql)
		}
	}
	bEq(t, "args", [4]any{len(c.args), c.args[0], c.args[4], c.args[13]}, [4]any{14, int64(101), "Brain Soup/A Note.md", r.CapturedAt})

	d := RevisionDeltaRow{ID: 7, RevisionID: 101, Op: ptr("add"), Subject: ptr("s"), Predicate: ptr("p"), Object: ptr("o")}
	bMust(t, s.ImportDelta(bg, d))
	c = db.calls[1]
	if !strings.Contains(c.sql, "INSERT INTO revision_deltas (id, revision_id, op, subject, predicate, object)") || !strings.Contains(c.sql, "ON CONFLICT (id) DO NOTHING") {
		t.Errorf("delta sql = %s", c.sql)
	}
	bEq(t, "delta args", c.args, []any{int64(7), int64(101), d.Op, d.Subject, d.Predicate, d.Object})

	failing := NewPgRevisionStore(&fakeDB{answers: []answer{{err: errFault}, {err: errFault}}}, nil)
	bEq(t, "revision error", failing.ImportRevision(bg, r).Error(), "notes: import revision: "+errFault.Error())
	bEq(t, "delta error", failing.ImportDelta(bg, d).Error(), "notes: import delta: "+errFault.Error())
}

func TestPgRevisionStoreRevisionsByIdAndByFilters(t *testing.T) {
	db := &fakeDB{answers: []answer{{rows: [][]any{bRevRow()}}}}
	s := NewPgRevisionStore(db, nil)
	rows, err := s.Revisions(bg, RevisionQuery{ID: ptr(int64(101))})
	bMust(t, err)
	bEq(t, "by id sql", db.calls[0].sql, "SELECT "+revColumns+" FROM file_revisions WHERE id = $1")
	bEq(t, "by id args", db.calls[0].args, []any{int64(101)})
	if len(rows) != 1 || rows[0].FilePath != "Brain Soup/A Note.md" || *rows[0].CapturedAt != "2026-05-20T12:00:00.000Z" ||
		rows[0].PriorFilePath != nil || *rows[0].GitBlobSHA != "blob1" {
		t.Errorf("rows = %+v", rows)
	}

	zoned := bRevRow()
	zoned[13] = time.Date(2026, 5, 20, 8, 0, 0, 0, time.FixedZone("EDT", -4*3600))
	unstamped := bRevRow()
	unstamped[13] = nil
	db = &fakeDB{answers: []answer{{rows: [][]any{zoned, unstamped}}, {}, {}}}
	s = NewPgRevisionStore(db, nil)
	rows, err = s.Revisions(bg, RevisionQuery{FilePath: ptr("a.md"), Repo: ptr("vault"), Limit: ptr(5)})
	bMust(t, err)
	bEq(t, "captured", [2]any{*rows[0].CapturedAt, rows[1].CapturedAt}, [2]any{"2026-05-20T12:00:00.000Z", (*string)(nil)})
	bEq(t, "filtered sql", db.calls[0].sql, "SELECT "+revColumns+" FROM file_revisions WHERE file_path = $2 AND repo = $3 ORDER BY captured_at DESC NULLS LAST, id DESC LIMIT $1")
	bEq(t, "filtered args", db.calls[0].args, []any{5, "a.md", "vault"})

	_, err = s.Revisions(bg, RevisionQuery{Repo: ptr("vault")})
	bMust(t, err)
	bEq(t, "repo sql", db.calls[1].sql, "SELECT "+revColumns+" FROM file_revisions WHERE repo = $2 ORDER BY captured_at DESC NULLS LAST, id DESC LIMIT $1")
	bEq(t, "repo args", db.calls[1].args, []any{DefaultRevisionLimit, "vault"})
	_, err = s.Revisions(bg, RevisionQuery{})
	bMust(t, err)
	bEq(t, "bare sql", db.calls[2].sql, "SELECT "+revColumns+" FROM file_revisions ORDER BY captured_at DESC NULLS LAST, id DESC LIMIT $1")
}

func TestPgRevisionStoreFailuresCarryTheirSpelling(t *testing.T) {
	for _, a := range []answer{{err: errFault}, {rows: [][]any{bRevRow()}, scanErr: errFault}, {rowsErr: errFault}} {
		_, err := NewPgRevisionStore(&fakeDB{answers: []answer{a}}, nil).Revisions(bg, RevisionQuery{})
		if err == nil || !strings.HasPrefix(err.Error(), "notes: revisions: ") || !errors.Is(err, errFault) {
			t.Errorf("revisions error = %v", err)
		}
		_, err = NewPgRevisionStore(&fakeDB{answers: []answer{a}}, nil).DeltasFor(bg, 1)
		if err == nil || !strings.HasPrefix(err.Error(), "notes: deltas: ") || !errors.Is(err, errFault) {
			t.Errorf("deltas error = %v", err)
		}
		_, err = NewPgRevisionStore(&fakeDB{answers: []answer{a}}, nil).AuthorshipFor(bg, "notes", []int64{1})
		if err == nil || !strings.HasPrefix(err.Error(), "notes: authorship: ") || !errors.Is(err, errFault) {
			t.Errorf("authorship error = %v", err)
		}
	}
}

func TestPgRevisionStoreDeltasFor(t *testing.T) {
	db := &fakeDB{answers: []answer{{rows: [][]any{{int64(1), int64(101), "remove", "A", nil, "stale"}}}}}
	deltas, err := NewPgRevisionStore(db, nil).DeltasFor(bg, 101)
	bMust(t, err)
	bEq(t, "sql", db.calls[0].sql, "SELECT id, revision_id, op, subject, predicate, object FROM revision_deltas WHERE revision_id = $1 ORDER BY id")
	bEq(t, "args", db.calls[0].args, []any{int64(101)})
	if len(deltas) != 1 || deltas[0].ID != 1 || deltas[0].RevisionID != 101 || *deltas[0].Op != "remove" || deltas[0].Predicate != nil || *deltas[0].Object != "stale" {
		t.Errorf("deltas = %+v", deltas)
	}
}

func TestPgRevisionStoreAuthorship(t *testing.T) {
	row := chaosdial.Authorship{Tx: 4, Scope: "notes", AuthoredBy: "human/ada", Via: "star/charon", Verb: "write_container", JTI: "j"}
	db := &fakeDB{answers: []answer{{affected: 1}, {affected: 0}, {err: errFault}, {rows: [][]any{{"notes", int64(4), "human/ada", "star/charon", "write_container", "j"}}}}}
	s := NewPgRevisionStore(db, nil)
	bMust(t, s.RecordAuthorship(bg, row))
	bEq(t, "args", db.calls[0].args, []any{"notes", int64(4), "human/ada", "star/charon", "write_container", "j"})
	if !strings.Contains(db.calls[0].sql, "INSERT INTO write_authorship (scope, tx, authored_by, via, verb, jti)") || !strings.Contains(db.calls[0].sql, "ON CONFLICT (scope, tx) DO NOTHING") {
		t.Errorf("sql = %s", db.calls[0].sql)
	}
	bMust(t, s.RecordAuthorship(bg, row))
	bEq(t, "error", s.RecordAuthorship(bg, row).Error(), "notes: record authorship: "+errFault.Error())

	got, err := s.AuthorshipFor(bg, "notes", []int64{4})
	bMust(t, err)
	bEq(t, "rows", got, []chaosdial.Authorship{row})
	bEq(t, "query args", db.calls[3].args, []any{"notes", []int64{4}})
	before := len(db.calls)
	none, err := s.AuthorshipFor(bg, "notes", nil)
	bMust(t, err)
	bEq(t, "no txs", [2]any{none, len(db.calls)}, [2]any{[]chaosdial.Authorship{}, before})
}

func TestPgRevisionStoreClaimJtiPrunesThenInserts(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	db := &fakeDB{answers: []answer{{}, {affected: 1}, {}, {affected: 0}, {err: errFault}, {}, {err: errFault}}}
	s := NewPgRevisionStore(db, func() time.Time { return now })

	spent, err := s.ClaimJti(bg, "j1", 1_000_100)
	bMust(t, err)
	bEq(t, "prune", [2]any{db.calls[0].sql, db.calls[0].args}, [2]any{"DELETE FROM act_jti WHERE exp < $1", []any{int64(999_940)}})
	bEq(t, "insert", [2]any{db.calls[1].sql, db.calls[1].args}, [2]any{
		"INSERT INTO act_jti (jti, exp) VALUES ($1,$2) ON CONFLICT (jti) DO NOTHING", []any{"j1", int64(1_000_100)},
	})
	bEq(t, "first claim", spent, true)
	replay, err := s.ClaimJti(bg, "j1", 1_000_100)
	bMust(t, err)
	bEq(t, "replay", replay, false)

	_, err = s.ClaimJti(bg, "j2", 1)
	bEq(t, "prune error", err.Error(), "notes: prune jti: "+errFault.Error())
	_, err = s.ClaimJti(bg, "j3", 1)
	bEq(t, "insert error", [2]any{err.Error(), len(db.calls)}, [2]any{"notes: claim jti: " + errFault.Error(), 7})

	wall := NewPgRevisionStore(&fakeDB{}, nil)
	_, err = wall.ClaimJti(bg, "j", 1)
	bMust(t, err)
	if got := wall.db.(*fakeDB).calls[0].args[0].(int64); got > time.Now().Unix()-59 || got < time.Now().Unix()-62 {
		t.Errorf("prune cutoff %d is not a minute before now", got)
	}
}

func TestPgRevisionStoreCounts(t *testing.T) {
	db := &fakeDB{answers: []answer{{rows: [][]any{{3, 5}}}, {err: errFault}}}
	s := NewPgRevisionStore(db, nil)
	c, err := s.Counts(bg)
	bMust(t, err)
	bEq(t, "counts", c, RevisionCounts{Revisions: 3, Deltas: 5})
	_, err = s.Counts(bg)
	bEq(t, "error", err.Error(), "notes: counts: "+errFault.Error())
}
