package notes

import (
	"errors"
	"strings"
	"testing"
)

func TestFixtureTagStore(t *testing.T) {
	s := NewFixtureTagStore()
	for _, r := range [][3]string{{"n1", "#a", "explicit"}, {"n1", "#a", "inline"}, {"n2", "#a", "inline"}, {"n2", "#b", "inline"}} {
		if err := s.Upsert(bg, r[0], r[1], r[2]); err != nil {
			t.Fatal(err)
		}
	}
	rows, _ := s.ByNode(bg, "n1")
	same(t, rows, []TagRow{{"#a", SourceExplicit}})
	rows, _ = s.ByNode(bg, "none")
	same(t, rows, []TagRow{})
	counts, _ := s.Distinct(bg, nil)
	same(t, counts, []TagCount{{"#a", 2}, {"#b", 1}})
	_ = s.Remove(bg, "n2", "#a")
	counts, _ = s.Distinct(bg, nil)
	same(t, counts, []TagCount{{"#a", 1}, {"#b", 1}})
	counts, _ = s.Distinct(bg, IDSet{"n2": {}})
	same(t, counts, []TagCount{{"#a", 1}})
}

func TestFixtureTagStoreOrdersByCollation(t *testing.T) {
	s := NewFixtureTagStore()
	for _, tag := range []string{"#ab", "#a_b", "#a1"} {
		_ = s.Upsert(bg, "n", tag, SourceInline)
	}
	rows, _ := s.ByNode(bg, "n")
	same(t, rows, []TagRow{{"#a_b", SourceInline}, {"#a1", SourceInline}, {"#ab", SourceInline}})
	counts, _ := s.Distinct(bg, nil)
	same(t, counts, []TagCount{{"#a_b", 1}, {"#a1", 1}, {"#ab", 1}})
}

func TestFixtureTagStoreCarriersAreSorted(t *testing.T) {
	s := NewFixtureTagStore()
	_ = s.Upsert(bg, "n2", "#a", SourceInline)
	_ = s.Upsert(bg, "n1", "#a", SourceInline)
	_ = s.Upsert(bg, "n3", "#b", SourceInline)
	got, _ := s.Carriers(bg, "#a")
	same(t, got, []string{"n1", "n2"})
	got, _ = s.Carriers(bg, "#none")
	same(t, got, []string{})
}

func TestIDSet(t *testing.T) {
	s := IDSet{"a": {}}
	if !s.Has("a") || s.Has("b") {
		t.Fatal("Has")
	}
}

func TestPgTagStoreSchema(t *testing.T) {
	db := &fakeDB{}
	if err := NewPgTagStore(db).EnsureSchema(bg); err != nil {
		t.Fatal(err)
	}
	if got, want := db.calls[0].sql, strings.Join(strings.Fields(TagSchemaSQL), " "); got != want {
		t.Fatalf("sql = %q, want %q", got, want)
	}
	if !strings.Contains(TagSchemaSQL, "CHECK (source IN ('inline', 'explicit'))") {
		t.Fatal("the source check is part of the DDL")
	}
	bad := NewPgTagStore(&fakeDB{answers: []answer{{err: errFault}}})
	if err := bad.EnsureSchema(bg); !errors.Is(err, errFault) || !strings.Contains(err.Error(), "tag schema") {
		t.Fatalf("error = %v", err)
	}
}

func TestPgTagStoreByNode(t *testing.T) {
	db := &fakeDB{answers: []answer{{rows: [][]any{{"#a", "explicit"}, {"#b", "weird"}}}}}
	got, err := NewPgTagStore(db).ByNode(bg, "n1")
	if err != nil {
		t.Fatal(err)
	}
	same(t, got, []TagRow{{"#a", SourceExplicit}, {"#b", SourceInline}})
	same(t, db.calls, []call{{"SELECT tag, source FROM note_tags WHERE node_id = $1 ORDER BY tag", []any{"n1"}}})
}

func TestPgTagStoreCarriers(t *testing.T) {
	db := &fakeDB{answers: []answer{{rows: [][]any{{"n1"}, {"n2"}}}}}
	got, err := NewPgTagStore(db).Carriers(bg, "#we")
	if err != nil {
		t.Fatal(err)
	}
	same(t, got, []string{"n1", "n2"})
	same(t, db.calls, []call{{"SELECT node_id FROM note_tags WHERE tag = $1 ORDER BY node_id", []any{"#we"}}})
}

func TestPgTagStoreDistinct(t *testing.T) {
	const sql = "SELECT tag, COUNT(*)::text AS count FROM note_tags " +
		"WHERE NOT (node_id = ANY($1::text[])) GROUP BY tag ORDER BY tag"
	db := &fakeDB{answers: []answer{{rows: [][]any{{"#a", "2"}}}, {rows: [][]any{{"#a", "2"}}}}}
	s := NewPgTagStore(db)
	got, err := s.Distinct(bg, IDSet{"n9": {}})
	if err != nil {
		t.Fatal(err)
	}
	same(t, got, []TagCount{{"#a", 2}})
	same(t, db.calls[0], call{sql, []any{[]string{"n9"}}})
	if _, err := s.Distinct(bg, nil); err != nil {
		t.Fatal(err)
	}
	same(t, db.calls[1], call{sql, []any{[]string{}}})
}

func TestPgTagStoreWrites(t *testing.T) {
	db := &fakeDB{}
	s := NewPgTagStore(db)
	if err := s.Upsert(bg, "n1", "#a", SourceExplicit); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(bg, "n1", "#a"); err != nil {
		t.Fatal(err)
	}
	same(t, db.calls, []call{
		{"INSERT INTO note_tags (node_id, tag, source) VALUES ($1, $2, $3) ON CONFLICT (node_id, tag) DO NOTHING", []any{"n1", "#a", "explicit"}},
		{"DELETE FROM note_tags WHERE node_id = $1 AND tag = $2", []any{"n1", "#a"}},
	})
	failing := NewPgTagStore(&fakeDB{answers: []answer{{err: errFault}, {err: errFault}}})
	if err := failing.Upsert(bg, "n", "#a", SourceInline); !errors.Is(err, errFault) {
		t.Fatalf("Upsert error = %v", err)
	}
	if err := failing.Remove(bg, "n", "#a"); !errors.Is(err, errFault) {
		t.Fatalf("Remove error = %v", err)
	}
}

func TestPgTagStoreReadFaults(t *testing.T) {
	reads := map[string]func(s *PgTagStore) error{
		"by node":  func(s *PgTagStore) error { _, err := s.ByNode(bg, "n"); return err },
		"distinct": func(s *PgTagStore) error { _, err := s.Distinct(bg, nil); return err },
		"carriers": func(s *PgTagStore) error { _, err := s.Carriers(bg, "#a"); return err },
	}
	rows := map[string][][]any{
		"by node":  {{"#a", "inline"}},
		"distinct": {{"#a", "1"}},
		"carriers": {{"n1"}},
	}
	for name, read := range reads {
		for fault, a := range map[string]answer{
			"query": {err: errFault},
			"scan":  {rows: rows[name], scanErr: errFault},
			"rows":  {rowsErr: errFault},
		} {
			if err := read(NewPgTagStore(&fakeDB{answers: []answer{a}})); !errors.Is(err, errFault) {
				t.Errorf("%s %s: error = %v, want errFault", name, fault, err)
			}
		}
	}
	if _, err := NewPgTagStore(&fakeDB{answers: []answer{{rows: [][]any{{"#a", "many"}}}}}).Distinct(bg, nil); err == nil || !strings.Contains(err.Error(), `count "many"`) {
		t.Fatalf("a non-numeric count: error = %v", err)
	}
}
