package notes

import (
	"errors"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"
)

func TestFixtureTagStore(t *testing.T) {
	t.Parallel()
	fixtureTagStore := NewFixtureTagStore()
	for _, reader := range [][3]string{
		{"n1", "#a", testExplicit},
		{"n1", "#a", testInline},
		{"n2", "#a", testInline},
		{"n2", "#b", testInline},
	} {
		err := fixtureTagStore.Upsert(bg(), reader[0], reader[1], reader[2])
		asserts.NoErr(t, err)
	}
	rows, _ := fixtureTagStore.ByNode(bg(), "n1")
	same(t, rows, []TagRow{{"#a", SourceExplicit}})
	rows, _ = fixtureTagStore.ByNode(bg(), "none")
	same(t, rows, []TagRow{})
	counts, _ := fixtureTagStore.Distinct(bg(), nil)
	same(t, counts, []TagCount{{"#a", 2}, {"#b", 1}})
	_ = fixtureTagStore.Remove(bg(), "n2", "#a")
	counts, _ = fixtureTagStore.Distinct(bg(), nil)
	same(t, counts, []TagCount{{"#a", 1}, {"#b", 1}})
	counts, _ = fixtureTagStore.Distinct(bg(), IDSet{"n2": {}})
	same(t, counts, []TagCount{{"#a", 1}})
}

func TestFixtureTagStoreOrdersByCollation(t *testing.T) {
	t.Parallel()
	fixtureTagStore := NewFixtureTagStore()
	for _, tag := range []string{testAb, testAB3, testA1} {
		_ = fixtureTagStore.Upsert(bg(), "n", tag, SourceInline)
	}
	rows, _ := fixtureTagStore.ByNode(bg(), "n")
	same(t, rows, []TagRow{{testAB3, SourceInline}, {testA1, SourceInline}, {testAb, SourceInline}})
	counts, _ := fixtureTagStore.Distinct(bg(), nil)
	same(t, counts, []TagCount{{testAB3, 1}, {testA1, 1}, {testAb, 1}})
}

func TestFixtureTagStoreCarriersAreSorted(t *testing.T) {
	t.Parallel()
	fixtureTagStore := NewFixtureTagStore()
	_ = fixtureTagStore.Upsert(bg(), "n2", "#a", SourceInline)
	_ = fixtureTagStore.Upsert(bg(), "n1", "#a", SourceInline)
	_ = fixtureTagStore.Upsert(bg(), "n3", "#b", SourceInline)
	got, _ := fixtureTagStore.Carriers(bg(), "#a")
	same(t, got, []string{"n1", "n2"})
	got, _ = fixtureTagStore.Carriers(bg(), "#none")
	same(t, got, []string{})
}

func TestIDSet(t *testing.T) {
	t.Parallel()
	s := IDSet{"a": {}}
	if !s.Has("a") || s.Has("b") {
		t.Fatal("Has")
	}
}

func TestPgTagStoreSchema(t *testing.T) {
	t.Parallel()
	db := &fakeDB{}
	err := NewPgTagStore(db).EnsureSchema(bg())
	asserts.NoErr(t, err)
	if got, want := db.calls[0].sql, strings.Join(strings.Fields(TagSchemaSQL), " "); got != want {
		t.Fatalf("sql = %q, want %q", got, want)
	}
	if !strings.Contains(TagSchemaSQL, "CHECK (source IN ('inline', 'explicit'))") {
		t.Fatal("the source check is part of the DDL")
	}
	bad := NewPgTagStore(&fakeDB{answers: []answer{{err: errFault}}})
	err = bad.EnsureSchema(bg())
	if !errors.Is(err, errFault) || !strings.Contains(err.Error(), "tag schema") {
		t.Fatalf("error = %v", err)
	}
}

func TestPgTagStoreByNode(t *testing.T) {
	t.Parallel()
	database := &fakeDB{answers: []answer{{rows: [][]any{{"#a", testExplicit}, {"#b", "weird"}}}}}
	got, err := NewPgTagStore(database).ByNode(bg(), "n1")
	asserts.NoErr(t, err)
	same(t, got, []TagRow{{"#a", SourceExplicit}, {"#b", SourceInline}})
	same(t, database.calls, []call{{"SELECT tag, source FROM note_tags WHERE node_id = $1 ORDER BY tag", []any{"n1"}}})
}

func TestPgTagStoreCarriers(t *testing.T) {
	t.Parallel()
	dbConn := &fakeDB{answers: []answer{{rows: [][]any{{"n1"}, {"n2"}}}}}
	got, err := NewPgTagStore(dbConn).Carriers(bg(), "#we")
	asserts.NoErr(t, err)
	same(t, got, []string{"n1", "n2"})
	same(t, dbConn.calls, []call{{"SELECT node_id FROM note_tags WHERE tag = $1 ORDER BY node_id", []any{"#we"}}})
}

func TestPgTagStoreDistinct(t *testing.T) {
	t.Parallel()
	const sql = "SELECT tag, COUNT(*)::text AS count FROM note_tags " +
		"WHERE NOT (node_id = ANY($1::text[])) GROUP BY tag ORDER BY tag"
	database := &fakeDB{answers: []answer{{rows: [][]any{{"#a", "2"}}}, {rows: [][]any{{"#a", "2"}}}}}
	pgTagStore := NewPgTagStore(database)
	got, err := pgTagStore.Distinct(bg(), IDSet{"n9": {}})
	asserts.NoErr(t, err)
	same(t, got, []TagCount{{"#a", 2}})
	same(t, database.calls[0], call{sql, []any{[]string{"n9"}}})
	_, err = pgTagStore.Distinct(bg(), nil)
	asserts.NoErr(t, err)
	same(t, database.calls[1], call{sql, []any{[]string{}}})
}

func TestPgTagStoreWrites(t *testing.T) {
	t.Parallel()
	database := &fakeDB{}
	s := NewPgTagStore(database)
	err := s.Upsert(bg(), "n1", "#a", SourceExplicit)
	asserts.NoErr(t, err)
	err = s.Remove(bg(), "n1", "#a")
	asserts.NoErr(t, err)
	same(t, database.calls, []call{
		{
			"INSERT INTO note_tags (node_id, tag, source) VALUES ($1, $2, $3) ON CONFLICT (node_id, tag) DO NOTHING",
			[]any{"n1", "#a", testExplicit},
		},
		{"DELETE FROM note_tags WHERE node_id = $1 AND tag = $2", []any{"n1", "#a"}},
	})
	failing := NewPgTagStore(&fakeDB{answers: []answer{{err: errFault}, {err: errFault}}})
	err = failing.Upsert(bg(), "n", "#a", SourceInline)
	if !errors.Is(err, errFault) {
		t.Fatalf("Upsert error = %v", err)
	}
	err = failing.Remove(bg(), "n", "#a")
	if !errors.Is(err, errFault) {
		t.Fatalf("Remove error = %v", err)
	}
}

func TestPgTagStoreReadFaults(t *testing.T) {
	t.Parallel()
	reads := map[string]func(s *PgTagStore) error{
		"by node": func(s *PgTagStore) error {
			_, err := s.ByNode(bg(), "n")

			return err
		},
		"distinct": func(s *PgTagStore) error {
			_, err := s.Distinct(bg(), nil)

			return err
		},
		"carriers": func(s *PgTagStore) error {
			_, err := s.Carriers(bg(), "#a")

			return err
		},
	}
	rows := map[string][][]any{
		"by node":  {{"#a", testInline}},
		"distinct": {{"#a", "1"}},
		"carriers": {{"n1"}},
	}
	for name, read := range reads {
		for fault, a := range map[string]answer{
			"query": {err: errFault},
			"scan":  {rows: rows[name], scanErr: errFault},
			"rows":  {rowsErr: errFault},
		} {
			err := read(NewPgTagStore(&fakeDB{answers: []answer{a}}))
			if !errors.Is(err, errFault) {
				t.Errorf("%s %s: error = %v, want errFault", name, fault, err)
			}
		}
	}
	_, err := NewPgTagStore(&fakeDB{answers: []answer{{rows: [][]any{{"#a", "many"}}}}}).Distinct(bg(), nil)
	if err == nil || !strings.Contains(err.Error(), `count "many"`) {
		t.Fatalf("a non-numeric count: error = %v", err)
	}
}

const testExplicit = "explicit"
