package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/twmb/franz-go/pkg/kgo"

	"git.notusmi.com/rob/calliope/internal/notes"
	"git.notusmi.com/rob/calliope/internal/pgdb"
	"git.notusmi.com/rob/calliope/internal/verbs"
	"git.notusmi.com/rob/stellar-core-go/dbauth"
	"git.notusmi.com/rob/stellar-core-go/mcpserve/rest"
	"git.notusmi.com/rob/stellar-core-go/telemetry"
)

func quiet() *slog.Logger { return slog.New(slog.DiscardHandler) }

func TestMainExitsWithTheCodeExecuteReturns(t *testing.T) {
	t.Parallel()
	code, _ := runBin(t, buildBin(t), nil, "serve")
	if code != exitUsage {
		t.Errorf("main exited %d, want %d", code, exitUsage)
	}
}

func TestSubcommandsRunTheirChecks(t *testing.T) {
	t.Setenv(rest.EnvPlaintextPort, "")
	if code, handled := subcommand([]string{"healthcheck"}); !handled || code != 1 {
		t.Errorf("healthcheck = %d %v", code, handled)
	}
	t.Setenv("CALLIOPE_MCP_BACKEND", fixture)
	if code, handled := subcommand([]string{"readycheck"}); !handled || code == 0 {
		t.Errorf("readycheck with no door = %d %v", code, handled)
	}
}

func TestHealthcheckRefusesADoorThatAnswersNotOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	asserts.NoErr(t, err)
	t.Setenv(rest.EnvPlaintextPort, port)
	if code := healthcheck(); code != 1 {
		t.Errorf("healthcheck = %d, want 1", code)
	}
}

func TestExecuteServesUntilSIGTERMAndReportsAConfigFailure(t *testing.T) {
	t.Setenv("CALLIOPE_MCP_BACKEND", "")
	t.Setenv("DATABASE_URL", "")
	if code := execute(nil); code != 1 {
		t.Errorf("execute with no DSN = %d, want 1", code)
	}
	port := freePort(t)
	t.Setenv(rest.EnvPlaintextPort, port)
	t.Setenv("CALLIOPE_MCP_BACKEND", fixture)
	t.Setenv("STELLAR_CALLS_SINK", "stdout")
	done := make(chan int, 1)
	go func() { done <- execute(nil) }()
	awaitReady(t, port, done)
	err := syscall.Kill(os.Getpid(), syscall.SIGTERM)
	asserts.NoErr(t, err)
	if code := <-done; code != 0 {
		t.Errorf("execute = %d, want 0", code)
	}
}

func awaitReady(t *testing.T, port string, done <-chan int) {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case code := <-done:
			t.Fatalf("the star ended before it was ready: %d", code)
		case <-deadline:
			t.Fatal("the star never became ready")
		case <-time.After(50 * time.Millisecond):
			resp, err := httpGet(t, "http://127.0.0.1:"+port+"/ready")
			if err != nil {
				continue
			}
			ok := resp.StatusCode == http.StatusOK
			_ = resp.Body.Close()
			if ok {
				return
			}
		}
	}
}

func memoryOpened() producer {
	p := &memoryProducer{}

	return producer{Producer: p, Close: p.Close}
}

type memoryProducer struct{ closed bool }

func (*memoryProducer) Produce(context.Context, ...*kgo.Record) error { return nil }
func (p *memoryProducer) Close()                                      { p.closed = true }

func stubSeams(database pgdb.DB) Seams {
	return Seams{
		Connect: func(context.Context, string, dbauth.SVIDSource) (pgdb.Conn, func(), error) {
			if database == nil {
				return pgdb.Conn{}, nil, errNoDatabase
			}

			return pgdb.Conn{DB: database}, func() {}, nil
		},
		NewProducer: func(string, string) (producer, error) { return memoryOpened(), nil },
		StartTelemetry: func(context.Context, telemetry.Config, time.Duration) telemetry.Shutdown {
			return func(context.Context) error { return errLate }
		},
	}
}

func bootConfig(t *testing.T, database pgdb.DB, env map[string]string) Config {
	t.Helper()
	env["CALLIOPE_MCP_BACKEND"] = ""
	env["DATABASE_URL"] = "postgres://stub"
	env["STELLAR_CALLS_SINK"] = "stdout"
	cfg, err := LoadConfig(func(k string) string { return env[k] })
	asserts.NoErr(t, err)
	cfg.Seams = stubSeams(database)

	return cfg
}

func TestServeOnTheDatabaseBackendBootsAndStops(t *testing.T) {
	t.Parallel()
	port := freePort(t)
	cfg := bootConfig(t, fakeDB{}, map[string]string{
		rest.EnvPlaintextPort: port, "KAFKA_BOOTSTRAP": "broker:9092", "CALLIOPE_EROS_URL": "http://eros",
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, quiet()) }()
	awaitReady(t, port, make(chan int))
	cancel()
	err := <-done
	if err != nil {
		t.Errorf("serve = %v", err)
	}
}

func TestServeRefusesToStartWhenABootStepFails(t *testing.T) {
	t.Parallel()
	t.Run("connect", func(t *testing.T) {
		t.Parallel()
		err := serve(context.Background(), bootConfig(t, nil, map[string]string{}), quiet())
		if err == nil {
			t.Error("a database that will not open must refuse")
		}
	})
	t.Run("schema", func(t *testing.T) {
		t.Parallel()
		err := serve(context.Background(), bootConfig(t, fakeDB{err: errDown}, map[string]string{}), quiet())
		if err == nil {
			t.Error("a schema that will not bootstrap must refuse")
		}
	})
	t.Run("producer", func(t *testing.T) {
		t.Parallel()
		cfg := bootConfig(t, fakeDB{}, map[string]string{"KAFKA_BOOTSTRAP": "broker:9092"})
		cfg.Seams.NewProducer = func(string, string) (producer, error) { return producer{}, errNoBroker }
		err := serve(context.Background(), cfg, quiet())
		if err == nil {
			t.Error("a consciousness producer that will not open must refuse")
		}
		cfg = bootConfig(t, fakeDB{}, map[string]string{"CALLIOPE_CONSCIOUSNESS_EMIT": "0"})
		cfg.Seams.NewProducer = func(string, string) (producer, error) { return producer{}, errNoBroker }
		err = serve(context.Background(), cfg, quiet())
		if err == nil {
			t.Error("a telemetry producer that will not open must refuse")
		}
	})
	t.Run("door", func(t *testing.T) {
		t.Parallel()
		cfg := bootConfig(t, fakeDB{}, map[string]string{rest.EnvPlaintextPort: ""})
		err := serve(context.Background(), cfg, quiet())
		if err == nil {
			t.Error("a door with no port must refuse")
		}
	})
}

func TestMountDoorRefusesWhatCannotBeServed(t *testing.T) {
	backend := fixtureBackend(func(string) string { return "" })
	server := verbs.NewServer("t", verbs.Deps{Chaos: backend.chaos})
	noEnv := func(string) string { return "" }
	err := mountDoor(context.Background(), http.NewServeMux(), server, nil, nil, noEnv, nil, nil)
	if err == nil {
		t.Error("a door with no registry must refuse")
	}
	t.Setenv(rest.EnvPlaintextPort, "")
	getenv := func(string) string { return "" }
	err = mountDoor(
		context.Background(),
		http.NewServeMux(),
		verbs.NewServer("t", verbs.Deps{Chaos: backend.chaos}),
		prometheus.NewRegistry(),
		nil,
		getenv,
		nil,
		nil,
	)
	if err == nil {
		t.Error("a door with no port must refuse")
	}
	port := freePort(t)
	ctx := t.Context()
	open := func(name string) string {
		if name == rest.EnvPlaintextPort {
			return port
		}

		return ""
	}
	err = mountDoor(
		ctx,
		http.NewServeMux(),
		verbs.NewServer("t", verbs.Deps{Chaos: backend.chaos}),
		prometheus.NewRegistry(),
		nil,
		open,
		nil,
		nil,
	)
	if err != nil {
		t.Errorf("an ungated door = %v", err)
	}
}

func TestRefusalWriterAnswersTheStatusItsCodeCarries(t *testing.T) {
	t.Parallel()
	bare := statusOfRefusal(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", rest.ResultEnvelopeType)
		w.WriteHeader(http.StatusUnprocessableEntity)
	}))
	rec := httptest.NewRecorder()
	bare.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/x", nil))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("a refusal with no body = %d, want 422", rec.Code)
	}
	if (&refusalWriter{ResponseWriter: rec}).Unwrap() != rec {
		t.Error("Unwrap must reach the writer it wraps")
	}
	coded := statusOfRefusal(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", rest.ResultEnvelopeType)
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"text":"t","structuredContent":{"code":"not_found"},"isError":true}`)
	}))
	rec = httptest.NewRecorder()
	coded.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/x", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("a not_found refusal = %d, want 404", rec.Code)
	}
}

func TestUnvariedDropsTheVaryHeader(t *testing.T) {
	t.Parallel()
	handler := unvaried(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Vary", "Accept")
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if rec.Header().Get("Vary") != "" {
		t.Error("Vary survived WriteHeader")
	}
	handler = unvaried(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Vary", "Accept")
		_, _ = io.WriteString(w, "x")
	}))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	if rec.Header().Get("Vary") != "" {
		t.Error("Vary survived Write")
	}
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

var errNoDatabase = errors.New("no database")

var errLate = errors.New("late")

var errDown = errors.New("down")

var errNoBroker = errors.New("no broker")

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
