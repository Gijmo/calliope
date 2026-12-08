package desktop

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"git.notusmi.com/rob/calliope/internal/search"
)

const (
	armDepth    = 128
	defaultK    = 20
	snippetMax  = 240
	snippetTail = "…"
)

// searchSQL is the local search index DDL. It lives in the engine's own
// Postgres, the calliope database, beside the blob store.
const searchSQL = `
CREATE TABLE IF NOT EXISTS local_search (
  path  text PRIMARY KEY,
  title text NOT NULL,
  body  text NOT NULL,
  tsv   tsvector GENERATED ALWAYS AS
        (to_tsvector('english', title || ' ' || body)) STORED
);
CREATE INDEX IF NOT EXISTS local_search_tsv
  ON local_search USING GIN (tsv);
CREATE TABLE IF NOT EXISTS local_links (
  path   text NOT NULL,
  target text NOT NULL,
  PRIMARY KEY (path, target)
);
CREATE INDEX IF NOT EXISTS local_links_target ON local_links (target);
`

var (
	wikilink   = regexp.MustCompile(`\[\[([^\]\[|#\n]+)(?:#[^\]\[|\n]*)?(?:\|[^\]\[\n]*)?\]\]`)
	mdSuffix   = regexp.MustCompile(`\.(?:md|markdown)$`)
	mdSuffixCI = regexp.MustCompile(`(?i)\.(?:md|markdown)$`)

	errSearchDark = errors.New("search_dark")
)

// ExtractWikilinks is the link targets of text: lowercased basenames, aliases,
// headings and the markdown extension stripped. It is the linked-mentions seam.
func ExtractWikilinks(text string) []string {
	var out []string
	for _, m := range wikilink.FindAllStringSubmatch(text, -1) {
		raw := strings.TrimSpace(m[1])
		if raw == "" {
			continue
		}
		out = append(out, mdSuffix.ReplaceAllString(strings.ToLower(raw[strings.LastIndex(raw, "/")+1:]), ""))
	}

	return out
}

func titleOf(nodeID string) string {
	return mdSuffixCI.ReplaceAllString(nodeID[strings.LastIndex(nodeID, "/")+1:], "")
}

func clip(text string) string {
	runes := []rune(text)
	if len(runes) <= snippetMax {
		return text
	}

	return string(runes[:snippetMax-1]) + snippetTail
}

// Search is a full-text search of the working tree's bodies. The semantic arm
// is always dark here, the full-text arm dark when no index is wired or the
// query fails. scope narrows by path prefix; k zero is the default depth.
func (s *Store) Search(ctx context.Context, query, scope string, key int) (search.SearchResponse, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return search.SearchResponse{}, refuse(CodeBadRequest, "empty query.")
	}
	if key == 0 {
		key = defaultK
	}
	out := search.SearchResponse{
		Hits: []search.SearchHit{}, ArmsQueried: []search.SearchArm{}, ArmsDark: []search.SearchArm{search.ArmSemantic},
	}
	hits, err := s.ftsHits(ctx, trimmed, scope, min(key, armDepth))
	if err != nil {
		slog.WarnContext(ctx, "calliope-search: fts arm dark", "err", err)
		out.ArmsDark = []search.SearchArm{search.ArmFTS, search.ArmSemantic}

		return out, nil
	}
	out.ArmsQueried = []search.SearchArm{search.ArmFTS}
	out.Hits = hits

	return out, nil
}

// Mentions is where a node is mentioned: the notes that wikilink it are linked;
// the notes whose text matches its title and do not are unlinked candidates. A
// store with no index, or an index that fails, mentions nothing.
func (s *Store) Mentions(ctx context.Context, nodeID string) (search.MentionsResponse, error) {
	empty := search.MentionsResponse{Linked: []search.Mention{}, Unlinked: []search.Mention{}}
	title := titleOf(nodeID)
	err := s.ensureSearch(ctx)
	if err != nil {
		slog.WarnContext(ctx, "calliope-search: mentions index unavailable", "err", err)

		return empty, nil
	}
	linked, err := s.linkedMentions(ctx, nodeID, title)
	if err != nil {
		slog.WarnContext(ctx, "calliope-search: mentions lookup failed", "err", err)

		return empty, nil
	}
	hits, _ := s.ftsHits(ctx, title, "", armDepth)
	linkedPaths := make(map[string]struct{}, len(linked))
	for _, m := range linked {
		linkedPaths[m.ID] = struct{}{}
	}
	unlinked := []search.Mention{}
	for _, h := range hits {
		if _, isLinked := linkedPaths[h.ID]; h.ID != nodeID && !isLinked {
			unlinked = append(unlinked, search.Mention{ID: h.ID, Snippet: h.Snippet})
		}
	}

	return search.MentionsResponse{Linked: linked, Unlinked: unlinked}, nil
}

// ensureSearch creates the index tables once. A failed attempt is retried by
// the next call.
func (s *Store) ensureSearch(ctx context.Context) error {
	if s.pool == nil {
		return errSearchDark
	}
	s.searchMu.Lock()
	defer s.searchMu.Unlock()
	if s.searchReady {
		return nil
	}
	_, err := s.pool.Exec(ctx, searchSQL)
	if err != nil {
		return fmt.Errorf("pgdb.DB.Exec: %w", err)
	}
	s.searchReady = true

	return nil
}

func dedupe(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		if _, dup := seen[v]; !dup {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}

	return out
}

var _ search.SearchProvider = (*Store)(nil)

// index puts a body in the search index. A search that is dark is not a write
// failure.
func (s *Store) index(ctx context.Context, nodeID, text string) {
	if s.ensureSearch(ctx) != nil {
		return
	}
	const upsert = `INSERT INTO local_search (path, title, body) VALUES ($1, $2, $3)
         ON CONFLICT (path) DO UPDATE SET title = $2, body = $3`
	_, err := s.pool.Exec(ctx, upsert, nodeID, titleOf(nodeID), text)
	if err != nil {
		return
	}
	_, err = s.pool.Exec(ctx, `DELETE FROM local_links WHERE path = $1`, nodeID)
	if err != nil {
		return
	}
	targets := dedupe(ExtractWikilinks(text))
	if len(targets) == 0 {
		return
	}
	_, _ = s.pool.Exec(ctx, `INSERT INTO local_links (path, target)
           SELECT $1, unnest($2::text[]) ON CONFLICT DO NOTHING`, nodeID, targets)
}

func (s *Store) unindex(ctx context.Context, nodeID string) {
	if s.ensureSearch(ctx) != nil {
		return
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM local_search WHERE path = $1`, nodeID)
	if err != nil {
		return
	}
	_, _ = s.pool.Exec(ctx, `DELETE FROM local_links WHERE path = $1`, nodeID)
}

func (s *Store) ftsHits(ctx context.Context, query, scope string, limit int) ([]search.SearchHit, error) {
	err := s.ensureSearch(ctx)
	if err != nil {
		return nil, err
	}
	var scoped any
	if scope != "" {
		scoped = scope
	}
	rows, err := s.pool.Query(ctx, `SELECT path, ts_rank(tsv, q) AS rank,
                ts_headline('english', body, q,
                  'MaxWords=40, MinWords=10, MaxFragments=1') AS snippet
           FROM local_search, websearch_to_tsquery('english', $1) q
          WHERE tsv @@ q AND ($2::text IS NULL OR path LIKE $2 || '%')
          ORDER BY rank DESC LIMIT $3`, query, scoped, limit)
	if err != nil {
		return nil, fmt.Errorf("pgdb.DB.Query: %w", err)
	}
	defer rows.Close()
	hits := []search.SearchHit{}
	for rows.Next() {
		var path, snippet string
		var rank float64
		err = rows.Scan(&path, &rank, &snippet)
		if err != nil {
			return nil, fmt.Errorf("pgx.Rows.Scan: %w", err)
		}
		hits = append(
			hits,
			search.SearchHit{ID: path, Snippet: clip(snippet), Score: rank, Arms: []search.SearchArm{search.ArmFTS}},
		)
	}

	err = rows.Err()
	if err != nil {
		return hits, fmt.Errorf("search rows: %w", err)
	}

	return hits, nil
}

func (s *Store) linkedMentions(ctx context.Context, nodeID, title string) ([]search.Mention, error) {
	rows, err := s.pool.Query(ctx, `SELECT s.path, s.body FROM local_links l
           JOIN local_search s ON s.path = l.path
          WHERE l.target = $1 AND l.path <> $2 ORDER BY s.path`, strings.ToLower(title), nodeID)
	if err != nil {
		return nil, fmt.Errorf("pgdb.DB.Query: %w", err)
	}
	defer rows.Close()
	linked := []search.Mention{}
	for rows.Next() {
		var path, body string
		err = rows.Scan(&path, &body)
		if err != nil {
			return nil, fmt.Errorf("pgx.Rows.Scan: %w", err)
		}
		linked = append(linked, search.Mention{ID: path, Snippet: clip(body)})
	}

	err = rows.Err()
	if err != nil {
		return linked, fmt.Errorf("linked rows: %w", err)
	}

	return linked, nil
}
