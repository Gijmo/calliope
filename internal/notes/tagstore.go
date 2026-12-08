package notes

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"sync"

	"git.notusmi.com/rob/calliope/internal/pgdb"
)

// IDSet is a set of node tokens.
type IDSet map[string]struct{}

// Has reports whether id is in the set.
func (s IDSet) Has(id string) bool {
	_, ok := s[id]

	return ok
}

// TagCount is one distinct tag with its carrier count.
type TagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

// TagStore is the tag mirror's surface: Postgres in production, in memory for
// the fixture backend.
type TagStore interface {
	// ByNode is the node's rows, ordered by tag.
	ByNode(ctx context.Context, nodeID string) ([]TagRow, error)
	// Upsert adds a row; an existing (node, tag) row keeps its first source.
	Upsert(ctx context.Context, nodeID, tag, source string) error
	// Remove deletes a row.
	Remove(ctx context.Context, nodeID, tag string) error
	// Distinct is the distinct tags with carrier counts, not counting the
	// excluded carriers (the suppressed notes); a tag only they carry is absent.
	Distinct(ctx context.Context, exclude IDSet) ([]TagCount, error)
	// Carriers is the nodes holding a mirror row for tag, ordered.
	Carriers(ctx context.Context, tag string) ([]string, error)
}

// TagSchemaSQL is the mirror's DDL, idempotent.
const TagSchemaSQL = `CREATE TABLE IF NOT EXISTS note_tags (
         node_id text NOT NULL,
         tag     text NOT NULL,
         source  text NOT NULL CHECK (source IN ('inline', 'explicit')),
         PRIMARY KEY (node_id, tag)
       )`

// PgTagStore is the Postgres mirror on the sovereign store's shared pool.
type PgTagStore struct{ db pgdb.DB }

// NewPgTagStore is a PgTagStore over db.
func NewPgTagStore(db pgdb.DB) *PgTagStore { return &PgTagStore{db: db} }

// EnsureSchema bootstraps the mirror's table.
func (s *PgTagStore) EnsureSchema(ctx context.Context) error {
	_, err := s.db.Exec(ctx, TagSchemaSQL)
	if err != nil {
		return fmt.Errorf("notes: tag schema: %w", err)
	}

	return nil
}

// ByNode implements TagStore.
func (s *PgTagStore) ByNode(ctx context.Context, nodeID string) ([]TagRow, error) {
	rows, err := s.db.Query(ctx, "SELECT tag, source FROM note_tags WHERE node_id = $1 ORDER BY tag", nodeID)
	if err != nil {
		return nil, fmt.Errorf("notes: tags by node: %w", err)
	}
	defer rows.Close()
	out := []TagRow{}
	for rows.Next() {
		var tag, source string
		err = rows.Scan(&tag, &source)
		if err != nil {
			return nil, fmt.Errorf("notes: tags by node: %w", err)
		}
		if source != SourceExplicit {
			source = SourceInline
		}
		out = append(out, TagRow{Tag: tag, Source: source})
	}
	err = rows.Err()
	if err != nil {
		return nil, fmt.Errorf("notes: tags by node: %w", err)
	}

	return out, nil
}

// Upsert implements TagStore.
func (s *PgTagStore) Upsert(ctx context.Context, nodeID, tag, source string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO note_tags (node_id, tag, source) VALUES ($1, $2, $3)
       ON CONFLICT (node_id, tag) DO NOTHING`, nodeID, tag, source)
	if err != nil {
		return fmt.Errorf("notes: tag upsert: %w", err)
	}

	return nil
}

// Remove implements TagStore.
func (s *PgTagStore) Remove(ctx context.Context, nodeID, tag string) error {
	_, err := s.db.Exec(ctx, "DELETE FROM note_tags WHERE node_id = $1 AND tag = $2", nodeID, tag)
	if err != nil {
		return fmt.Errorf("notes: tag remove: %w", err)
	}

	return nil
}

// Distinct implements TagStore.
func (s *PgTagStore) Distinct(ctx context.Context, exclude IDSet) ([]TagCount, error) {
	ids := make([]string, 0, len(exclude))
	for id := range exclude {
		ids = append(ids, id)
	}
	rows, err := s.db.Query(ctx, "SELECT tag, COUNT(*)::text AS count FROM note_tags "+
		"WHERE NOT (node_id = ANY($1::text[])) GROUP BY tag ORDER BY tag", ids)
	if err != nil {
		return nil, fmt.Errorf("notes: distinct tags: %w", err)
	}
	defer rows.Close()
	out := []TagCount{}
	for rows.Next() {
		var tag, count string
		err = rows.Scan(&tag, &count)
		if err != nil {
			return nil, fmt.Errorf("notes: distinct tags: %w", err)
		}
		n, countErr := strconv.Atoi(count)
		if countErr != nil {
			return nil, fmt.Errorf("notes: distinct tags: count %q: %w", count, countErr)
		}
		out = append(out, TagCount{Tag: tag, Count: n})
	}
	err = rows.Err()
	if err != nil {
		return nil, fmt.Errorf("notes: distinct tags: %w", err)
	}

	return out, nil
}

// Carriers implements TagStore.
func (s *PgTagStore) Carriers(ctx context.Context, tag string) ([]string, error) {
	rows, err := s.db.Query(ctx, "SELECT node_id FROM note_tags WHERE tag = $1 ORDER BY node_id", tag)
	if err != nil {
		return nil, fmt.Errorf("notes: tag carriers: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		err = rows.Scan(&id)
		if err != nil {
			return nil, fmt.Errorf("notes: tag carriers: %w", err)
		}
		out = append(out, id)
	}
	err = rows.Err()
	if err != nil {
		return nil, fmt.Errorf("notes: tag carriers: %w", err)
	}

	return out, nil
}

// FixtureTagStore is the in-memory mirror for tests and the fixture backend.
type FixtureTagStore struct {
	mu   sync.Mutex
	rows map[string]map[string]string
}

// NewFixtureTagStore is an empty FixtureTagStore.
func NewFixtureTagStore() *FixtureTagStore {
	return &FixtureTagStore{rows: map[string]map[string]string{}}
}

// ByNode implements TagStore.
func (s *FixtureTagStore) ByNode(_ context.Context, nodeID string) ([]TagRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]TagRow, 0, len(s.rows[nodeID]))
	for tag, source := range s.rows[nodeID] {
		out = append(out, TagRow{Tag: tag, Source: source})
	}
	slices.SortFunc(out, func(a, b TagRow) int { return Collate(a.Tag, b.Tag) })

	return out, nil
}

// Upsert implements TagStore.
func (s *FixtureTagStore) Upsert(_ context.Context, nodeID, tag, source string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.rows[nodeID]
	if entries == nil {
		entries = map[string]string{}
		s.rows[nodeID] = entries
	}
	if _, ok := entries[tag]; !ok {
		entries[tag] = source
	}

	return nil
}

// Remove implements TagStore.
func (s *FixtureTagStore) Remove(_ context.Context, nodeID, tag string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rows[nodeID], tag)

	return nil
}

// Carriers implements TagStore.
func (s *FixtureTagStore) Carriers(_ context.Context, tag string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for nodeID, m := range s.rows {
		if _, ok := m[tag]; ok {
			out = append(out, nodeID)
		}
	}
	slices.Sort(out)

	return out, nil
}

// Distinct implements TagStore.
func (s *FixtureTagStore) Distinct(_ context.Context, exclude IDSet) ([]TagCount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	counts := map[string]int{}
	for nodeID, m := range s.rows {
		if exclude.Has(nodeID) {
			continue
		}
		for tag := range m {
			counts[tag]++
		}
	}
	out := make([]TagCount, 0, len(counts))
	for tag, n := range counts {
		out = append(out, TagCount{Tag: tag, Count: n})
	}
	slices.SortFunc(out, func(a, b TagCount) int { return Collate(a.Tag, b.Tag) })

	return out, nil
}
