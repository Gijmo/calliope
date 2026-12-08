package blobs

import (
	"context"
	"strconv"
	"strings"

	"git.notusmi.com/rob/calliope/internal/pgdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// call is one statement a fakeDB was asked for, whitespace collapsed.
type call struct {
	sql  string
	args []any
}

// answer is what a fakeDB gives one statement: the rows (each a slice of the
// column values), the rows-affected count, or an error at the point named.
type answer struct {
	rows     [][]any
	affected int64
	err      error
	scanErr  error
	rowsErr  error
}

// fakeDB answers the queued answers in order, then an empty one, and records
// every call.
type fakeDB struct {
	calls   []call
	answers []answer
}

func (d *fakeDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	a := d.next(sql, args)

	return pgconn.NewCommandTag("DELETE " + strconv.FormatInt(a.affected, 10)), a.err
}

func (d *fakeDB) Query(_ context.Context, sql string, args ...any) (pgdb.Rows, error) {
	a := d.next(sql, args)
	if a.err != nil {
		return pgdb.Rows{}, a.err
	}

	return pgdb.Rows{Rows: &fakeRows{a: a}}, nil
}

func (d *fakeDB) QueryRow(_ context.Context, sql string, args ...any) pgdb.Row {
	a := d.next(sql, args)

	return pgdb.Row{Row: &fakeRow{a: a}}
}

func (d *fakeDB) next(sql string, args []any) answer {
	d.calls = append(d.calls, call{sql: strings.Join(strings.Fields(sql), " "), args: args})
	if len(d.answers) == 0 {
		return answer{}
	}
	a := d.answers[0]
	d.answers = d.answers[1:]

	return a
}

// assign copies one column value into a scan destination.
func assign(dest, val any) {
	switch target := dest.(type) {
	case *int64:
		*target, _ = val.(int64)
	case *string:
		*target, _ = val.(string)
	case *float64:
		*target, _ = val.(float64)
	case **string:
		if s, ok := val.(string); ok {
			*target = &s
		} else {
			*target = nil
		}
	}
}

func scanInto(row []any, dest []any) error {
	for i, d := range dest {
		assign(d, row[i])
	}

	return nil
}

type fakeRow struct{ a answer }

func (r *fakeRow) Scan(dest ...any) error {
	if r.a.err != nil {
		return r.a.err
	}
	if len(r.a.rows) == 0 {
		return pgx.ErrNoRows
	}
	if r.a.scanErr != nil {
		return r.a.scanErr
	}

	return scanInto(r.a.rows[0], dest)
}

type fakeRows struct {
	a   answer
	pos int
}

func (r *fakeRows) Close()                                       {}
func (r *fakeRows) Err() error                                   { return r.a.rowsErr }
func (r *fakeRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *fakeRows) Values() ([]any, error)                       { return nil, nil }
func (r *fakeRows) RawValues() [][]byte                          { return nil }
func (r *fakeRows) TypeMap() *pgtype.Map                         { return nil }
func (r *fakeRows) Conn() *pgx.Conn                              { return nil }
func (r *fakeRows) Next() bool {
	r.pos++

	return r.pos <= len(r.a.rows)
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.a.scanErr != nil {
		return r.a.scanErr
	}

	return scanInto(r.a.rows[r.pos-1], dest)
}
