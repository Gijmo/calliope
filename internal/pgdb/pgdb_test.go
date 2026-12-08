package pgdb

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/spiffe/go-spiffe/v2/svid/x509svid"

	"git.notusmi.com/rob/stellar-core-go/dbauth"
)

type noSVID struct{}

func (noSVID) SVID() (*x509svid.SVID, error) { return nil, errNoSvidInThisTest }

var (
	_ Querier = (*pgxpool.Pool)(nil)
	_ Querier = (*pgx.Conn)(nil)
	_ DB      = FromPgx(nil)
)

func TestOpenRefusesAnEmptyURL(t *testing.T) {
	t.Parallel()
	_, err := Open(context.Background(), "", noSVID{})
	if err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("err = %v, want one naming the empty url", err)
	}
}

func TestOpenRefusesAnUnparsableURL(t *testing.T) {
	t.Parallel()
	_, err := Open(context.Background(), "postgres://u@127.0.0.1:notaport/db", noSVID{})
	if err == nil || !strings.Contains(err.Error(), "pgdb: parse config") {
		t.Fatalf("err = %v, want pgdb: parse config", err)
	}
}

func TestOpenRefusesAModeThatDoesNotParseBeforeDialing(t *testing.T) {
	t.Setenv(dbauth.EnvMode, "svd")
	_, err := Open(context.Background(), "postgres://u@127.0.0.1:1/db?connect_timeout=1", noSVID{})
	if err == nil || !strings.Contains(err.Error(), "pgdb: configure") || !strings.Contains(err.Error(), dbauth.EnvMode) {
		t.Fatalf("err = %v, want pgdb: configure naming %s", err, dbauth.EnvMode)
	}
}

func TestOpenAConnectThatFailsIsNamedAndClosesThePool(t *testing.T) {
	t.Setenv(dbauth.EnvMode, "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := Open(ctx, "postgres://u@127.0.0.1:1/db?connect_timeout=1", noSVID{})
	if err == nil || !strings.Contains(err.Error(), "pgdb: connect") {
		t.Fatalf("err = %v, want pgdb: connect", err)
	}
}

var errNoSvidInThisTest = errors.New("no svid in this test")

type stubQuerier struct {
	err  error
	rows pgx.Rows
	row  pgx.Row
}

func (q stubQuerier) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.NewCommandTag("UPDATE 3"), q.err
}

func (q stubQuerier) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return q.rows, q.err
}

func (q stubQuerier) QueryRow(context.Context, string, ...any) pgx.Row { return q.row }

type stubRow struct{ val int }

func (r stubRow) Scan(dest ...any) error {
	if p, ok := dest[0].(*int); ok {
		*p = r.val
	}

	return nil
}

func TestFromPgxCarriesTheAnswersThrough(t *testing.T) {
	t.Parallel()
	conn := FromPgx(stubQuerier{row: stubRow{val: 7}})
	tag, err := conn.Exec(context.Background(), "x")
	if err != nil || tag.RowsAffected() != 3 {
		t.Fatalf("Exec = %v, %v, want 3 rows and no error", tag, err)
	}
	rows, err := conn.Query(context.Background(), "x")
	if err != nil || rows.Rows != nil {
		t.Fatalf("Query = %v, %v, want the querier's nil cursor and no error", rows, err)
	}
	var got int
	err = conn.QueryRow(context.Background(), "x").Scan(&got)
	if err != nil || got != 7 {
		t.Fatalf("QueryRow scanned %d, %v, want 7", got, err)
	}
}

func TestFromPgxKeepsTheQuerierErrorsVerbatim(t *testing.T) {
	t.Parallel()
	conn := FromPgx(stubQuerier{err: errNoSvidInThisTest})
	_, err := conn.Exec(context.Background(), "x")
	if !errors.Is(err, errNoSvidInThisTest) || err.Error() != errNoSvidInThisTest.Error() {
		t.Fatalf("Exec err = %v, want the querier's error verbatim", err)
	}
	rows, err := conn.Query(context.Background(), "x")
	if !errors.Is(err, errNoSvidInThisTest) || err.Error() != errNoSvidInThisTest.Error() || rows.Rows != nil {
		t.Fatalf("Query = %v, %v, want an empty cursor and the querier's error verbatim", rows, err)
	}
}
