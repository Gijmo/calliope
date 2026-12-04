// Package blobs is calliope's prose store: content-deduplicated immutable text
// addressed by a bigint id, on Postgres for the fleet and in memory for the
// fixture backend, and the census that reaps the blobs no graph names.
package blobs

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"

	"git.notusmi.com/rob/calliope/internal/pgdb"
)

// DefaultSearchLimit is the hit count a search asks for when the caller has no
// other.
const DefaultSearchLimit = 20

// SearchHit is one ranked full-text hit. Rank is an ordering signal only; its
// absolute value is meaningless.
type SearchHit struct {
	// ID is blobs.id as a decimal string: a bigint never crosses as a number.
	ID   string  `json:"id"`
	Rank float64 `json:"rank"`
}

// ProseStore is the prose surface the write path consumes. Store implements it
// over Postgres and FixtureStore in memory: one model, two engines.
type ProseStore interface {
	// Mint stores text and answers its id; byte-identical text writes nothing
	// and answers the existing id.
	Mint(ctx context.Context, text string) (string, error)
	// GetText is the stored text for an id; false when the id names nothing.
	GetText(ctx context.Context, id string) (string, bool, error)
	// GetTexts is one batched fetch whatever the count. An id that resolves to
	// nothing is absent from the map, and no ids answer an empty map with no
	// query.
	GetTexts(ctx context.Context, ids []string) (map[string]string, error)
	// FindByContent is the id for byte-identical stored text; false when the
	// text was never stored.
	FindByContent(ctx context.Context, text string) (string, bool, error)
	// Search is a ranked full-text search; a query nothing matches answers an
	// empty list, never an error.
	Search(ctx context.Context, query string, limit int) ([]SearchHit, error)
}

// Store is the Postgres ProseStore.
type Store struct{ db pgdb.DB }

// NewStore is a Store over db.
func NewStore(db pgdb.DB) *Store { return &Store{db: db} }

const (
	mintSQL = `INSERT INTO blobs (text) VALUES ($1)
       ON CONFLICT (blob_content_hash(text)) DO NOTHING
       RETURNING id`
	getTextSQL  = `SELECT text FROM blobs WHERE id = $1`
	getTextsSQL = `SELECT id, text FROM blobs WHERE id = ANY($1::bigint[])`
	findSQL     = `SELECT id FROM blobs
        WHERE blob_content_hash(text) = blob_content_hash($1)
          AND text = $1`
	searchSQL = `SELECT id,
              ts_rank(to_tsvector('english', text),
                      websearch_to_tsquery('english', $1))::float8 AS rank
         FROM blobs
        WHERE to_tsvector('english', text)
              @@ websearch_to_tsquery('english', $1)
        ORDER BY rank DESC, id
        LIMIT $2`
)

// EnsureSchema bootstraps the blob tables and GC marks, idempotently.
func (s *Store) EnsureSchema(ctx context.Context) error {
	if _, err := s.db.Exec(ctx, SchemaSQL); err != nil {
		return fmt.Errorf("blobs: schema: %w", err)
	}
	return nil
}

// Mint is the idempotent content-addressed mint. New text inserts and answers
// the new id; byte-identical text writes nothing and answers the existing id.
// Concurrent duplicate mints converge on one row through ON CONFLICT DO
// NOTHING, and the fallback select re-checks text equality so a hash collision
// fails loudly instead of unifying distinct prose.
func (s *Store) Mint(ctx context.Context, text string) (string, error) {
	var id int64
	err := s.db.QueryRow(ctx, mintSQL, text).Scan(&id)
	if err == nil {
		return strconv.FormatInt(id, 10), nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("blobs: mint: %w", err)
	}
	existing, found, err := s.FindByContent(ctx, text)
	if err != nil {
		return "", err
	}
	if !found {
		return "", errors.New("blob mint failed: content-key conflict but no row matches the text")
	}
	return existing, nil
}

// GetText is the exact stored text for an id.
func (s *Store) GetText(ctx context.Context, id string) (string, bool, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return "", false, fmt.Errorf("blobs: get: blob id %q is not a bigint", id)
	}
	var text string
	err = s.db.QueryRow(ctx, getTextSQL, n).Scan(&text)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("blobs: get: %w", err)
	}
	return text, true, nil
}

// bigints parses decimal ids for a bigint[] parameter.
func bigints(ids []string) ([]int64, error) {
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("blob id %q is not a bigint", id)
		}
		out = append(out, n)
	}
	return out, nil
}

// GetTexts is the batched fetch: one round trip whatever the count.
func (s *Store) GetTexts(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	nums, err := bigints(ids)
	if err != nil {
		return nil, fmt.Errorf("blobs: get texts: %w", err)
	}
	rows, err := s.db.Query(ctx, getTextsSQL, nums)
	if err != nil {
		return nil, fmt.Errorf("blobs: get texts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var text string
		if err := rows.Scan(&id, &text); err != nil {
			return nil, fmt.Errorf("blobs: get texts: %w", err)
		}
		out[strconv.FormatInt(id, 10)] = text
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("blobs: get texts: %w", err)
	}
	return out, nil
}

// FindByContent is the id for byte-identical stored text.
func (s *Store) FindByContent(ctx context.Context, text string) (string, bool, error) {
	var id int64
	err := s.db.QueryRow(ctx, findSQL, text).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("blobs: find: %w", err)
	}
	return strconv.FormatInt(id, 10), true, nil
}

// Search is the ranked full-text search, GIN-backed.
func (s *Store) Search(ctx context.Context, query string, limit int) ([]SearchHit, error) {
	rows, err := s.db.Query(ctx, searchSQL, query, limit)
	if err != nil {
		return nil, fmt.Errorf("blobs: search: %w", err)
	}
	defer rows.Close()
	hits := []SearchHit{}
	for rows.Next() {
		var id int64
		var rank float64
		if err := rows.Scan(&id, &rank); err != nil {
			return nil, fmt.Errorf("blobs: search: %w", err)
		}
		hits = append(hits, SearchHit{ID: strconv.FormatInt(id, 10), Rank: rank})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("blobs: search: %w", err)
	}
	return hits, nil
}

var _ ProseStore = (*Store)(nil)
