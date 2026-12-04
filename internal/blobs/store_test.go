package blobs

import (
	"context"
	"errors"
	"strings"
	"testing"
)

var bg = context.Background()

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

func TestSchemaSQLIsTheBlobsDDL(t *testing.T) {
	for _, want := range []string{
		"CREATE OR REPLACE FUNCTION blob_content_hash(t text) RETURNS bytea",
		"CREATE TABLE IF NOT EXISTS blobs (",
		"id   bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY",
		"CREATE UNIQUE INDEX IF NOT EXISTS blobs_content_key",
		"ON blobs (blob_content_hash(text));",
		"CREATE INDEX IF NOT EXISTS blobs_text_fts",
		"CREATE TABLE IF NOT EXISTS blob_gc_marks (",
	} {
		if !strings.Contains(SchemaSQL, want) {
			t.Errorf("SchemaSQL lacks %q", want)
		}
	}
}

func TestEnsureSchemaRunsTheDDLOnce(t *testing.T) {
	db := &fakeDB{}
	if err := NewStore(db).EnsureSchema(bg); err != nil {
		t.Fatal(err)
	}
	if len(db.calls) != 1 || db.calls[0].sql != collapse(SchemaSQL) || len(db.calls[0].args) != 0 {
		t.Fatalf("calls = %+v, want the DDL alone", db.calls)
	}
}

func TestEnsureSchemaNamesAFailure(t *testing.T) {
	boom := errors.New("boom")
	err := NewStore(&fakeDB{answers: []answer{{err: boom}}}).EnsureSchema(bg)
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "blobs: schema") {
		t.Fatalf("err = %v, want blobs: schema wrapping boom", err)
	}
}

func TestMintAnswersTheNewID(t *testing.T) {
	db := &fakeDB{answers: []answer{{rows: [][]any{{int64(42)}}}}}
	id, err := NewStore(db).Mint(bg, "prose")
	if err != nil || id != "42" {
		t.Fatalf("Mint = %q, %v; want 42", id, err)
	}
	if len(db.calls) != 1 || !strings.Contains(db.calls[0].sql, "ON CONFLICT (blob_content_hash(text)) DO NOTHING RETURNING id") {
		t.Fatalf("calls = %+v, want one insert with the conflict key", db.calls)
	}
	if got := db.calls[0].args; len(got) != 1 || got[0] != "prose" {
		t.Fatalf("args = %v, want the text", got)
	}
}

func TestMintOfExistingTextFallsBackToTheFindAndWritesNothing(t *testing.T) {
	db := &fakeDB{answers: []answer{{}, {rows: [][]any{{int64(7)}}}}}
	id, err := NewStore(db).Mint(bg, "again")
	if err != nil || id != "7" {
		t.Fatalf("Mint = %q, %v; want 7", id, err)
	}
	if len(db.calls) != 2 || !strings.HasPrefix(db.calls[1].sql, "SELECT id FROM blobs WHERE blob_content_hash(text) = blob_content_hash($1) AND text = $1") {
		t.Fatalf("calls = %+v, want the insert then the find", db.calls)
	}
}

func TestMintFailsLoudlyWhenTheConflictRowIsNotTheText(t *testing.T) {
	_, err := NewStore(&fakeDB{answers: []answer{{}, {}}}).Mint(bg, "collided")
	if err == nil || !strings.Contains(err.Error(), "content-key conflict but no row matches the text") {
		t.Fatalf("err = %v, want the collision refusal", err)
	}
}

func TestMintNamesAnInsertFailure(t *testing.T) {
	boom := errors.New("boom")
	_, err := NewStore(&fakeDB{answers: []answer{{err: boom}}}).Mint(bg, "x")
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "blobs: mint") {
		t.Fatalf("err = %v, want blobs: mint wrapping boom", err)
	}
}

func TestMintPassesAFindFailureThrough(t *testing.T) {
	boom := errors.New("boom")
	_, err := NewStore(&fakeDB{answers: []answer{{}, {err: boom}}}).Mint(bg, "x")
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "blobs: find") {
		t.Fatalf("err = %v, want blobs: find wrapping boom", err)
	}
}

func TestGetTextAnswersTheTextAndFalseForNoRow(t *testing.T) {
	db := &fakeDB{answers: []answer{{rows: [][]any{{"hello"}}}, {}}}
	s := NewStore(db)
	if text, ok, err := s.GetText(bg, "5"); err != nil || !ok || text != "hello" {
		t.Fatalf("GetText = %q, %v, %v", text, ok, err)
	}
	if got := db.calls[0].args; len(got) != 1 || got[0] != int64(5) {
		t.Fatalf("args = %v, want the id as a bigint", got)
	}
	if _, ok, err := s.GetText(bg, "999999999"); err != nil || ok {
		t.Fatalf("GetText of a missing id = %v, %v; want false, nil", ok, err)
	}
}

func TestGetTextRefusesANonNumericIDAndNamesAQueryFailure(t *testing.T) {
	s := NewStore(&fakeDB{answers: []answer{{err: errors.New("boom")}}})
	if _, _, err := s.GetText(bg, "abc"); err == nil || !strings.Contains(err.Error(), "not a bigint") {
		t.Fatalf("err = %v, want the bigint refusal", err)
	}
	if _, _, err := s.GetText(bg, "1"); err == nil || !strings.Contains(err.Error(), "blobs: get") {
		t.Fatalf("err = %v, want blobs: get", err)
	}
}

func TestGetTextsBatchesInOneQueryAndKeysByDecimalID(t *testing.T) {
	db := &fakeDB{answers: []answer{{rows: [][]any{{int64(3), "c"}, {int64(1), "a"}}}}}
	got, err := NewStore(db).GetTexts(bg, []string{"1", "2", "3"})
	if err != nil || len(got) != 2 || got["1"] != "a" || got["3"] != "c" {
		t.Fatalf("GetTexts = %v, %v", got, err)
	}
	if len(db.calls) != 1 || db.calls[0].sql != "SELECT id, text FROM blobs WHERE id = ANY($1::bigint[])" {
		t.Fatalf("calls = %+v, want the one batched select", db.calls)
	}
	ids, ok := db.calls[0].args[0].([]int64)
	if !ok || len(ids) != 3 || ids[2] != 3 {
		t.Fatalf("args = %v, want the ids as one bigint array", db.calls[0].args)
	}
}

func TestGetTextsWithNoIDsAsksNothing(t *testing.T) {
	db := &fakeDB{}
	got, err := NewStore(db).GetTexts(bg, nil)
	if err != nil || len(got) != 0 || len(db.calls) != 0 {
		t.Fatalf("GetTexts(nil) = %v, %v with %d calls; want an empty map and no query", got, err, len(db.calls))
	}
}

func TestGetTextsNamesEachFailure(t *testing.T) {
	boom := errors.New("boom")
	cases := map[string]answer{
		"query":  {err: boom},
		"scan":   {rows: [][]any{{int64(1), "a"}}, scanErr: boom},
		"rowser": {rowsErr: boom},
	}
	for name, a := range cases {
		_, err := NewStore(&fakeDB{answers: []answer{a}}).GetTexts(bg, []string{"1"})
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "blobs: get texts") {
			t.Errorf("%s: err = %v, want blobs: get texts wrapping boom", name, err)
		}
	}
	if _, err := NewStore(&fakeDB{}).GetTexts(bg, []string{"x"}); err == nil || !strings.Contains(err.Error(), "not a bigint") {
		t.Errorf("err = %v, want the bigint refusal", err)
	}
}

func TestFindByContentAnswersTheIDOrFalse(t *testing.T) {
	db := &fakeDB{answers: []answer{{rows: [][]any{{int64(9)}}}, {}, {err: errors.New("boom")}}}
	s := NewStore(db)
	if id, ok, err := s.FindByContent(bg, "t"); err != nil || !ok || id != "9" {
		t.Fatalf("FindByContent = %q, %v, %v", id, ok, err)
	}
	if _, ok, err := s.FindByContent(bg, "t"); err != nil || ok {
		t.Fatalf("a text never stored = %v, %v; want false, nil", ok, err)
	}
	if _, _, err := s.FindByContent(bg, "t"); err == nil || !strings.Contains(err.Error(), "blobs: find") {
		t.Fatalf("err = %v, want blobs: find", err)
	}
}

func TestSearchBindsTheQueryAndTheLimitAndMapsRows(t *testing.T) {
	db := &fakeDB{answers: []answer{
		{rows: [][]any{{int64(7), 0.5}, {int64(3), 0.25}}},
		{},
	}}
	s := NewStore(db)
	hits, err := s.Search(bg, "zeppelin", DefaultSearchLimit)
	if err != nil || len(hits) != 2 || hits[0] != (SearchHit{ID: "7", Rank: 0.5}) || hits[1] != (SearchHit{ID: "3", Rank: 0.25}) {
		t.Fatalf("Search = %v, %v", hits, err)
	}
	if got := db.calls[0].args; len(got) != 2 || got[0] != "zeppelin" || got[1] != 20 {
		t.Fatalf("args = %v, want the query and the default limit of 20", got)
	}
	if hits, err := s.Search(bg, "zeppelin", 5); err != nil || len(hits) != 0 || db.calls[1].args[1] != 5 {
		t.Fatalf("Search with a limit = %v, %v args %v", hits, err, db.calls[1].args)
	}
}

func TestSearchNamesEachFailure(t *testing.T) {
	boom := errors.New("boom")
	cases := map[string]answer{
		"query":  {err: boom},
		"scan":   {rows: [][]any{{int64(1), 0.1}}, scanErr: boom},
		"rowser": {rowsErr: boom},
	}
	for name, a := range cases {
		_, err := NewStore(&fakeDB{answers: []answer{a}}).Search(bg, "q", 1)
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "blobs: search") {
			t.Errorf("%s: err = %v, want blobs: search wrapping boom", name, err)
		}
	}
}
