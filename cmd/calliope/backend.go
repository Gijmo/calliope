package main

import (
	"context"
	"fmt"
	"time"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/pgdb"
	"git.notusmi.com/rob/calliope/internal/tree"
	"git.notusmi.com/rob/stellar-core-go/dbauth"
)

// backend is the facet stores a server runs against.
type backend struct {
	revisions  notes.RevisionStore
	chaos      *chaosdial.Facet
	tags       notes.TagStore
	containers *tree.Facet

	// schemas are the bootstraps a pg backend runs before it serves.
	schemas []func(context.Context) error
	closer  func()

	// The fixture's own handles, for a test to drive; nil on pg.
	fixture *chaosdial.Fixture
	prose   *blobs.FixtureStore
}

func lookupOf(getenv func(string) string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v := getenv(name)

		return v, v != ""
	}
}

func fixtureBackend(getenv func(string) string) *backend {
	revisions := notes.NewFixtureRevisionStore()
	fixture := chaosdial.NewFixture()
	dial := chaosdial.Attributing(fixture, revisions)
	prose := blobs.NewFixtureStore()
	scope := chaosdial.NotesScope(lookupOf(getenv))

	return &backend{
		revisions: revisions,
		chaos:     &chaosdial.Facet{Dial: dial, Scope: scope},
		tags:      notes.NewFixtureTagStore(),
		containers: &tree.Facet{
			Blobs: prose, Dial: dial, GC: blobs.NewFixtureGc(prose),
			Scope: func(tenant string) string { return chaosdial.TenantScope(tenant, lookupOf(getenv)) },
		},
		fixture: fixture,
		prose:   prose,
		closer:  func() {},
	}
}

// connect opens the database; a test replaces it.
var connect = openPool

func openPool(ctx context.Context, dsn string, src dbauth.SVIDSource) (pgdb.DB, func(), error) {
	pool, err := pgdb.Open(ctx, dsn, src)
	if err != nil {
		return pool, pool.Close, fmt.Errorf("pgdb.Open: %w", err)
	}

	return pool, pool.Close, nil
}

func pgBackend(ctx context.Context, cfg Config, src dbauth.SVIDSource) (*backend, error) {
	db, closer, err := connect(ctx, cfg.DatabaseURL, src)
	if err != nil {
		return nil, err
	}

	return pgFacets(db, closer, cfg), nil
}

// pgFacets is the facet stores over one database.
func pgFacets(database pgdb.DB, closer func(), cfg Config) *backend {
	revisions := notes.NewPgRevisionStore(database, time.Now)
	dial := chaosdial.Attributing(chaosdial.NewLive(chaosdial.Options{Lookup: lookupOf(cfg.Getenv)}), revisions)
	prose := blobs.NewStore(database)
	tags := notes.NewPgTagStore(database)

	return &backend{
		revisions: revisions,
		chaos:     &chaosdial.Facet{Dial: dial, Scope: chaosdial.NotesScope(lookupOf(cfg.Getenv))},
		tags:      tags,
		containers: &tree.Facet{
			Blobs: prose, Dial: dial, GC: blobs.NewGc(database),
			Scope: func(tenant string) string { return chaosdial.TenantScope(tenant, lookupOf(cfg.Getenv)) },
		},
		schemas: []func(context.Context) error{prose.EnsureSchema, revisions.EnsureSchema, tags.EnsureSchema},
		closer:  closer,
	}
}

// ensureSchemas bootstraps every pg-backed schema: the blobs, the revisions and
// the tags. Any failure refuses to serve.
func (b *backend) ensureSchemas(ctx context.Context) error {
	for _, ensure := range b.schemas {
		err := ensure(ctx)
		if err != nil {
			return fmt.Errorf("ensuring schema: %w", err)
		}
	}

	return nil
}
