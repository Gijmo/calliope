package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"git.notusmi.com/rob/calliope/internal/asserts"
	"git.notusmi.com/rob/calliope/internal/pgdb"
	"git.notusmi.com/rob/calliope/internal/verbs"
	"git.notusmi.com/rob/stellar-core-go/dbauth"
	"git.notusmi.com/rob/stellar-core-go/healthcheck"
	"git.notusmi.com/rob/stellar-core-go/mcpserve/rest"
	"git.notusmi.com/rob/stellar-core-go/observe"
	"git.notusmi.com/rob/stellar-core-go/star"
	"git.notusmi.com/rob/stellar-core-go/star/startest"
)

// fixtureEnv is the environment of a calliope that dials nothing: the fixture
// backend, no brokers, no eros.
func fixtureEnv() map[string]string {
	return map[string]string{testEnvBackend: fixture, testEnvBrokers: ""}
}

// serveStar serves calliope through star.Run over env and seams.
func serveStar(t *testing.T, env map[string]string, seams Seams) *startest.Star {
	t.Helper()
	wiring := &wired{}

	return startest.Run(t, spec(wiring, seams), append(options(wiring), star.WithEnv(env))...)
}

// TestOpenAPI holds the committed openapi.json to the document calliope serves
// at /openapi.json through star.Run's REST door, in its committed form
// (rest.Indent). A drift carries the served file between resttest's fences.
func TestOpenAPI(t *testing.T) {
	t.Parallel()
	status, body := serveStar(t, fixtureEnv(), Seams{}).Get(t, "/openapi.json")
	got, err := rest.Indent(body)
	if err != nil {
		t.Fatalf("served /openapi.json (%d) is not JSON: %v", status, err)
	}
	want, err := os.ReadFile(openAPI)
	asserts.NoErr(t, err)
	if status != http.StatusOK || !bytes.Equal(got, want) {
		same := 0
		for same < len(got) && same < len(want) && got[same] == want[same] {
			same++
		}
		var served any
		err = json.Unmarshal(got, &served)
		asserts.NoErr(t, err)
		issues := diff(committedDocument(), served, "openapi")
		t.Fatalf("served /openapi.json (%d, %d bytes) differs from the committed one (%d bytes) at byte %d: %q\n  %s",
			status, len(got), len(want), same, got[max(0, same-120):min(len(got), same+120)],
			strings.Join(issues[:min(len(issues), maxIssues)], "\n  "))
	}
}

// maxIssues bounds the differences a failed document comparison prints.
const maxIssues = 120

// calliope answers its probes on the door, /ready carries the focus job's row,
// there is no /mcp, and a signal drains it clean.
func TestServesProbesAndDrains(t *testing.T) {
	t.Parallel()
	served := serveStar(t, fixtureEnv(), Seams{})
	for _, path := range []string{"/live", "/ready", "/metrics"} {
		if status, body := served.Get(t, path); status != http.StatusOK {
			t.Errorf("%s = %d %s", path, status, body)
		}
	}
	if _, body := served.Get(t, "/ready"); !strings.Contains(string(body), "job:focus") {
		t.Errorf("/ready lacks the focus job: %s", body)
	}
	if status, _ := served.Get(t, "/mcp"); status != http.StatusNotFound {
		t.Errorf("/mcp = %d, want 404: calliope has no MCP face", status)
	}
	if code := served.Drain(); code != 0 {
		t.Errorf("drain exited %d, want 0", code)
	}
}

// TestAHumanWhoIsNotRobIsRefusedEveryVerb is calliope#287 through star.Run:
// the guard refuses a guest human on every verb and on the document, before
// any verb runs, and admits Rob.
func TestAHumanWhoIsNotRobIsRefusedEveryVerb(t *testing.T) {
	t.Parallel()
	served := serveStar(t, fixtureEnv(), Seams{})
	ask := func(method, path, who string) (int, string) {
		t.Helper()
		var body io.Reader
		if method != http.MethodGet {
			body = strings.NewReader(`{}`)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, served.URL+path, body)
		asserts.NoErr(t, err)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("X-Kairos-Sub", who)
		req.Header.Set("X-Kairos-Class", "human")
		resp, err := http.DefaultClient.Do(req)
		asserts.NoErr(t, err)
		defer func() { _ = resp.Body.Close() }()
		var refusal struct {
			Code string `json:"code"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&refusal)

		return resp.StatusCode, refusal.Code
	}
	const guest = "spiffe://notusmi.com/human/guest"
	names := verbs.All(surfaceDeps(func(string) string { return "" })).Names()
	for _, name := range names {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
			status, code := ask(method, "/v1/"+name, guest)
			if status != http.StatusForbidden || code != "personal_history_denied" {
				t.Errorf("%s /v1/%s as a guest = %d %q, want 403 personal_history_denied", method, name, status, code)
			}
		}
	}
	if status, code := ask(http.MethodGet, "/openapi.json", guest); status != http.StatusForbidden {
		t.Errorf("/openapi.json as a guest = %d %q, want 403", status, code)
	}
	const rob = "spiffe://notusmi.com/human/robfischer1"
	if status, code := ask(http.MethodGet, "/v1/list_tags", rob); status != http.StatusOK {
		t.Errorf("list_tags as Rob = %d %q, want 200", status, code)
	}
}

// TestTheSurfaceIsTheBootedSurface: before Boot (the surface word) calliope
// lists every verb a booted fixture serves, with the same classes.
func TestTheSurfaceIsTheBootedSurface(t *testing.T) {
	t.Parallel()
	getenv := func(string) string { return "" }
	surface := (&wired{}).verbs(&star.Env{Getenv: getenv})
	booted := &wired{deps: surfaceDeps(getenv), booted: true}
	served := booted.verbs(&star.Env{Getenv: getenv})
	if !slices.Equal(surface.Names(), served.Names()) {
		t.Errorf("surface %v, booted %v", surface.Names(), served.Names())
	}
	if len(served) != 23 {
		t.Errorf("a full star serves %d verbs, want 23", len(served))
	}
	for _, v := range served {
		if v.Class == "" {
			t.Errorf("%s declares no class", v.Name)
		}
	}
}

const (
	testEnvBackend = "CALLIOPE_MCP_BACKEND"
	testEnvBrokers = "KAFKA_BOOTSTRAP"
	testEnvDSN     = "DATABASE_URL"
)

var (
	errNoDatabase = errors.New("no database")
	errNoBroker   = errors.New("no broker")
	errDown       = errors.New("down")
)

// stubSeams reach database in place of Postgres and open producers that
// dial nothing.
func stubSeams(database pgdb.DB) Seams {
	return Seams{
		Connect: func(context.Context, string, dbauth.SVIDSource) (pgdb.Conn, func(), error) {
			if database == nil {
				return pgdb.Conn{}, nil, errNoDatabase
			}

			return pgdb.Conn{DB: database}, func() {}, nil
		},
		NewProducer: func(string, string) (producer, error) {
			p := &memoryProducer{}

			return producer{Producer: p, Close: p.Close}, nil
		},
	}
}

// pgEnv is the environment of the database backend over the stub seams.
func pgEnv(more map[string]string) map[string]string {
	env := map[string]string{testEnvBackend: "", testEnvDSN: "postgres://stub", testEnvBrokers: ""}
	maps.Copy(env, more)

	return env
}

func TestTheDatabaseBackendBootsServesAndDrains(t *testing.T) {
	t.Parallel()
	served := serveStar(t, pgEnv(map[string]string{"CALLIOPE_EROS_URL": "http://eros"}), stubSeams(fakeDB{}))
	if status, body := served.Get(t, "/v1/tag_seed_read"); status != http.StatusNotFound {
		t.Errorf("tag_seed_read with no seed = %d %s, want 404", status, body)
	}
	if code := served.Drain(); code != 0 {
		t.Errorf("drain exited %d, want 0", code)
	}
}

// bootCode is the exit code of a calliope whose Boot runs over env and seams.
func bootCode(t *testing.T, env map[string]string, seams Seams) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	wiring := &wired{}
	opts := append(options(wiring), star.WithEnv(env), star.WithEnv(map[string]string{
		healthcheck.EnvRESTDoor: "0", star.EnvOTel: "off", observe.PprofAddrEnv: "off",
	}), star.WithContext(ctx))

	return star.Main([]string{Star}, spec(wiring, seams), opts...)
}

func TestBootRefusesToServeWhenAStepFails(t *testing.T) {
	t.Parallel()
	noBroker := stubSeams(fakeDB{})
	noBroker.NewProducer = func(string, string) (producer, error) { return producer{}, errNoBroker }
	cases := []struct {
		name  string
		env   map[string]string
		seams Seams
	}{
		{"no dsn", map[string]string{testEnvBackend: "", testEnvDSN: ""}, stubSeams(fakeDB{})},
		{"connect", pgEnv(nil), stubSeams(nil)},
		{"schema", pgEnv(nil), stubSeams(fakeDB{err: errDown})},
		{"consciousness producer", pgEnv(map[string]string{testEnvBrokers: "broker:9092"}), noBroker},
		{"telemetry producer", pgEnv(map[string]string{"CALLIOPE_CONSCIOUSNESS_EMIT": "0"}), noBroker},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if code := bootCode(t, c.env, c.seams); code == 0 {
				t.Errorf("Boot over %s served; it must refuse", c.name)
			}
		})
	}
}

// TestTheDoorMarksTheVerbsThatWriteRobsNotes: the declared step-up rows ride
// restdoor.Opts to the document the door serves, which marks each of the six
// verbs x-rob-tier and the star x-personal-history.
func TestTheDoorMarksTheVerbsThatWriteRobsNotes(t *testing.T) {
	t.Parallel()
	served := serveStar(t, fixtureEnv(), Seams{})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, served.URL+"/openapi.json", http.NoBody)
	asserts.NoErr(t, err)
	req.Header.Set("X-Kairos-Sub", "spiffe://notusmi.com/human/robfischer1")
	req.Header.Set("X-Kairos-Class", "human")
	resp, err := http.DefaultClient.Do(req)
	asserts.NoErr(t, err)
	defer func() { _ = resp.Body.Close() }()
	var doc map[string]any
	asserts.NoErr(t, json.NewDecoder(resp.Body).Decode(&doc))
	if marked, _ := doc["x-personal-history"].(bool); !marked {
		t.Error("the document does not publish x-personal-history")
	}
	gated := map[string]bool{}
	paths, _ := doc["paths"].(map[string]any)
	for path, methods := range paths {
		operations, _ := methods.(map[string]any)
		for _, operation := range operations {
			fields, _ := operation.(map[string]any)
			if marked, _ := fields["x-rob-tier"].(bool); marked {
				gated[strings.TrimPrefix(path, "/v1/")] = true
			}
		}
	}
	for verb := range robTierRows() {
		if !gated[verb] {
			t.Errorf("%s carries no x-rob-tier mark", verb)
		}
	}
}
