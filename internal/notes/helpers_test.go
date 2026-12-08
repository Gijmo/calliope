package notes

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/pgdb"
	"git.notusmi.com/rob/calliope/internal/tree"
)

func bg() context.Context { return context.Background() }

const scope = "notes"

var errFault = errors.New("fault injected")

func hex64(c string) string { return strings.Repeat(c, 64) }

// faultDial is a Fixture whose failAt-th dial call (1-based, counted across
// every method, placed reads included) answers errFault; zero never fails.
type faultDial struct {
	*chaosdial.Fixture

	failAt int
	calls  int
}

func newFaultDial(f *chaosdial.Fixture, failAt int) *faultDial {
	return &faultDial{Fixture: f, failAt: failAt}
}

func (d *faultDial) Admit(
	ctx context.Context,
	ops []chaosdial.Op,
	scope string,
	expect []chaosdial.Expect,
) (chaosdial.AdmitResult, error) {
	err := d.hit()
	if err != nil {
		return chaosdial.AdmitResult{}, err
	}

	return d.Fixture.Admit(ctx, ops, scope, expect)
}

func (d *faultDial) FindByName(ctx context.Context, kind, label string) ([]string, error) {
	err := d.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.FindByName(ctx, kind, label)
}

func (d *faultDial) ResolveNodes(ctx context.Context, tokens []string) (map[string]string, error) {
	err := d.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.ResolveNodes(ctx, tokens)
}

func (d *faultDial) ResolveNodeRefs(ctx context.Context, tokens []string) (map[string]chaosdial.NodeRefRow, error) {
	err := d.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.ResolveNodeRefs(ctx, tokens)
}

func (d *faultDial) Edges(ctx context.Context, token string) ([]chaosdial.NodeEdge, error) {
	err := d.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.Edges(ctx, token)
}

func (d *faultDial) FindByValue(ctx context.Context, scope, predicate, value string) ([]string, error) {
	err := d.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.FindByValue(ctx, scope, predicate, value)
}

func (d *faultDial) PlacedEdges(ctx context.Context, token string) ([]chaosdial.PlacedEdge, error) {
	err := d.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.PlacedEdges(ctx, token)
}

func (d *faultDial) Referrers(ctx context.Context, token string) ([]chaosdial.PlacedEdge, error) {
	err := d.hit()
	if err != nil {
		return nil, err
	}

	return d.Fixture.Referrers(ctx, token)
}

func (d *faultDial) hit() error {
	d.calls++
	if d.calls == d.failAt {
		return errFault
	}

	return nil
}

// sweepFaults runs run once per dial call it makes, failing that call, until a
// run reaches no fault. Every run must answer an error that wraps errFault when
// its fault was reached. build makes a fresh fixture (seeded as the test needs)
// for each run.
func sweepFaults(t *testing.T, build func() *chaosdial.Fixture, run func(d *faultDial) error) {
	t.Helper()
	for key := 1; key < 200; key++ {
		d := newFaultDial(build(), key)
		err := run(d)
		if d.calls < key {
			return
		}
		if !errors.Is(err, errFault) {
			t.Fatalf("fault at dial call %d: error = %v, want errFault", key, err)
		}
	}
	t.Fatal("sweepFaults: no run completed within 200 dial calls")
}

// faultTags wraps a TagStore, failing its failAt-th call (1-based); zero never
// fails.
type faultTags struct {
	TagStore

	failAt int
	calls  int
}

func (s *faultTags) ByNode(ctx context.Context, count string) ([]TagRow, error) {
	err := s.hit()
	if err != nil {
		return nil, err
	}

	return s.TagStore.ByNode(ctx, count)
}

func (s *faultTags) Upsert(ctx context.Context, count, tag, source string) error {
	err := s.hit()
	if err != nil {
		return err
	}

	return s.TagStore.Upsert(ctx, count, tag, source)
}

func (s *faultTags) Remove(ctx context.Context, count, tag string) error {
	err := s.hit()
	if err != nil {
		return err
	}

	return s.TagStore.Remove(ctx, count, tag)
}

func (s *faultTags) hit() error {
	s.calls++
	if s.calls == s.failAt {
		return errFault
	}

	return nil
}

// memBodies is an in-memory tree.NoteBodies; failRead and failSave make that
// half answer errFault.
type memBodies struct {
	bodies   map[string][]tree.Section
	saves    int
	failRead bool
	failSave bool
}

func newMemBodies() *memBodies { return &memBodies{bodies: map[string][]tree.Section{}} }

func (m *memBodies) ReadBody(_ context.Context, node string) ([]tree.Section, error) {
	if m.failRead {
		return nil, errFault
	}

	return m.bodies[node], nil
}

func (m *memBodies) SaveBody(_ context.Context, node string, sectionInput []tree.SectionInput) error {
	if m.failSave {
		return errFault
	}
	m.saves++
	sections := make([]tree.Section, 0, len(sectionInput))
	for i, s := range sectionInput {
		sections = append(
			sections,
			tree.Section{ID: node + ":" + strconv.Itoa(i), Text: s.Text, OrderKey: "a" + strconv.Itoa(i)},
		)
	}
	m.bodies[node] = sections

	return nil
}

// call is one statement a fakeDB was asked for, whitespace collapsed.
type call struct {
	sql  string
	args []any
}

// answer is what a fakeDB gives one statement: the rows (each a slice of column
// values), the rows-affected count, or an error at the point named.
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

	return pgconn.NewCommandTag("INSERT 0 " + strconv.FormatInt(a.affected, 10)), a.err
}

func (d *fakeDB) Query(_ context.Context, sql string, args ...any) (pgdb.Rows, error) {
	a := d.next(sql, args)
	if a.err != nil {
		return pgdb.Rows{}, a.err
	}

	return pgdb.Rows{Rows: &fakeRows{a: a}}, nil
}

func (d *fakeDB) QueryRow(_ context.Context, sql string, args ...any) pgdb.Row {
	return pgdb.Row{Row: &fakeRow{a: d.next(sql, args)}}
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
	case *int:
		*target, _ = val.(int)
	case *string:
		*target, _ = val.(string)
	case **string:
		if s, ok := val.(string); ok {
			*target = &s
		} else {
			*target = nil
		}
	case **time.Time:
		if tm, ok := val.(time.Time); ok {
			*target = &tm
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
