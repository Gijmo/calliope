// Package pgdb is calliope's Postgres seam: the narrow query surface the
// stores consume, and the login that opens the pool they run on.
package pgdb

import (
	"context"
	"fmt"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"git.notusmi.com/rob/stellar-core-go/dbauth"
)

// Rows is the cursor a Query answers: a concrete wrapper over pgx.Rows, so the
// stores and their fakes never return an interface.
type Rows struct{ pgx.Rows }

// Row is the single row a QueryRow answers: a concrete wrapper over pgx.Row.
type Row struct{ pgx.Row }

// DB is the query surface a store needs. FromPgx adapts a pool or a connection
// to it, and a test answers it from memory.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) Row
}

// Querier is the pgx-shaped surface *pgxpool.Pool and *pgx.Conn both carry.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Conn is a DB handle a seam hands out. Its zero value holds no database.
type Conn struct{ DB }

// FromPgx adapts a pgx pool or connection to a Conn.
func FromPgx(q Querier) Conn { return FromFuncs(q.Exec, q.Query, q.QueryRow) }

// FromFuncs adapts three pgx-shaped calls to a Conn.
func FromFuncs(
	exec func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error),
	query func(ctx context.Context, sql string, args ...any) (pgx.Rows, error),
	queryRow func(ctx context.Context, sql string, args ...any) pgx.Row,
) Conn {
	return Conn{DB: pgxDB{exec: exec, query: query, queryRow: queryRow}}
}

type pgxDB struct {
	exec     func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	query    func(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	queryRow func(ctx context.Context, sql string, args ...any) pgx.Row
}

func (d pgxDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	tag, err := d.exec(ctx, sql, args...)
	if err != nil {
		return tag, fmt.Errorf("%w", err)
	}

	return tag, nil
}

func (d pgxDB) Query(ctx context.Context, sql string, args ...any) (Rows, error) {
	rows, err := d.query(ctx, sql, args...)
	if err != nil {
		return Rows{}, fmt.Errorf("%w", err)
	}

	return Rows{Rows: rows}, nil
}

func (d pgxDB) QueryRow(ctx context.Context, sql string, args ...any) Row {
	return Row{Row: d.queryRow(ctx, sql, args...)}
}

// Open dials the database named by dsn. The login mode comes from
// STELLAR_DB_AUTH and src is the star's workload identity: dbauth leaves a
// Kairos-leased DSN as pgx parsed it and, in svid mode, makes every handshake
// present the star's current SVID. The ping is what proves the DSN.
func Open(ctx context.Context, dsn string, src dbauth.SVIDSource) (*pgxpool.Pool, error) {
	if dsn == "" {
		return nil, errPgdbTheDatabaseURLIs
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("pgdb: parse config: %w", err)
	}
	err = dbauth.ConfigureFromEnv(&cfg.ConnConfig.Config, src)
	if err != nil {
		return nil, fmt.Errorf("pgdb: configure: %w", err)
	}
	cfg.ConnConfig.Tracer = otelpgx.NewTracer()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err == nil {
		err = pool.Ping(ctx)
		if err != nil {
			pool.Close()
			pool = nil
		}
	}
	if err != nil {
		err = fmt.Errorf("pgdb: connect: %w", err)
	}

	return pool, err
}
