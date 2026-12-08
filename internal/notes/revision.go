package notes

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/pgdb"
)

// RevisionRow is a file revision row: the phdb history.file_revisions shape,
// id-preserved.
type RevisionRow struct {
	ID                 int64   `json:"id"`
	SchemaType         *string `json:"schema_type"`
	Repo               *string `json:"repo"`
	CommitSHA          *string `json:"commit_sha"`
	FilePath           string  `json:"file_path"`
	PriorFilePath      *string `json:"prior_file_path"`
	ChangeType         *string `json:"change_type"`
	Authorship         *string `json:"authorship"`
	Summary            *string `json:"summary"`
	SummaryModel       *string `json:"summary_model"`
	SummaryGeneratedAt *string `json:"summary_generated_at"`
	GitBlobSHA         *string `json:"git_blob_sha"`
	ParentBlobSHA      *string `json:"parent_blob_sha"`
	// CapturedAt is an RFC 3339 instant with millisecond precision, UTC.
	CapturedAt *string `json:"captured_at"`
}

// RevisionDeltaRow is a denormalized triple delta (labels, not dictionary pks).
type RevisionDeltaRow struct {
	ID         int64   `json:"id"`
	RevisionID int64   `json:"revision_id"`
	Op         *string `json:"op"`
	Subject    *string `json:"subject"`
	Predicate  *string `json:"predicate"`
	Object     *string `json:"object"`
}

// RevisionQuery is the query surface for the file_revisions verb; nil fields
// are unset.
type RevisionQuery struct {
	ID       *int64
	FilePath *string
	Repo     *string
	Limit    *int
}

// RevisionCounts is the store's row counts.
type RevisionCounts struct {
	Revisions int
	Deltas    int
}

// RevisionStore is the store seam: Postgres in production, in memory for the
// fixture backend. It also records who a landed graph transaction was written
// for and spends each act-assertion jti once.
type RevisionStore interface {
	chaosdial.AuthorshipSink
	JtiStore
	ImportRevision(ctx context.Context, row RevisionRow) error
	ImportDelta(ctx context.Context, row RevisionDeltaRow) error
	Revisions(ctx context.Context, query RevisionQuery) ([]RevisionRow, error)
	DeltasFor(ctx context.Context, revisionID int64) ([]RevisionDeltaRow, error)
	Counts(ctx context.Context) (RevisionCounts, error)
	// AuthorshipFor is the authorship rows of these transactions in scope (an
	// absent tx is unattributed), ordered by tx.
	AuthorshipFor(ctx context.Context, scope string, txs []int64) ([]chaosdial.Authorship, error)
}

// DefaultRevisionLimit is the row count a revisions query returns when it names
// none.
const DefaultRevisionLimit = 50

// RevisionSchemaSQL is the revision, authorship and spent-jti DDL, idempotent.
const RevisionSchemaSQL = `
CREATE TABLE IF NOT EXISTS file_revisions (
  id                   bigint PRIMARY KEY,
  schema_type          text,
  repo                 text,
  commit_sha           text,
  file_path            text NOT NULL,
  prior_file_path      text,
  change_type          text,
  authorship           text,
  summary              text,
  summary_model        text,
  summary_generated_at text,
  git_blob_sha         text,
  parent_blob_sha      text,
  captured_at          timestamptz
);
CREATE INDEX IF NOT EXISTS file_revisions_path
  ON file_revisions (file_path, captured_at DESC);
CREATE INDEX IF NOT EXISTS file_revisions_repo
  ON file_revisions (repo, captured_at DESC);

CREATE TABLE IF NOT EXISTS revision_deltas (
  id          bigint PRIMARY KEY,
  revision_id bigint NOT NULL,
  op          text,
  subject     text,
  predicate   text,
  object      text
);
CREATE INDEX IF NOT EXISTS revision_deltas_revision
  ON revision_deltas (revision_id, id);

-- Additive (act assertion): who a write's graph transaction was written for.
CREATE TABLE IF NOT EXISTS write_authorship (
  scope       text        NOT NULL,
  tx          bigint      NOT NULL,
  authored_by text        NOT NULL,
  via         text        NOT NULL,
  verb        text        NOT NULL,
  jti         text        NOT NULL,
  recorded_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (scope, tx)
);

-- Spent act-assertion jtis, kept until their exp has passed.
CREATE TABLE IF NOT EXISTS act_jti (
  jti text   PRIMARY KEY,
  exp bigint NOT NULL
);
CREATE INDEX IF NOT EXISTS act_jti_exp ON act_jti (exp);
`

const revColumns = "id, schema_type, repo, commit_sha, file_path, prior_file_path, " +
	"change_type, authorship, summary, summary_model, summary_generated_at, " +
	"git_blob_sha, parent_blob_sha, captured_at"

// capturedLayout is the millisecond UTC spelling a captured_at reads back in.
const capturedLayout = "2006-01-02T15:04:05.000Z"

// PgRevisionStore is the Postgres RevisionStore.
type PgRevisionStore struct {
	db  pgdb.DB
	now func() time.Time
}

// NewPgRevisionStore is a PgRevisionStore over db; now is the clock the jti
// prune reads (nil is the wall clock).
func NewPgRevisionStore(db pgdb.DB, now func() time.Time) *PgRevisionStore {
	if now == nil {
		now = time.Now
	}

	return &PgRevisionStore{db: db, now: now}
}

// EnsureSchema bootstraps the revision schema, idempotently.
func (s *PgRevisionStore) EnsureSchema(ctx context.Context) error {
	_, err := s.db.Exec(ctx, RevisionSchemaSQL)
	if err != nil {
		return fmt.Errorf("notes: revision schema: %w", err)
	}

	return nil
}

// ImportRevision implements RevisionStore: a repeated id is ignored.
func (s *PgRevisionStore) ImportRevision(ctx context.Context, r RevisionRow) error {
	_, err := s.db.Exec(ctx, "INSERT INTO file_revisions ("+revColumns+`)
       VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
       ON CONFLICT (id) DO NOTHING`,
		r.ID, r.SchemaType, r.Repo, r.CommitSHA, r.FilePath, r.PriorFilePath, r.ChangeType, r.Authorship,
		r.Summary, r.SummaryModel, r.SummaryGeneratedAt, r.GitBlobSHA, r.ParentBlobSHA, r.CapturedAt)
	if err != nil {
		return fmt.Errorf("notes: import revision: %w", err)
	}

	return nil
}

// ImportDelta implements RevisionStore: a repeated id is ignored.
func (s *PgRevisionStore) ImportDelta(ctx context.Context, r RevisionDeltaRow) error {
	_, err := s.db.Exec(ctx, `INSERT INTO revision_deltas (id, revision_id, op, subject, predicate, object)
       VALUES ($1,$2,$3,$4,$5,$6)
       ON CONFLICT (id) DO NOTHING`, r.ID, r.RevisionID, r.Op, r.Subject, r.Predicate, r.Object)
	if err != nil {
		return fmt.Errorf("notes: import delta: %w", err)
	}

	return nil
}

func revisionSQL(revisionQuery RevisionQuery) (string, []any) {
	limit := DefaultRevisionLimit
	if revisionQuery.Limit != nil {
		limit = *revisionQuery.Limit
	}
	if revisionQuery.ID != nil {
		return "SELECT " + revColumns + " FROM file_revisions WHERE id = $1", []any{*revisionQuery.ID}
	}
	clauses := []string{}
	args := []any{limit}
	if revisionQuery.FilePath != nil {
		args = append(args, *revisionQuery.FilePath)
		clauses = append(clauses, "file_path = $"+strconv.Itoa(len(args)))
	}
	if revisionQuery.Repo != nil {
		args = append(args, *revisionQuery.Repo)
		clauses = append(clauses, "repo = $"+strconv.Itoa(len(args)))
	}
	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}

	return "SELECT " + revColumns + " FROM file_revisions" + where + `
        ORDER BY captured_at DESC NULLS LAST, id DESC LIMIT $1`, args
}

// Revisions implements RevisionStore.
func (s *PgRevisionStore) Revisions(ctx context.Context, revisionQuery RevisionQuery) ([]RevisionRow, error) {
	sql, args := revisionSQL(revisionQuery)
	rows, err := s.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("notes: revisions: %w", err)
	}
	defer rows.Close()
	out := []RevisionRow{}
	for rows.Next() {
		var revisionRow RevisionRow
		var captured *time.Time
		err = rows.Scan(
			&revisionRow.ID, &revisionRow.SchemaType, &revisionRow.Repo, &revisionRow.CommitSHA,
			&revisionRow.FilePath, &revisionRow.PriorFilePath,
			&revisionRow.ChangeType, &revisionRow.Authorship, &revisionRow.Summary, &revisionRow.SummaryModel,
			&revisionRow.SummaryGeneratedAt,
			&revisionRow.GitBlobSHA, &revisionRow.ParentBlobSHA, &captured,
		)
		if err != nil {
			return nil, fmt.Errorf("notes: revisions: %w", err)
		}
		if captured != nil {
			text := captured.UTC().Format(capturedLayout)
			revisionRow.CapturedAt = &text
		}
		out = append(out, revisionRow)
	}
	err = rows.Err()
	if err != nil {
		return nil, fmt.Errorf("notes: revisions: %w", err)
	}

	return out, nil
}

// DeltasFor implements RevisionStore.
func (s *PgRevisionStore) DeltasFor(ctx context.Context, revisionID int64) ([]RevisionDeltaRow, error) {
	rows, err := s.db.Query(ctx, `SELECT id, revision_id, op, subject, predicate, object
         FROM revision_deltas WHERE revision_id = $1 ORDER BY id`, revisionID)
	if err != nil {
		return nil, fmt.Errorf("notes: deltas: %w", err)
	}
	defer rows.Close()
	out := []RevisionDeltaRow{}
	for rows.Next() {
		var r RevisionDeltaRow
		err = rows.Scan(&r.ID, &r.RevisionID, &r.Op, &r.Subject, &r.Predicate, &r.Object)
		if err != nil {
			return nil, fmt.Errorf("notes: deltas: %w", err)
		}
		out = append(out, r)
	}
	err = rows.Err()
	if err != nil {
		return nil, fmt.Errorf("notes: deltas: %w", err)
	}

	return out, nil
}

// RecordAuthorship implements RevisionStore: the first row of a (scope, tx) is
// kept.
func (s *PgRevisionStore) RecordAuthorship(ctx context.Context, authorship chaosdial.Authorship) error {
	tag, err := s.db.Exec(ctx, `INSERT INTO write_authorship (scope, tx, authored_by, via, verb, jti)
       VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (scope, tx) DO NOTHING`,
		authorship.Scope, authorship.Tx, authorship.AuthoredBy, authorship.Via, authorship.Verb, authorship.JTI)
	if err != nil {
		return fmt.Errorf("notes: record authorship: %w", err)
	}
	if tag.RowsAffected() == 0 {
		fmt.Fprintf(os.Stderr, "calliope-act: tx %d in %s already has an authorship row; kept the first (dropped %s "+
			"jti=%s)\n",
			authorship.Tx, authorship.Scope, authorship.AuthoredBy, authorship.JTI)
	}

	return nil
}

// AuthorshipFor implements RevisionStore.
func (s *PgRevisionStore) AuthorshipFor(
	ctx context.Context,
	scope string,
	txs []int64,
) ([]chaosdial.Authorship, error) {
	if len(txs) == 0 {
		return []chaosdial.Authorship{}, nil
	}
	rows, err := s.db.Query(ctx, `SELECT scope, tx, authored_by, via, verb, jti FROM write_authorship
        WHERE scope = $1 AND tx = ANY($2::bigint[]) ORDER BY tx`, scope, txs)
	if err != nil {
		return nil, fmt.Errorf("notes: authorship: %w", err)
	}
	defer rows.Close()
	out := []chaosdial.Authorship{}
	for rows.Next() {
		var r chaosdial.Authorship
		err = rows.Scan(&r.Scope, &r.Tx, &r.AuthoredBy, &r.Via, &r.Verb, &r.JTI)
		if err != nil {
			return nil, fmt.Errorf("notes: authorship: %w", err)
		}
		out = append(out, r)
	}
	err = rows.Err()
	if err != nil {
		return nil, fmt.Errorf("notes: authorship: %w", err)
	}

	return out, nil
}

// ClaimJti implements JtiStore: the claim is an INSERT that conflicts on a spent
// jti, after the rows whose exp passed a minute ago are pruned.
func (s *PgRevisionStore) ClaimJti(ctx context.Context, jti string, expUnix int64) (bool, error) {
	_, err := s.db.Exec(ctx, `DELETE FROM act_jti WHERE exp < $1`, s.now().Unix()-jtiGraceSeconds)
	if err != nil {
		return false, fmt.Errorf("notes: prune jti: %w", err)
	}
	tag, err := s.db.Exec(ctx, `INSERT INTO act_jti (jti, exp) VALUES ($1,$2) ON CONFLICT (jti) DO NOTHING`, jti, expUnix)
	if err != nil {
		return false, fmt.Errorf("notes: claim jti: %w", err)
	}

	return tag.RowsAffected() == 1, nil
}

// Counts implements RevisionStore.
func (s *PgRevisionStore) Counts(ctx context.Context) (RevisionCounts, error) {
	var revisionCounts RevisionCounts
	err := s.db.QueryRow(ctx, `SELECT (SELECT COUNT(*) FROM file_revisions) AS revisions,
              (SELECT COUNT(*) FROM revision_deltas) AS deltas`).Scan(&revisionCounts.Revisions, &revisionCounts.Deltas)
	if err != nil {
		return RevisionCounts{}, fmt.Errorf("notes: counts: %w", err)
	}

	return revisionCounts, nil
}

// FixtureRevisionStore is the in-memory RevisionStore, no wire.
type FixtureRevisionStore struct {
	mu        sync.Mutex
	revisions map[int64]RevisionRow
	deltas    map[int64]RevisionDeltaRow
	authors   map[string]chaosdial.Authorship
	jtis      *MemoryJtiStore
}

// NewFixtureRevisionStore is an empty FixtureRevisionStore.
func NewFixtureRevisionStore() *FixtureRevisionStore {
	jtis, _ := NewMemoryJtiStore(nil, 0)

	return &FixtureRevisionStore{
		revisions: map[int64]RevisionRow{},
		deltas:    map[int64]RevisionDeltaRow{},
		authors:   map[string]chaosdial.Authorship{},
		jtis:      jtis,
	}
}

// RecordAuthorship implements RevisionStore.
func (s *FixtureRevisionStore) RecordAuthorship(_ context.Context, r chaosdial.Authorship) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := r.Scope + "\x00" + strconv.FormatInt(r.Tx, 10)
	if _, ok := s.authors[k]; !ok {
		s.authors[k] = r
	}

	return nil
}

// AuthorshipFor implements RevisionStore.
func (s *FixtureRevisionStore) AuthorshipFor(
	_ context.Context,
	scope string,
	txs []int64,
) ([]chaosdial.Authorship, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []chaosdial.Authorship{}
	for _, r := range s.authors {
		if r.Scope == scope && slices.Contains(txs, r.Tx) {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b chaosdial.Authorship) int { return cmp.Compare(a.Tx, b.Tx) })

	return out, nil
}

// ClaimJti implements JtiStore.
func (s *FixtureRevisionStore) ClaimJti(ctx context.Context, jti string, expUnix int64) (bool, error) {
	return s.jtis.ClaimJti(ctx, jti, expUnix)
}

// ImportRevision implements RevisionStore: a repeated id is ignored.
func (s *FixtureRevisionStore) ImportRevision(_ context.Context, r RevisionRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.revisions[r.ID]; !ok {
		s.revisions[r.ID] = r
	}

	return nil
}

// ImportDelta implements RevisionStore: a repeated id is ignored.
func (s *FixtureRevisionStore) ImportDelta(_ context.Context, r RevisionDeltaRow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.deltas[r.ID]; !ok {
		s.deltas[r.ID] = r
	}

	return nil
}

func revisionMatches(row RevisionRow, revisionQuery RevisionQuery) bool {
	if revisionQuery.FilePath != nil && row.FilePath != *revisionQuery.FilePath {
		return false
	}

	return revisionQuery.Repo == nil || (row.Repo != nil && *row.Repo == *revisionQuery.Repo)
}

func capturedOf(r RevisionRow) string {
	if r.CapturedAt == nil {
		return ""
	}

	return *r.CapturedAt
}

// Revisions implements RevisionStore.
func (s *FixtureRevisionStore) Revisions(_ context.Context, revisionQuery RevisionQuery) ([]RevisionRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := DefaultRevisionLimit
	if revisionQuery.Limit != nil {
		limit = *revisionQuery.Limit
	}
	rows := []RevisionRow{}
	if revisionQuery.ID != nil {
		if r, ok := s.revisions[*revisionQuery.ID]; ok {
			rows = append(rows, r)
		}

		return rows, nil
	}
	for _, revisionRow := range s.revisions {
		if revisionMatches(revisionRow, revisionQuery) {
			rows = append(rows, revisionRow)
		}
	}
	slices.SortFunc(rows, func(a, b RevisionRow) int {
		if c := strings.Compare(capturedOf(b), capturedOf(a)); c != 0 {
			return c
		}

		return cmp.Compare(b.ID, a.ID)
	})

	return rows[:min(max(limit, 0), len(rows))], nil
}

// DeltasFor implements RevisionStore.
func (s *FixtureRevisionStore) DeltasFor(_ context.Context, revisionID int64) ([]RevisionDeltaRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []RevisionDeltaRow{}
	for _, d := range s.deltas {
		if d.RevisionID == revisionID {
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(a, b RevisionDeltaRow) int { return cmp.Compare(a.ID, b.ID) })

	return out, nil
}

// Counts implements RevisionStore.
func (s *FixtureRevisionStore) Counts(_ context.Context) (RevisionCounts, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return RevisionCounts{Revisions: len(s.revisions), Deltas: len(s.deltas)}, nil
}

const jtiGraceSeconds = 60
