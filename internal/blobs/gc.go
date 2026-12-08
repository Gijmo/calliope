package blobs

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"sync"

	"github.com/jackc/pgx/v5"

	"git.notusmi.com/rob/calliope/internal/pgdb"
)

// GcStore is the census's store-side surface, deliberately not on ProseStore:
// reaping is the census's one sanctioned mutation, and the general prose
// surface stays read-and-mint only.
type GcStore interface {
	// MaxID is the highest minted id at snapshot time; false on an empty
	// store.
	MaxID(ctx context.Context) (string, bool, error)
	// ListIDsUpTo is every id up to and including upTo, ascending: the
	// census's candidate universe.
	ListIDsUpTo(ctx context.Context, upTo string) ([]string, error)
	// ReadMarks is the ids a previous complete census marked unheld.
	ReadMarks(ctx context.Context) ([]string, error)
	// WriteMarks replaces the mark set; only ever called after a complete
	// census.
	WriteMarks(ctx context.Context, ids []string) error
	// Reap deletes the blobs and their marks and answers how many blobs it
	// removed.
	Reap(ctx context.Context, ids []string) (int, error)
}

const (
	maxIDSQL       = `SELECT max(id)::text AS max FROM blobs`
	listIDsSQL     = `SELECT id FROM blobs WHERE id <= $1 ORDER BY id`
	readMarksSQL   = `SELECT id FROM blob_gc_marks ORDER BY id`
	clearMarksSQL  = `DELETE FROM blob_gc_marks`
	writeMarksSQL  = `INSERT INTO blob_gc_marks (id) SELECT unnest($1::bigint[]) ON CONFLICT (id) DO NOTHING`
	reapBlobsSQL   = `DELETE FROM blobs WHERE id = ANY($1::bigint[])`
	reapMarksSQL   = `DELETE FROM blob_gc_marks WHERE id = ANY($1::bigint[])`
	gcErrorPattern = "blobs: gc %s: %w"
)

// Gc is the Postgres GcStore, over the same database as Store.
type Gc struct{ db pgdb.DB }

// NewGc is a Gc over db.
func NewGc(db pgdb.DB) *Gc { return &Gc{db: db} }

// MaxID reads max(id) as text.
func (g *Gc) MaxID(ctx context.Context) (string, bool, error) {
	var top *string
	err := g.db.QueryRow(ctx, maxIDSQL).Scan(&top)
	if err != nil {
		return "", false, fmt.Errorf(gcErrorPattern, "max id", err)
	}
	if top == nil {
		return "", false, nil
	}

	return *top, true, nil
}

// ids collects the single id column of rows.
func ids(rows pgx.Rows, operation string) ([]string, error) {
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id int64
		err := rows.Scan(&id)
		if err != nil {
			return nil, fmt.Errorf(gcErrorPattern, operation, err)
		}
		out = append(out, strconv.FormatInt(id, 10))
	}
	err := rows.Err()
	if err != nil {
		return nil, fmt.Errorf(gcErrorPattern, operation, err)
	}

	return out, nil
}

// ListIDsUpTo is every id up to upTo, in row order.
func (g *Gc) ListIDsUpTo(ctx context.Context, upTo string) ([]string, error) {
	n, err := strconv.ParseInt(upTo, 10, 64)
	if err != nil {
		return nil, fmt.Errorf(gcErrorPattern, "list ids", err)
	}
	rows, err := g.db.Query(ctx, listIDsSQL, n)
	if err != nil {
		return nil, fmt.Errorf(gcErrorPattern, "list ids", err)
	}

	return ids(rows, "list ids")
}

// ReadMarks is the marked ids, in row order.
func (g *Gc) ReadMarks(ctx context.Context) ([]string, error) {
	rows, err := g.db.Query(ctx, readMarksSQL)
	if err != nil {
		return nil, fmt.Errorf(gcErrorPattern, "read marks", err)
	}

	return ids(rows, "read marks")
}

// WriteMarks clears the marks, then inserts the ids as one bigint array.
func (g *Gc) WriteMarks(ctx context.Context, marks []string) error {
	_, err := g.db.Exec(ctx, clearMarksSQL)
	if err != nil {
		return fmt.Errorf(gcErrorPattern, "write marks", err)
	}
	if len(marks) == 0 {
		return nil
	}
	nums, err := bigints(marks)
	if err != nil {
		return fmt.Errorf(gcErrorPattern, "write marks", err)
	}
	_, err = g.db.Exec(ctx, writeMarksSQL, nums)
	if err != nil {
		return fmt.Errorf(gcErrorPattern, "write marks", err)
	}

	return nil
}

// Reap deletes the blobs and then their marks, and answers the blobs deleted.
func (g *Gc) Reap(ctx context.Context, reaped []string) (int, error) {
	if len(reaped) == 0 {
		return 0, nil
	}
	nums, err := bigints(reaped)
	if err != nil {
		return 0, fmt.Errorf(gcErrorPattern, "reap", err)
	}
	tag, err := g.db.Exec(ctx, reapBlobsSQL, nums)
	if err != nil {
		return 0, fmt.Errorf(gcErrorPattern, "reap", err)
	}
	_, err = g.db.Exec(ctx, reapMarksSQL, nums)
	if err != nil {
		return 0, fmt.Errorf(gcErrorPattern, "reap", err)
	}

	return int(tag.RowsAffected()), nil
}

// FixtureGc is the GcStore over a FixtureStore: one model, two engines.
type FixtureGc struct {
	mu    sync.Mutex
	store *FixtureStore
	marks []string
}

// NewFixtureGc is a FixtureGc over store.
func NewFixtureGc(store *FixtureStore) *FixtureGc { return &FixtureGc{store: store} }

// MaxID is the highest id in the store.
func (g *FixtureGc) MaxID(_ context.Context) (string, bool, error) {
	all := g.store.AllIDs()
	if len(all) == 0 {
		return "", false, nil
	}

	return all[len(all)-1], true, nil
}

// ListIDsUpTo is the ids up to upTo, ascending.
func (g *FixtureGc) ListIDsUpTo(_ context.Context, upTo string) ([]string, error) {
	out := []string{}
	for _, id := range g.store.AllIDs() {
		if CompareIDs(id, upTo) <= 0 {
			out = append(out, id)
		}
	}

	return out, nil
}

// ReadMarks is a copy of the mark set.
func (g *FixtureGc) ReadMarks(_ context.Context) ([]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	return slices.Clone(g.marks), nil
}

// WriteMarks replaces the mark set.
func (g *FixtureGc) WriteMarks(_ context.Context, ids []string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.marks = slices.Clone(ids)

	return nil
}

// Reap deletes the blobs and drops exactly those ids from the marks.
func (g *FixtureGc) Reap(_ context.Context, ids []string) (int, error) {
	n := g.store.ReapIDs(ids)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.marks = slices.DeleteFunc(g.marks, func(id string) bool { return slices.Contains(ids, id) })

	return n, nil
}

var (
	_ GcStore = (*Gc)(nil)
	_ GcStore = (*FixtureGc)(nil)
)
