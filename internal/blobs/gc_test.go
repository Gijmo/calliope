package blobs

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"
)

func eqCalls(t *testing.T, got, want []call) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %+v\nwant   %+v", got, want)
	}
}

func TestGcMaxIDReadsMaxAsTextAndNullIsNoID(t *testing.T) {
	t.Parallel()
	database := &fakeDB{answers: []answer{{rows: [][]any{{"42"}}}, {rows: [][]any{{nil}}}}}
	g := NewGc(database)
	id, found, err := g.MaxID(bg())
	if err != nil || !found || id != "42" {
		t.Fatalf("MaxID = %q, %v, %v", id, found, err)
	}
	_, found, err = g.MaxID(bg())
	if err != nil || found {
		t.Fatalf("MaxID of an empty store = %v, %v; want false, nil", found, err)
	}
	if database.calls[0].sql != "SELECT max(id)::text AS max FROM blobs" || database.calls[0].args != nil {
		t.Fatalf("calls[0] = %+v", database.calls[0])
	}
}

func TestGcMaxIDNamesAFailure(t *testing.T) {
	t.Parallel()
	_, _, err := NewGc(&fakeDB{answers: []answer{{err: errBoom}}}).MaxID(bg())
	if err == nil || !strings.Contains(err.Error(), "blobs: gc max id") {
		t.Fatalf("err = %v", err)
	}
}

func TestGcListIDsUpToBindsTheBoundAndAnswersRowOrder(t *testing.T) {
	t.Parallel()
	db := &fakeDB{answers: []answer{{rows: [][]any{{int64(1)}, {int64(2)}, {int64(5)}}}}}
	got, err := NewGc(db).ListIDsUpTo(bg(), "7")
	if err != nil || !reflect.DeepEqual(got, []string{"1", "2", "5"}) {
		t.Fatalf("ListIDsUpTo = %v, %v", got, err)
	}
	eqCalls(t, db.calls, []call{{sql: "SELECT id FROM blobs WHERE id <= $1 ORDER BY id", args: []any{int64(7)}}})
}

func TestGcReadMarksReadsTheMarkIDsInOrder(t *testing.T) {
	t.Parallel()
	db := &fakeDB{answers: []answer{{rows: [][]any{{int64(3)}, {int64(9)}}}}}
	got, err := NewGc(db).ReadMarks(bg())
	if err != nil || !reflect.DeepEqual(got, []string{"3", "9"}) {
		t.Fatalf("ReadMarks = %v, %v", got, err)
	}
	eqCalls(t, db.calls, []call{{sql: "SELECT id FROM blob_gc_marks ORDER BY id"}})
}

func TestGcListingNamesEachFailure(t *testing.T) {
	t.Parallel()
	boom := errBoom
	cases := map[string]answer{
		testQuery:  {err: boom},
		testScan:   {rows: [][]any{{int64(1)}}, scanErr: boom},
		testRowser: {rowsErr: boom},
	}
	for name, a := range cases {
		_, err := NewGc(&fakeDB{answers: []answer{a}}).ReadMarks(bg())
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "blobs: gc read marks") {
			t.Errorf("read marks %s: err = %v", name, err)
		}
		_, err = NewGc(&fakeDB{answers: []answer{a}}).ListIDsUpTo(bg(), "1")
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "blobs: gc list ids") {
			t.Errorf("list ids %s: err = %v", name, err)
		}
	}
	_, err := NewGc(&fakeDB{}).ListIDsUpTo(bg(), "x")
	if err == nil || !strings.Contains(err.Error(), "blobs: gc list ids") {
		t.Errorf("a non-numeric bound: err = %v", err)
	}
}

func TestGcWriteMarksClearsThenInsertsOneBigintArray(t *testing.T) {
	t.Parallel()
	db := &fakeDB{}
	err := NewGc(db).WriteMarks(bg(), []string{"4", "8"})
	asserts.NoErr(t, err)
	eqCalls(t, db.calls, []call{
		{sql: "DELETE FROM blob_gc_marks"},
		{
			sql:  "INSERT INTO blob_gc_marks (id) SELECT unnest($1::bigint[]) ON CONFLICT (id) DO NOTHING",
			args: []any{[]int64{4, 8}},
		},
	})
}

func TestGcWriteMarksWithNoIDsOnlyClears(t *testing.T) {
	t.Parallel()
	db := &fakeDB{}
	err := NewGc(db).WriteMarks(bg(), nil)
	asserts.NoErr(t, err)
	eqCalls(t, db.calls, []call{{sql: "DELETE FROM blob_gc_marks"}})
}

func TestGcWriteMarksNamesEachFailure(t *testing.T) {
	t.Parallel()
	boom := errBoom
	for name, db := range map[string]*fakeDB{
		"clear":  {answers: []answer{{err: boom}}},
		"insert": {answers: []answer{{}, {err: boom}}},
	} {
		err := NewGc(db).WriteMarks(bg(), []string{"1"})
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "blobs: gc write marks") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	err := NewGc(&fakeDB{}).WriteMarks(bg(), []string{"x"})
	if err == nil || !strings.Contains(err.Error(), "not a bigint") {
		t.Errorf("a non-numeric mark: err = %v", err)
	}
}

func TestGcReapDeletesTheBlobsThenTheirMarksAndAnswersTheBlobsDeleted(t *testing.T) {
	t.Parallel()
	db := &fakeDB{answers: []answer{{affected: 2}, {affected: 9}}}
	n, err := NewGc(db).Reap(bg(), []string{"1", "2"})
	if err != nil || n != 2 {
		t.Fatalf("Reap = %d, %v; want 2", n, err)
	}
	eqCalls(t, db.calls, []call{
		{sql: "DELETE FROM blobs WHERE id = ANY($1::bigint[])", args: []any{[]int64{1, 2}}},
		{sql: "DELETE FROM blob_gc_marks WHERE id = ANY($1::bigint[])", args: []any{[]int64{1, 2}}},
	})
}

func TestGcReapWithNoIDsTouchesNothing(t *testing.T) {
	t.Parallel()
	db := &fakeDB{}
	n, err := NewGc(db).Reap(bg(), nil)
	if err != nil || n != 0 || len(db.calls) != 0 {
		t.Fatalf("Reap(nil) = %d, %v with %d calls", n, err, len(db.calls))
	}
}

func TestGcReapNamesEachFailure(t *testing.T) {
	t.Parallel()
	boom := errBoom
	for name, db := range map[string]*fakeDB{
		"blobs": {answers: []answer{{err: boom}}},
		"marks": {answers: []answer{{}, {err: boom}}},
	} {
		_, err := NewGc(db).Reap(bg(), []string{"1"})
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "blobs: gc reap") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	_, err := NewGc(&fakeDB{}).Reap(bg(), []string{"x"})
	if err == nil || !strings.Contains(err.Error(), "not a bigint") {
		t.Errorf("a non-numeric id: err = %v", err)
	}
}

func three(t *testing.T) (*FixtureStore, *FixtureGc) {
	t.Helper()
	s := NewFixtureStore()
	for _, text := range []string{"one", "two", "three"} {
		mustMint(t, s, text)
	}

	return s, NewFixtureGc(s)
}

func TestFixtureGcListsOnlyTheIDsUpToTheSnapshotAscending(t *testing.T) {
	t.Parallel()
	_, fixtureGc := three(t)
	for upTo, want := range map[string][]string{"2": {"1", "2"}, "3": {"1", "2", "3"}, "0": {}} {
		got, _ := fixtureGc.ListIDsUpTo(bg(), upTo)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ListIDsUpTo(%s) = %v, want %v", upTo, got, want)
		}
	}
	if id, ok, _ := fixtureGc.MaxID(bg()); !ok || id != "3" {
		t.Fatalf("MaxID = %q, %v", id, ok)
	}
	if _, ok, _ := NewFixtureGc(NewFixtureStore()).MaxID(bg()); ok {
		t.Fatal("an empty store has a max id")
	}
}

func TestFixtureGcReapDropsExactlyTheReapedIDsFromTheMarks(t *testing.T) {
	t.Parallel()
	fixtureStore, g := three(t)
	_ = g.WriteMarks(bg(), []string{"1", "2", "3"})
	if n, _ := g.Reap(bg(), []string{"2"}); n != 1 {
		t.Fatalf("Reap = %d, want 1", n)
	}
	marks, _ := g.ReadMarks(bg())
	if !reflect.DeepEqual(marks, []string{"1", "3"}) || fixtureStore.Size() != 2 {
		t.Fatalf("marks = %v with %d blobs left", marks, fixtureStore.Size())
	}
}

const testQuery = "query"

const testScan = "scan"

const testRowser = "rowser"

var errBoom = errors.New("boom")
