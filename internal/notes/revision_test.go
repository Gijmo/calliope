package notes

import (
	"errors"
	"strings"
	"testing"
	"time"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
)

func bRev() RevisionRow {
	return RevisionRow{
		ID: 101, SchemaType: new("FileRevision"), Repo: new(testVault), CommitSHA: new("abc123"),
		FilePath: testBrainSoupANote, ChangeType: new("modified"), Authorship: new("human"),
		Summary: new("Sharpened the thesis."), SummaryModel: new("m"), GitBlobSHA: new("blob1"), ParentBlobSHA: new("blob0"),
		CapturedAt: new("2026-05-20T12:00:00.000Z"),
	}
}

func bIDs(rows []RevisionRow) []int64 {
	out := make([]int64, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.ID)
	}

	return out
}

func bMust(t *testing.T, err error) {
	t.Helper()
	asserts.NoErr(t, err)
}

func TestFixtureRevisionStoreImportsIdPreservedAndReimportIsANoop(t *testing.T) {
	t.Parallel()
	fixtureRevisionStore := NewFixtureRevisionStore()
	bMust(t, fixtureRevisionStore.ImportRevision(bg(), bRev()))
	again := bRev()
	again.Summary = new("OVERWRITE ATTEMPT")
	bMust(t, fixtureRevisionStore.ImportRevision(bg(), again))
	rows, err := fixtureRevisionStore.Revisions(bg(), RevisionQuery{ID: new(int64(101))})
	bMust(t, err)
	if len(rows) != 1 || *rows[0].Summary != "Sharpened the thesis." {
		t.Errorf("rows = %+v", rows)
	}
	counts, _ := fixtureRevisionStore.Counts(bg())
	bEq(t, "counts", counts, RevisionCounts{Revisions: 1})
	missing, _ := fixtureRevisionStore.Revisions(bg(), RevisionQuery{ID: new(int64(7))})
	bEq(t, "missing", missing, []RevisionRow{})
}

func TestFixtureRevisionStoreQueriesNewestFirstWithBlobShasIntact(t *testing.T) {
	t.Parallel()
	revisions := NewFixtureRevisionStore()
	bMust(t, revisions.ImportRevision(bg(), bRev()))
	newer := bRev()
	newer.ID, newer.CapturedAt = 102, new("2026-05-21T12:00:00.000Z")
	newer.GitBlobSHA, newer.ParentBlobSHA = new("blob2"), new("blob1")
	bMust(t, revisions.ImportRevision(bg(), newer))
	rows, _ := revisions.Revisions(bg(), RevisionQuery{FilePath: new(testBrainSoupANote)})
	bEq(t, "ids", bIDs(rows), []int64{102, 101})
	bEq(t, "blob", *rows[0].GitBlobSHA, "blob2")
}

func TestFixtureRevisionStoreFiltersLimitsAndOrdersTies(t *testing.T) {
	t.Parallel()
	fixtureRevisionStore := NewFixtureRevisionStore()
	row := func(id int64, path string, repo *string, captured *string) RevisionRow {
		return RevisionRow{ID: id, FilePath: path, Repo: repo, CapturedAt: captured}
	}
	stamp := new("2026-05-20T12:00:00.000Z")
	for _, r := range []RevisionRow{
		row(1, "a.md", new(testVault), stamp), row(2, "a.md", new(testVault), stamp), row(3, "b.md", nil, nil),
		row(4, "b.md", new(testOther), new("2026-05-22T00:00:00.000Z")),
	} {
		bMust(t, fixtureRevisionStore.ImportRevision(bg(), r))
	}
	all, _ := fixtureRevisionStore.Revisions(bg(), RevisionQuery{})
	bEq(t, "newest first, ties by id desc, unstamped last", bIDs(all), []int64{4, 2, 1, 3})
	vault, _ := fixtureRevisionStore.Revisions(bg(), RevisionQuery{Repo: new(testVault)})
	bEq(t, "repo", bIDs(vault), []int64{2, 1})
	b, _ := fixtureRevisionStore.Revisions(bg(), RevisionQuery{FilePath: new("b.md"), Repo: new(testOther)})
	bEq(t, "path and repo", bIDs(b), []int64{4})
	two, _ := fixtureRevisionStore.Revisions(bg(), RevisionQuery{Limit: new(2)})
	bEq(t, "limit", bIDs(two), []int64{4, 2})
	none, _ := fixtureRevisionStore.Revisions(bg(), RevisionQuery{Limit: new(-1)})
	bEq(t, "negative limit", bIDs(none), []int64{})
}

func TestFixtureRevisionStoreServesDeltasInStoredOrder(t *testing.T) {
	t.Parallel()
	fixtureRevisionStore := NewFixtureRevisionStore()
	bMust(t, fixtureRevisionStore.ImportRevision(bg(), bRev()))
	delta := func(id int64, op, object string) RevisionDeltaRow {
		return RevisionDeltaRow{
			ID:         id,
			RevisionID: 101,
			Op:         new(op),
			Subject:    new("A Note"),
			Predicate:  new("links_to"),
			Object:     new(object),
		}
	}
	bMust(t, fixtureRevisionStore.ImportDelta(bg(), delta(2, "add", "Another Note")))
	bMust(t, fixtureRevisionStore.ImportDelta(bg(), delta(1, testRemove, "stale")))
	bMust(t, fixtureRevisionStore.ImportDelta(bg(), delta(1, "OVERWRITE", "x")))
	bMust(t, fixtureRevisionStore.ImportDelta(bg(), RevisionDeltaRow{ID: 3, RevisionID: 999}))
	deltas, _ := fixtureRevisionStore.DeltasFor(bg(), 101)
	if len(deltas) != 2 || deltas[0].ID != 1 || *deltas[0].Op != testRemove || *deltas[1].Object != "Another Note" {
		t.Errorf("deltas = %+v", deltas)
	}
	counts, _ := fixtureRevisionStore.Counts(bg())
	bEq(t, "counts", counts, RevisionCounts{Revisions: 1, Deltas: 3})
}

func TestFixtureRevisionStoreRecordsAuthorshipOncePerTransaction(t *testing.T) {
	t.Parallel()
	fixtureRevisionStore := NewFixtureRevisionStore()
	row := func(scope string, tx int64, by string) chaosdial.Authorship {
		return chaosdial.Authorship{
			Tx:         tx,
			Scope:      scope,
			AuthoredBy: by,
			Via:        testStarCharon,
			Verb:       testWriteContainer,
			JTI:        "j",
		}
	}
	for _, authorship := range []chaosdial.Authorship{row(
		testNotes,
		3,
		testHumanAda,
	), row(
		testNotes,
		2,
		"human/bob",
	), row(testNotes, 2, "human/dup"), row("docs", 2, "human/eve"), row(testNotes, 9, "human/zed")} {
		bMust(t, fixtureRevisionStore.RecordAuthorship(bg(), authorship))
	}
	got, _ := fixtureRevisionStore.AuthorshipFor(bg(), testNotes, []int64{1, 2, 3})
	bEq(t, "rows", got, []chaosdial.Authorship{row(testNotes, 2, "human/bob"), row(testNotes, 3, testHumanAda)})
	empty, _ := fixtureRevisionStore.AuthorshipFor(bg(), testNotes, nil)
	bEq(t, "none asked", empty, []chaosdial.Authorship{})
}

func TestFixtureRevisionStoreSpendsAJtiOnce(t *testing.T) {
	t.Parallel()
	s := NewFixtureRevisionStore()
	exp := time.Now().Unix() + 60
	first, err := s.ClaimJti(bg(), "j1", exp)
	bMust(t, err)
	second, _ := s.ClaimJti(bg(), "j1", exp)
	bEq(t, "claims", [2]bool{first, second}, [2]bool{true, false})
}

func bRevRow() []any {
	return []any{
		int64(101), "FileRevision", testVault, "abc123", testBrainSoupANote, nil, "modified", "human",
		"Sharpened.", "m", nil, "blob1", "blob0", time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC),
	}
}

func bCollapse(sql string) string { return strings.Join(strings.Fields(sql), " ") }

func TestPgRevisionStoreEnsureSchemaRunsTheDDL(t *testing.T) {
	t.Parallel()
	db := &fakeDB{}
	bMust(t, NewPgRevisionStore(db, nil).EnsureSchema(bg()))
	bEq(t, "sql", db.calls[0].sql, bCollapse(RevisionSchemaSQL))

	db = &fakeDB{answers: []answer{{err: errFault}}}
	err := NewPgRevisionStore(db, nil).EnsureSchema(bg())
	bEq(t, "error", err.Error(), "notes: revision schema: "+errFault.Error())
}

func TestPgRevisionStoreImports(t *testing.T) {
	t.Parallel()
	database := &fakeDB{}
	pgRevisionStore := NewPgRevisionStore(database, nil)
	revisionRow := bRev()
	bMust(t, pgRevisionStore.ImportRevision(bg(), revisionRow))
	recorded := database.calls[0]
	for _, want := range []string{
		"INSERT INTO file_revisions " +
			"(" + revColumns + ")", "VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)", "ON CONFLICT (id) DO NOTHING",
	} {
		if !strings.Contains(recorded.sql, want) {
			t.Errorf("sql lacks %q: %s", want, recorded.sql)
		}
	}
	bEq(
		t,
		"args",
		[4]any{len(recorded.args), recorded.args[0], recorded.args[4], recorded.args[13]},
		[4]any{14, int64(101), testBrainSoupANote, revisionRow.CapturedAt},
	)

	revisionDeltaRow := RevisionDeltaRow{
		ID:         7,
		RevisionID: 101,
		Op:         new("add"),
		Subject:    new("s"),
		Predicate:  new("p"),
		Object:     new("o"),
	}
	bMust(t, pgRevisionStore.ImportDelta(bg(), revisionDeltaRow))
	recorded = database.calls[1]
	if !strings.Contains(recorded.sql, "INSERT INTO revision_deltas (id, revision_id, op, subject, predicate, object)") ||
		!strings.Contains(recorded.sql, "ON CONFLICT (id) DO NOTHING") {
		t.Errorf("delta sql = %s", recorded.sql)
	}
	bEq(
		t,
		"delta args",
		recorded.args,
		[]any{
			int64(7),
			int64(101),
			revisionDeltaRow.Op,
			revisionDeltaRow.Subject,
			revisionDeltaRow.Predicate,
			revisionDeltaRow.Object,
		},
	)

	failing := NewPgRevisionStore(&fakeDB{answers: []answer{{err: errFault}, {err: errFault}}}, nil)
	bEq(t, "revision error", failing.ImportRevision(bg(), revisionRow).Error(),
		"notes: import revision: "+errFault.Error())
	bEq(t, "delta error", failing.ImportDelta(bg(), revisionDeltaRow).Error(), "notes: import delta: "+errFault.Error())
}

func TestPgRevisionStoreRevisionsByIdAndByFilters(t *testing.T) {
	t.Parallel()
	dbConn := &fakeDB{answers: []answer{{rows: [][]any{bRevRow()}}}}
	pgRevisionStore := NewPgRevisionStore(dbConn, nil)
	rows, err := pgRevisionStore.Revisions(bg(), RevisionQuery{ID: new(int64(101))})
	bMust(t, err)
	bEq(t, "by id sql", dbConn.calls[0].sql, "SELECT "+revColumns+" FROM file_revisions WHERE id = $1")
	bEq(t, "by id args", dbConn.calls[0].args, []any{int64(101)})
	if len(rows) != 1 || rows[0].FilePath != testBrainSoupANote || *rows[0].CapturedAt != "2026-05-20T12:00:00.000Z" ||
		rows[0].PriorFilePath != nil || *rows[0].GitBlobSHA != "blob1" {
		t.Errorf("rows = %+v", rows)
	}

	zoned := bRevRow()
	zoned[13] = time.Date(2026, 5, 20, 8, 0, 0, 0, time.FixedZone("EDT", -4*3600))
	unstamped := bRevRow()
	unstamped[13] = nil
	dbConn = &fakeDB{answers: []answer{{rows: [][]any{zoned, unstamped}}, {}, {}}}
	pgRevisionStore = NewPgRevisionStore(dbConn, nil)
	rows, err = pgRevisionStore.Revisions(bg(), RevisionQuery{FilePath: new("a.md"), Repo: new(testVault), Limit: new(5)})
	bMust(t, err)
	bEq(t, "captured", [2]any{*rows[0].CapturedAt, rows[1].CapturedAt}, [2]any{"2026-05-20T12:00:00.000Z", (*string)(nil)})
	bEq(
		t,
		"filtered sql",
		dbConn.calls[0].sql,
		"SELECT "+revColumns+" FROM file_revisions WHERE file_path = $2 AND repo = $3 ORDER BY captured_at DESC NULLS "+
			"LAST, id DESC LIMIT $1",
	)
	bEq(t, "filtered args", dbConn.calls[0].args, []any{5, "a.md", testVault})

	_, err = pgRevisionStore.Revisions(bg(), RevisionQuery{Repo: new(testVault)})
	bMust(t, err)
	bEq(
		t,
		"repo sql",
		dbConn.calls[1].sql,
		"SELECT "+revColumns+" FROM file_revisions WHERE repo = $2 ORDER BY captured_at DESC NULLS LAST, id DESC LIMIT $1",
	)
	bEq(t, "repo args", dbConn.calls[1].args, []any{DefaultRevisionLimit, testVault})
	_, err = pgRevisionStore.Revisions(bg(), RevisionQuery{})
	bMust(t, err)
	bEq(
		t,
		"bare sql",
		dbConn.calls[2].sql,
		"SELECT "+revColumns+" FROM file_revisions ORDER BY captured_at DESC NULLS LAST, id DESC LIMIT $1",
	)
}

func TestPgRevisionStoreFailuresCarryTheirSpelling(t *testing.T) {
	t.Parallel()
	for _, arg := range []answer{{err: errFault}, {rows: [][]any{bRevRow()}, scanErr: errFault}, {rowsErr: errFault}} {
		_, err := NewPgRevisionStore(&fakeDB{answers: []answer{arg}}, nil).Revisions(bg(), RevisionQuery{})
		if err == nil || !strings.HasPrefix(err.Error(), "notes: revisions: ") || !errors.Is(err, errFault) {
			t.Errorf("revisions error = %v", err)
		}
		_, err = NewPgRevisionStore(&fakeDB{answers: []answer{arg}}, nil).DeltasFor(bg(), 1)
		if err == nil || !strings.HasPrefix(err.Error(), "notes: deltas: ") || !errors.Is(err, errFault) {
			t.Errorf("deltas error = %v", err)
		}
		_, err = NewPgRevisionStore(&fakeDB{answers: []answer{arg}}, nil).AuthorshipFor(bg(), testNotes, []int64{1})
		if err == nil || !strings.HasPrefix(err.Error(), "notes: authorship: ") || !errors.Is(err, errFault) {
			t.Errorf("authorship error = %v", err)
		}
	}
}

func TestPgRevisionStoreDeltasFor(t *testing.T) {
	t.Parallel()
	database := &fakeDB{answers: []answer{{rows: [][]any{{int64(1), int64(101), testRemove, "A", nil, "stale"}}}}}
	deltas, err := NewPgRevisionStore(database, nil).DeltasFor(bg(), 101)
	bMust(t, err)
	bEq(
		t,
		"sql",
		database.calls[0].sql,
		"SELECT id, revision_id, op, subject, predicate, object FROM revision_deltas WHERE revision_id = $1 ORDER BY id",
	)
	bEq(t, "args", database.calls[0].args, []any{int64(101)})
	if len(deltas) != 1 || deltas[0].ID != 1 || deltas[0].RevisionID != 101 || *deltas[0].Op != testRemove ||
		deltas[0].Predicate != nil ||
		*deltas[0].Object != "stale" {
		t.Errorf("deltas = %+v", deltas)
	}
}

func TestPgRevisionStoreAuthorship(t *testing.T) {
	t.Parallel()
	row := chaosdial.Authorship{
		Tx:         4,
		Scope:      testNotes,
		AuthoredBy: testHumanAda,
		Via:        testStarCharon,
		Verb:       testWriteContainer,
		JTI:        "j",
	}
	database := &fakeDB{
		answers: []answer{
			{affected: 1},
			{affected: 0},
			{err: errFault},
			{rows: [][]any{{testNotes, int64(4), testHumanAda, testStarCharon, testWriteContainer, "j"}}},
		},
	}
	pgRevisionStore := NewPgRevisionStore(database, nil)
	bMust(t, pgRevisionStore.RecordAuthorship(bg(), row))
	bEq(
		t,
		"args",
		database.calls[0].args,
		[]any{testNotes, int64(4), testHumanAda, testStarCharon, testWriteContainer, "j"},
	)
	if !strings.Contains(database.calls[0].sql, "INSERT INTO write_authorship (scope, tx, authored_by, via, verb, jti)") ||
		!strings.Contains(database.calls[0].sql, "ON CONFLICT (scope, tx) DO NOTHING") {
		t.Errorf("sql = %s", database.calls[0].sql)
	}
	bMust(t, pgRevisionStore.RecordAuthorship(bg(), row))
	bEq(t, "error", pgRevisionStore.RecordAuthorship(bg(), row).Error(), "notes: record authorship: "+errFault.Error())

	got, err := pgRevisionStore.AuthorshipFor(bg(), testNotes, []int64{4})
	bMust(t, err)
	bEq(t, "rows", got, []chaosdial.Authorship{row})
	bEq(t, "query args", database.calls[3].args, []any{testNotes, []int64{4}})
	before := len(database.calls)
	none, err := pgRevisionStore.AuthorshipFor(bg(), testNotes, nil)
	bMust(t, err)
	bEq(t, "no txs", [2]any{none, len(database.calls)}, [2]any{[]chaosdial.Authorship{}, before})
}

func TestPgRevisionStoreClaimJtiPrunesThenInserts(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_000_000, 0)
	database := &fakeDB{answers: []answer{{}, {affected: 1}, {}, {affected: 0}, {err: errFault}, {}, {err: errFault}}}
	pgRevisionStore := NewPgRevisionStore(database, func() time.Time { return now })

	spent, err := pgRevisionStore.ClaimJti(bg(), "j1", 1_000_100)
	bMust(t, err)
	bEq(
		t,
		"prune",
		[2]any{database.calls[0].sql, database.calls[0].args},
		[2]any{"DELETE FROM act_jti WHERE exp < $1", []any{int64(999_940)}},
	)
	bEq(t, "insert", [2]any{database.calls[1].sql, database.calls[1].args}, [2]any{
		"INSERT INTO act_jti (jti, exp) VALUES ($1,$2) ON CONFLICT (jti) DO NOTHING", []any{"j1", int64(1_000_100)},
	})
	bEq(t, "first claim", spent, true)
	replay, err := pgRevisionStore.ClaimJti(bg(), "j1", 1_000_100)
	bMust(t, err)
	bEq(t, "replay", replay, false)

	_, err = pgRevisionStore.ClaimJti(bg(), "j2", 1)
	bEq(t, "prune error", err.Error(), "notes: prune jti: "+errFault.Error())
	_, err = pgRevisionStore.ClaimJti(bg(), "j3", 1)
	bEq(t, "insert error", [2]any{err.Error(), len(database.calls)}, [2]any{"notes: claim jti: " + errFault.Error(), 7})

	wall := NewPgRevisionStore(&fakeDB{}, nil)
	_, err = wall.ClaimJti(bg(), "j", 1)
	bMust(t, err)
	var walled *fakeDB
	asserts.As(t, wall.db, &walled)
	if got := asserts.Int(t, walled.calls[0].args[0]); got > time.Now().Unix()-59 ||
		got < time.Now().Unix()-62 {
		t.Errorf("prune cutoff %d is not a minute before now", got)
	}
}

func TestPgRevisionStoreCounts(t *testing.T) {
	t.Parallel()
	db := &fakeDB{answers: []answer{{rows: [][]any{{3, 5}}}, {err: errFault}}}
	s := NewPgRevisionStore(db, nil)
	c, err := s.Counts(bg())
	bMust(t, err)
	bEq(t, "counts", c, RevisionCounts{Revisions: 3, Deltas: 5})
	_, err = s.Counts(bg())
	bEq(t, "error", err.Error(), "notes: counts: "+errFault.Error())
}

const testBrainSoupANote = "Brain Soup/A Note.md"

const testRemove = "remove"

const testStarCharon = "star/charon"

const testWriteContainer = "write_container"

const testVault = "vault"

const testHumanAda = "human/ada"
