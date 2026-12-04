package desktop

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"git.notusmi.com/rob/calliope/internal/pgdb"
	"git.notusmi.com/rob/calliope/internal/search"
)

// pgCall is one statement a fakePool was asked for, whitespace collapsed.
type pgCall struct {
	sql  string
	args []any
}

// fakePool answers statements by their first words and records them all.
type fakePool struct {
	mu    sync.Mutex
	calls []pgCall
	// fail names statements, by a word they contain, that answer an error.
	fail map[string]error
	// rows is what a Query answers, by a word the statement contains.
	rows map[string][][]any
}

func (p *fakePool) record(sql string, args []any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, pgCall{sql: strings.Join(strings.Fields(sql), " "), args: args})
	for word, err := range p.fail {
		if strings.Contains(sql, word) {
			return err
		}
	}
	return nil
}

func (p *fakePool) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, p.record(sql, args)
}

func (p *fakePool) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	if err := p.record(sql, args); err != nil {
		return nil, err
	}
	for word, rows := range p.rows {
		if strings.Contains(sql, word) {
			return &fakeRows{rows: rows}, nil
		}
	}
	return &fakeRows{}, nil
}

func (p *fakePool) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	return &fakeRow{err: p.record(sql, args)}
}

func (p *fakePool) statements(word string) []pgCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []pgCall
	for _, c := range p.calls {
		if strings.Contains(c.sql, word) {
			out = append(out, c)
		}
	}
	return out
}

type fakeRow struct{ err error }

func (r *fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	for _, d := range dest {
		if n, ok := d.(*int); ok {
			*n = 1
		}
	}
	return nil
}

type fakeRows struct {
	rows    [][]any
	pos     int
	scanErr error
	endErr  error
}

func (r *fakeRows) Close()                                       {}
func (r *fakeRows) Err() error                                   { return r.endErr }
func (r *fakeRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *fakeRows) Values() ([]any, error)                       { return nil, nil }
func (r *fakeRows) RawValues() [][]byte                          { return nil }
func (r *fakeRows) TypeMap() *pgtype.Map                         { return nil }
func (r *fakeRows) Conn() *pgx.Conn                              { return nil }
func (r *fakeRows) Next() bool                                   { r.pos++; return r.pos <= len(r.rows) }

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	for i, d := range dest {
		switch p := d.(type) {
		case *string:
			*p = r.rows[r.pos-1][i].(string)
		case *float64:
			*p = r.rows[r.pos-1][i].(float64)
		}
	}
	return nil
}

func indexed(t *testing.T, pool pgdb.DB) *rig {
	t.Helper()
	return newRig(t, Options{Pool: pool, NoWatch: true})
}

func TestExtractWikilinksLowercasesBasenamesAndStripsAliasesAndHeadings(t *testing.T) {
	got := ExtractWikilinks("see [[Brain Soup/Idea]] and [[Other|alias]] [[X#h]] [[ ]] [[Plain.MD]] [[a.markdown]]")
	want := []string{"idea", "other", "x", "plain", "a"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("links = %q, want %q", got, want)
	}
}

func TestTitleOfIsTheBasenameWithoutItsMarkdownExtension(t *testing.T) {
	for id, want := range map[string]string{"a/b/Idea.md": "Idea", "x.MARKDOWN": "x", "plain.md": "plain"} {
		if got := titleOf(id); got != want {
			t.Errorf("titleOf(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestClipKeepsAShortTextAndEllipsisesALongOne(t *testing.T) {
	if clip("short") != "short" {
		t.Fatal("a short text was clipped")
	}
	long := strings.Repeat("é", snippetMax+10)
	got := clip(long)
	if len([]rune(got)) != snippetMax || !strings.HasSuffix(got, snippetTail) {
		t.Fatalf("clipped to %d runes: %q", len([]rune(got)), got[len(got)-8:])
	}
}

func TestAWriteIndexesTheBodyAndItsLinks(t *testing.T) {
	pool := &fakePool{}
	r := indexed(t, pool)
	r.save(t, "Ideas/trees.md", "see [[blobs]] and [[Blobs]] again")
	if n := len(pool.statements("CREATE TABLE IF NOT EXISTS local_search")); n != 1 {
		t.Fatalf("DDL ran %d times", n)
	}
	upserts := pool.statements("INSERT INTO local_search")
	if len(upserts) != 1 || !reflect.DeepEqual(upserts[0].args, []any{"Ideas/trees.md", "trees", "see [[blobs]] and [[Blobs]] again"}) {
		t.Fatalf("upserts = %+v", upserts)
	}
	links := pool.statements("INSERT INTO local_links")
	if len(links) != 1 || !reflect.DeepEqual(links[0].args, []any{"Ideas/trees.md", []string{"blobs"}}) {
		t.Fatalf("links = %+v", links)
	}
	r.save(t, "Ideas/trees.md", "no links now")
	all := pool.statements("INSERT INTO local_search")
	if last := all[len(all)-1]; last.args[2] != "no links now" {
		t.Fatalf("last upsert = %+v", last.args)
	}
	if n := len(pool.statements("CREATE TABLE IF NOT EXISTS local_search")); n != 1 {
		t.Fatalf("DDL ran %d times", n)
	}
}

func TestADarkIndexIsNotAWriteFailureAndIsRetried(t *testing.T) {
	pool := &fakePool{fail: map[string]error{"CREATE TABLE": errors.New("down")}}
	r := indexed(t, pool)
	r.save(t, "a.md", "one")
	if len(pool.statements("INSERT INTO local_search")) != 0 {
		t.Fatal("indexed through a failed DDL")
	}
	delete(pool.fail, "CREATE TABLE")
	r.save(t, "a.md", "two")
	if len(pool.statements("INSERT INTO local_search")) == 0 {
		t.Fatal("the index was never retried")
	}
}

func TestAFailingIndexWriteStopsTheIndexingQuietly(t *testing.T) {
	for _, word := range []string{"INSERT INTO local_search", "DELETE FROM local_links", "INSERT INTO local_links"} {
		pool := &fakePool{fail: map[string]error{word: errors.New("refused")}}
		r := indexed(t, pool)
		r.save(t, "a.md", "see [[b]]")
		wantTexts(t, r.body(t, "a.md"), "see [[b]]")
	}
}

func TestADeletedNoteLeavesTheIndex(t *testing.T) {
	pool := &fakePool{}
	r := indexed(t, pool)
	r.save(t, "a.md", "one")
	if err := removeFile(r, "a.md"); err != nil {
		t.Fatal(err)
	}
	r.body(t, "a.md")
	if n := len(pool.statements("DELETE FROM local_search")); n != 1 {
		t.Fatalf("unindexed %d times", n)
	}
	failing := &fakePool{fail: map[string]error{"DELETE FROM local_search": errors.New("refused")}}
	r2 := indexed(t, failing)
	r2.save(t, "a.md", "one")
	if err := removeFile(r2, "a.md"); err != nil {
		t.Fatal(err)
	}
	r2.body(t, "a.md")
}

func TestSearchWithNoIndexNamesBothArmsDark(t *testing.T) {
	r := newRig(t, quiet())
	got, err := r.store.Search(bg, "anything", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Hits) != 0 || got.Hits == nil || got.ArmsQueried == nil || len(got.ArmsQueried) != 0 {
		t.Fatalf("answer = %+v", got)
	}
	if !reflect.DeepEqual(got.ArmsDark, []search.SearchArm{search.ArmFTS, search.ArmSemantic}) {
		t.Fatalf("dark = %v", got.ArmsDark)
	}
	_, err = r.store.Search(bg, "  ", "", 0)
	wantRefusal(t, err, CodeBadRequest, "empty query")
}

func TestSearchAnswersRankedHitsWithTheSemanticArmDark(t *testing.T) {
	pool := &fakePool{rows: map[string][][]any{"ts_rank": {
		{"Ideas/blobs.md", 0.9, "the <b>blob</b> store"},
		{"Ideas/trees.md", 0.4, strings.Repeat("x", 300)},
	}}}
	r := indexed(t, pool)
	got, err := r.store.Search(bg, " blob store ", "Ideas/", 500)
	if err != nil {
		t.Fatal(err)
	}
	want := []search.SearchHit{
		{ID: "Ideas/blobs.md", Snippet: "the <b>blob</b> store", Score: 0.9, Arms: []search.SearchArm{search.ArmFTS}},
		{ID: "Ideas/trees.md", Snippet: clip(strings.Repeat("x", 300)), Score: 0.4, Arms: []search.SearchArm{search.ArmFTS}},
	}
	if !reflect.DeepEqual(got.Hits, want) {
		t.Fatalf("hits = %+v", got.Hits)
	}
	if !reflect.DeepEqual(got.ArmsQueried, []search.SearchArm{search.ArmFTS}) || !reflect.DeepEqual(got.ArmsDark, []search.SearchArm{search.ArmSemantic}) {
		t.Fatalf("arms = %v dark %v", got.ArmsQueried, got.ArmsDark)
	}
	query := pool.statements("ts_rank")
	if len(query) != 1 || !reflect.DeepEqual(query[0].args, []any{"blob store", "Ideas/", 128}) {
		t.Fatalf("query = %+v", query)
	}
	if _, err := r.store.Search(bg, "x", "", 0); err != nil {
		t.Fatal(err)
	}
	last := pool.statements("ts_rank")[1]
	if !reflect.DeepEqual(last.args, []any{"x", nil, defaultK}) {
		t.Fatalf("defaults = %+v", last.args)
	}
}

func TestASearchThatFailsNamesTheFullTextArmDark(t *testing.T) {
	for _, fail := range []map[string]error{
		{"ts_rank": errors.New("down")},
		{"CREATE TABLE": errors.New("down")},
	} {
		r := indexed(t, &fakePool{fail: fail})
		got, err := r.store.Search(bg, "q", "", 0)
		if err != nil || len(got.Hits) != 0 || !reflect.DeepEqual(got.ArmsDark, []search.SearchArm{search.ArmFTS, search.ArmSemantic}) {
			t.Fatalf("answer = %+v, %v", got, err)
		}
	}
	pool := &fakePool{rows: map[string][][]any{"ts_rank": {{"a.md", 1.0, "s"}}}}
	if _, err := ftsOf(t, pool, &fakeRows{scanErr: errors.New("scan")}); err == nil {
		t.Fatal("a failed scan answered hits")
	}
	if _, err := ftsOf(t, pool, &fakeRows{endErr: errors.New("end")}); err == nil {
		t.Fatal("a failed cursor answered hits")
	}
}

func TestMentionsSplitsLinkedFromTextMatches(t *testing.T) {
	pool := &fakePool{rows: map[string][][]any{
		"FROM local_links": {{"Ideas/trees.md", "A tree of slots; see [[blobs]]."}},
		"ts_rank": {
			{"Ideas/blobs.md", 0.9, "self"},
			{"Ideas/trees.md", 0.5, "linked already"},
			{"Journal/monday.md", 0.2, "mentions blobs in passing"},
		},
	}}
	r := indexed(t, pool)
	got, err := r.store.Mentions(bg, "Ideas/blobs.md")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Linked, []search.Mention{{ID: "Ideas/trees.md", Snippet: "A tree of slots; see [[blobs]]."}}) {
		t.Fatalf("linked = %+v", got.Linked)
	}
	if !reflect.DeepEqual(got.Unlinked, []search.Mention{{ID: "Journal/monday.md", Snippet: "mentions blobs in passing"}}) {
		t.Fatalf("unlinked = %+v", got.Unlinked)
	}
	linkQuery := pool.statements("FROM local_links")[0]
	if !reflect.DeepEqual(linkQuery.args, []any{"blobs", "Ideas/blobs.md"}) {
		t.Fatalf("link args = %v", linkQuery.args)
	}
}

func TestMentionsOfAStoreWithoutAnIndexOrWithAFailingOneAreEmpty(t *testing.T) {
	for _, store := range []*rig{
		newRig(t, quiet()),
		indexed(t, &fakePool{fail: map[string]error{"FROM local_links": errors.New("down")}}),
	} {
		got, err := store.store.Mentions(bg, "a.md")
		if err != nil || got.Linked == nil || got.Unlinked == nil || len(got.Linked)+len(got.Unlinked) != 0 {
			t.Fatalf("mentions = %+v, %v", got, err)
		}
	}
}

func TestMentionsKeepsTheLinkedWhenTheTextSearchFails(t *testing.T) {
	pool := &fakePool{
		fail: map[string]error{"ts_rank": errors.New("down")},
		rows: map[string][][]any{"FROM local_links": {{"b.md", "[[a]]"}}},
	}
	got, err := indexed(t, pool).store.Mentions(bg, "a.md")
	if err != nil || len(got.Linked) != 1 || len(got.Unlinked) != 0 {
		t.Fatalf("mentions = %+v, %v", got, err)
	}
}

func TestLinkedMentionsOfAnIndexWithNoRowsAreAnEmptyList(t *testing.T) {
	r := indexed(t, &fakePool{})
	got, err := r.store.linkedMentions(bg, "a.md", "a")
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("linked = %v, %v", got, err)
	}
}

func TestLinkedMentionsReportAFailedScanOrCursor(t *testing.T) {
	for _, rows := range []*fakeRows{{scanErr: errors.New("scan")}, {endErr: errors.New("end")}} {
		r := indexed(t, &rowPool{fakePool: &fakePool{}, rows: rows, row: []any{"a.md", "s"}})
		if _, err := r.store.linkedMentions(bg, "a.md", "a"); err == nil {
			t.Fatal("a failed cursor answered linked mentions")
		}
	}
}

// ftsOf runs the full-text query over a pool answering rows.
func ftsOf(t *testing.T, pool *fakePool, rows *fakeRows) ([]search.SearchHit, error) {
	t.Helper()
	r := indexed(t, &rowPool{fakePool: pool, rows: rows, row: []any{"a.md", 1.0, "s"}})
	return r.store.ftsHits(bg, "q", "", 10)
}

// rowPool answers every Query with one cursor.
type rowPool struct {
	*fakePool
	rows *fakeRows
	row  []any
}

func (p *rowPool) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	if err := p.record(sql, args); err != nil {
		return nil, err
	}
	rows := *p.rows
	rows.rows = [][]any{p.row}
	return &rows, nil
}
