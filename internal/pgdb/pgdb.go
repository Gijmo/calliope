// Package pgdb is calliope's Postgres seam: the narrow query surface the
// stores consume, and the login that opens the pool they run on.
package pgdb

import (
	"context"
	"errors"
	"fmt"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"git.notusmi.com/rob/stellar-core-go/dbauth"
)

// DB is the query surface a store needs. *pgxpool.Pool satisfies it, and a test
// answers it from memory.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Open dials the database named by dsn. The login mode comes from
// STELLAR_DB_AUTH and src is the star's workload identity: dbauth leaves a
// Kairos-leased DSN as pgx parsed it and, in svid mode, makes every handshake
// present the star's current SVID. The ping is what proves the DSN.
func Open(ctx context.Context, dsn string, src dbauth.SVIDSource) (*pgxpool.Pool, error) {
	if dsn == "" {
		return nil, errors.New("pgdb: the database url is empty")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("pgdb: parse config: %w", err)
	}
	if err := dbauth.ConfigureFromEnv(&cfg.ConnConfig.Config, src); err != nil {
		return nil, fmt.Errorf("pgdb: configure: %w", err)
	}
	cfg.ConnConfig.Tracer = otelpgx.NewTracer()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err == nil {
		if err = pool.Ping(ctx); err != nil {
			pool.Close()
			pool = nil
		}
	}
	if err != nil {
		err = fmt.Errorf("pgdb: connect: %w", err)
	}
	return pool, err
}
