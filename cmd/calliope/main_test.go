package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"git.notusmi.com/rob/calliope/internal/asserts"
	"git.notusmi.com/rob/calliope/internal/pgdb"

	"github.com/jackc/pgx/v5/pgconn"

	"git.notusmi.com/rob/stellar-core-go/mcpserve/rest"
)

func TestSubcommandRefusesAnUnknownWord(t *testing.T) {
	t.Parallel()
	if code, handled := subcommand([]string{"serve"}); !handled || code != 2 {
		t.Errorf("unknown word: %d %v, want 2 true", code, handled)
	}
	if _, handled := subcommand(nil); handled {
		t.Error("no word must boot the star")
	}
}

func TestHealthcheckAsksTheRESTDoor(t *testing.T) {
	t.Setenv(rest.EnvPlaintextPort, "")
	if code := healthcheck(); code != 1 {
		t.Errorf("no door named: %d, want 1", code)
	}
	port := freePort(t)
	t.Setenv(rest.EnvPlaintextPort, port)
	if code := healthcheck(); code != 1 {
		t.Errorf("a door nothing serves: %d, want 1", code)
	}
}

func TestReadycheckOfRefusesAConfigThatWillNotLoad(t *testing.T) {
	if code := readycheckOf(errNoDsn); code != 1 {
		t.Errorf("readycheckOf(err) = %d, want 1", code)
	}
	t.Setenv("DATABASE_URL", "")
	t.Setenv("CALLIOPE_MCP_BACKEND", "")
	if code := readycheck(); code != 1 {
		t.Errorf("readycheck with no DATABASE_URL = %d, want 1", code)
	}
}

func TestLoadConfig(t *testing.T) {
	t.Parallel()
	env := map[string]string{}
	get := func(k string) string { return env[k] }
	_, err := LoadConfig(get)
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Errorf("pg without a DSN: %v, want a DATABASE_URL refusal", err)
	}
	env["CALLIOPE_MCP_BACKEND"] = fixture
	env["KAFKA_BOOTSTRAP"] = " a:1, ,b:2 "
	cfg, err := LoadConfig(get)
	if err != nil || cfg.Backend != fixture || len(cfg.Brokers) != 2 || cfg.Brokers[1] != "b:2" {
		t.Errorf("fixture config = %+v, %v", cfg, err)
	}
	cfg, err = LoadConfig(nil)
	if cfg.Getenv == nil {
		t.Errorf("a nil getenv must read the process: %v", err)
	}
}

type fakeDB struct{ err error }

func (f fakeDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, f.err
}
func (f fakeDB) Query(context.Context, string, ...any) (pgdb.Rows, error) { return pgdb.Rows{}, f.err }
func (f fakeDB) QueryRow(context.Context, string, ...any) pgdb.Row        { return pgdb.Row{} }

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

func TestServeRunsTheFixtureStarUntilItsContextEnds(t *testing.T) {
	port := freePort(t)
	t.Setenv(rest.EnvPlaintextPort, port)
	t.Setenv("CALLIOPE_MCP_BACKEND", fixture)
	t.Setenv("KAFKA_BOOTSTRAP", "")
	t.Setenv("STELLAR_CALLS_SINK", "stdout")
	cfg, err := LoadConfig(nil)
	asserts.NoErr(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, slog.New(slog.DiscardHandler)) }()
	deadline := time.After(20 * time.Second)
	for ready := false; !ready; {
		select {
		case ended := <-done:
			t.Fatalf("serve ended before it was ready: %v", ended)
		case <-deadline:
			t.Fatal("serve never became ready")
		case <-time.After(50 * time.Millisecond):
			resp, getErr := httpGet(t, "http://127.0.0.1:"+port+"/ready")
			if getErr == nil {
				ready = resp.StatusCode == http.StatusOK
				_ = resp.Body.Close()
			}
		}
	}
	if code := healthcheck(); code != 0 {
		t.Errorf("healthcheck against a serving star = %d, want 0", code)
	}
	cancel()
	err = <-done
	if err != nil {
		t.Errorf("serve = %v, want nil", err)
	}
}

func TestProbesAnswerStartingUntilReady(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	notReady := readyOn()
	notReady.Set(false)
	probes(mux, notReady)
	rec := &recorder{header: http.Header{}}
	mux.ServeHTTP(rec, mustRequest(t, "/ready"))
	if rec.code != http.StatusServiceUnavailable {
		t.Errorf("/ready before ready = %d, want 503", rec.code)
	}
}

type recorder struct {
	header http.Header
	code   int
}

func (r *recorder) Header() http.Header         { return r.header }
func (r *recorder) Write(b []byte) (int, error) { return len(b), nil }
func (r *recorder) WriteHeader(code int)        { r.code = code }

func mustRequest(t *testing.T, path string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	asserts.NoErr(t, err)

	return req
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

var errNoDsn = errors.New("no dsn")

func httpGet(t *testing.T, url string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	asserts.NoErr(t, err)

	return http.DefaultClient.Do(req)
}
