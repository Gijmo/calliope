package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/twmb/franz-go/pkg/kgo"

	"git.notusmi.com/rob/calliope/internal/asserts"
	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/pgdb"
)

type memoryProducer struct{ closed bool }

func (*memoryProducer) Produce(context.Context, ...*kgo.Record) error { return nil }
func (p *memoryProducer) Close()                                      { p.closed = true }

type fakeDB struct{ err error }

func (f fakeDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, f.err
}
func (f fakeDB) Query(context.Context, string, ...any) (pgdb.Rows, error) { return pgdb.Rows{}, f.err }
func (f fakeDB) QueryRow(context.Context, string, ...any) pgdb.Row        { return pgdb.Row{} }

func TestLoadConfig(t *testing.T) {
	t.Parallel()
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	_, err := LoadConfig(get)
	if err == nil || !strings.Contains(err.Error(), testEnvDSN) {
		t.Errorf("pg without a DSN: %v, want a DATABASE_URL refusal", err)
	}
	env[testEnvBackend] = fixture
	cfg, err := LoadConfig(get)
	if err != nil || cfg.Backend != fixture {
		t.Errorf("fixture config = %+v, %v", cfg, err)
	}
	cfg, err = LoadConfig(nil)
	if cfg.Getenv == nil {
		t.Errorf("a nil getenv must read the process: %v", err)
	}
}

func TestPgBackendBootstrapsEverySchemaAndFailsLoudly(t *testing.T) {
	t.Parallel()
	cfg := Config{Getenv: func(string) string { return "" }}
	closed := false
	be := pgFacets(fakeDB{}, func() { closed = true }, cfg)
	err := be.ensureSchemas(context.Background())
	if err != nil {
		t.Fatalf("ensureSchemas: %v", err)
	}
	be.closer()
	if !closed {
		t.Error("the backend's closer did not run")
	}
	failing := pgFacets(fakeDB{err: errDown}, func() {}, cfg)
	err = failing.ensureSchemas(context.Background())
	if err == nil {
		t.Error("a schema that will not bootstrap must refuse to serve")
	}
	_, err = pgBackend(context.Background(), Config{}, nil)
	if err == nil {
		t.Error("pgBackend with no DSN must refuse")
	}
}

func TestNewProducerOpensNothingUntilAsked(t *testing.T) {
	t.Parallel()
	_, err := kafkaProducer("[bad", "calliope-test")
	if err == nil {
		t.Error("a bootstrap that is not an address must refuse")
	}
	p, err := kafkaProducer("127.0.0.1:1", "calliope-test")
	if err != nil {
		t.Fatalf("a client dials nothing until its first batch: %v", err)
	}
	p.Close()
}

func TestNonObjectBodyCheckPassesWhatItDoesNotJudge(t *testing.T) {
	t.Parallel()
	reached := 0
	handler := refuseNonObjectBody(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached++ }))
	nobody := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/x", nil)
	nobody.Body = nil
	handler.ServeHTTP(httptest.NewRecorder(), nobody)
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/x", nil))
	big := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/x", bytes.NewReader(make([]byte, maxBody+10)))
	handler.ServeHTTP(httptest.NewRecorder(), big)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/x", strings.NewReader(`[1]`)))
	if reached != 3 || rec.Code != http.StatusBadRequest {
		t.Errorf("reached %d, array body = %d", reached, rec.Code)
	}
}

func TestGateRefusesAnAssertionWhoseBodyCannotBeRead(t *testing.T) {
	t.Parallel()
	jti, err := notes.NewMemoryJtiStore(nil, 0)
	asserts.NoErr(t, err)
	gate := actGate{jti: jti, trustDomain: "notusmi.com"}
	handler := gate.wrap(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the verb ran") }))
	req := httptest.NewRequestWithContext(
		t.Context(),
		http.MethodPost,
		"/v1/create_note",
		bytes.NewReader(make([]byte, maxBody+10)),
	)
	for k, v := range map[string]string{
		"X-Kairos-Assertion-Act": "calliope_create_note", "X-Kairos-Assertion-Jti": "j",
		"X-Kairos-Assertion-Args-Sha256": "d", "X-Kairos-Assertion-Azp": "spiffe://notusmi.com/human/rob",
	} {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("an oversize assertion body = %d, want 413", rec.Code)
	}
}

func TestPgFacetsReadTheTenantScopesFromTheEnvironment(t *testing.T) {
	t.Parallel()
	backend := pgFacets(fakeDB{}, func() {}, Config{Getenv: func(k string) string {
		if k == "CALLIOPE_DOCUMENTS_SCOPE" {
			return "docs"
		}

		return ""
	}})
	if got := backend.containers.Scope("documents"); got != "docs" {
		t.Errorf("documents scope = %q", got)
	}
}

func TestOpenPoolNamesAnUnparsableDSNAndOpensAReachableDatabase(t *testing.T) {
	t.Parallel()
	_, _, err := openPool(t.Context(), "postgres://[bad", nil)
	if err == nil || !strings.Contains(err.Error(), "pgdb.Open") {
		t.Fatalf("err = %v", err)
	}
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		return
	}
	db, closeDB, err := openPool(t.Context(), url, nil)
	asserts.NoErr(t, err)
	defer closeDB()
	if db.DB == nil {
		t.Fatal("a reachable database answered no pool")
	}
}
