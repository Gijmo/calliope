package desktop

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"git.notusmi.com/rob/calliope/internal/pgdb"
)

// helperEnv makes the test binary stand in for initdb, postgres or chaosstore:
// the payload's executables are shell scripts that exec it with this set.
const helperEnv = "DESKTOP_TEST_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) != "" {
		os.Exit(runHelper(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// runHelper is the stand-in process. Which program it plays is told by its
// arguments, as the real ones are.
func runHelper(args []string) int {
	value := func(flag string) string {
		for i, a := range args {
			if a == flag && i+1 < len(args) {
				return args[i+1]
			}
		}
		return ""
	}
	switch {
	case value("-U") != "":
		if code, err := strconv.Atoi(os.Getenv("DESKTOP_TEST_INITDB_EXIT")); err == nil && code != 0 {
			return code
		}
		if ms, err := strconv.Atoi(os.Getenv("DESKTOP_TEST_INITDB_SLEEP_MS")); err == nil {
			time.Sleep(time.Duration(ms) * time.Millisecond)
		}
		dir := value("-D")
		if os.MkdirAll(dir, 0o755) != nil || os.WriteFile(filepath.Join(dir, "PG_VERSION"), []byte("17\n"), 0o644) != nil {
			return 1
		}
		return 0
	case value("-D") != "":
		_ = os.WriteFile(filepath.Join(value("-D"), "helper.pid"), []byte(strconv.Itoa(os.Getpid())), 0o644)
		time.Sleep(time.Hour)
		return 0
	default:
		if os.Getenv(helperEnv) == "idle" {
			time.Sleep(time.Hour)
			return 0
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/openapi.json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) })
		srv := &http.Server{Addr: "127.0.0.1:" + os.Getenv("STELLAR_REST_PLAINTEXT_PORT"), Handler: mux, ReadHeaderTimeout: time.Second}
		_ = srv.ListenAndServe()
		return 1
	}
}

// payloadOf lays out a payload whose executables are the test binary, the
// chaosstore playing mode.
func payloadOf(t *testing.T, mode string) (base string, payload Payload) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the payload stand-ins are shell scripts")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base = t.TempDir()
	bin := filepath.Join(base, "pg", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := func(path, as string) {
		body := "#!/bin/sh\n" + helperEnv + "=" + as + " exec '" + self + "' \"$@\"\n"
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script(filepath.Join(bin, "initdb"), "1")
	script(filepath.Join(bin, "postgres"), "1")
	script(filepath.Join(base, "chaosstore"), mode)
	return base, Payload{PGBin: bin, Chaosstore: filepath.Join(base, "chaosstore")}
}

func fakeConnect(pool *fakePool) func(context.Context, string) (pgdb.DB, func(), error) {
	return func(context.Context, string) (pgdb.DB, func(), error) { return pool, func() {}, nil }
}

func fastBoot(pool *fakePool) Boot {
	return Boot{Attempts: 100, Interval: time.Millisecond, Connect: fakeConnect(pool)}
}

func lookupOf(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := env[k]; return v, ok }
}

func TestResolvePayloadFindsTheLayoutBesideTheExecutableOrWhereTheEnvironmentSays(t *testing.T) {
	base, want := payloadOf(t, "1")
	if got := ResolvePayload(lookupOf(map[string]string{EnvPayloadDir: base}), ""); got == nil || *got != want {
		t.Fatalf("env payload = %+v, want %+v", got, want)
	}
	exeDir := t.TempDir()
	if err := os.Rename(base, filepath.Join(exeDir, "babychaos")); err != nil {
		t.Fatal(err)
	}
	if got := ResolvePayload(lookupOf(nil), exeDir); got == nil || !strings.HasPrefix(got.PGBin, exeDir) {
		t.Fatalf("beside-exe payload = %+v", got)
	}
}

func TestResolvePayloadIsNilWithoutTheLayout(t *testing.T) {
	empty := t.TempDir()
	if ResolvePayload(lookupOf(map[string]string{EnvPayloadDir: empty}), "") != nil {
		t.Fatal("an empty directory resolved")
	}
	if ResolvePayload(lookupOf(nil), "") != nil {
		t.Fatal("nothing named resolved")
	}
	if ResolvePayload(lookupOf(map[string]string{EnvPayloadDir: ""}), "") != nil {
		t.Fatal("an empty override with no executable directory resolved")
	}
	base, _ := payloadOf(t, "1")
	if err := os.Remove(filepath.Join(base, "chaosstore")); err != nil {
		t.Fatal(err)
	}
	if ResolvePayload(lookupOf(map[string]string{EnvPayloadDir: base}), "") != nil {
		t.Fatal("a payload with no chaosstore resolved")
	}
}

// fakeInitdb is a stand-in initdb: -D <dir> arrives as $2; PG_VERSION at once.
func fakeInitdb(t *testing.T, dir, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the initdb stand-in is a shell script")
	}
	path := filepath.Join(dir, "initdb")
	script := "#!/bin/sh\nmkdir -p \"$2\"\necho 17 > \"$2/PG_VERSION\"\n" + body + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestInitClusterShowsNoPGVersionAtTheRealPathUntilInitdbFinishes(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "pgdata")
	initdb := fakeInitdb(t, dir, "sleep 0.4")
	done := make(chan error, 1)
	go func() { done <- InitCluster(bg, initdb, dataDir) }()
	time.Sleep(200 * time.Millisecond)
	if exists(filepath.Join(dataDir, "PG_VERSION")) {
		t.Fatal("PG_VERSION showed at the real path mid-build")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(dataDir, "PG_VERSION")) || exists(dataDir+".init") {
		t.Fatal("the build was not renamed into place")
	}
}

func TestInitClusterLeavesNothingARetryWouldReadAsFinishedWhenInitdbFails(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "pgdata")
	err := InitCluster(bg, fakeInitdb(t, dir, "exit 3"), dataDir)
	if err == nil || !strings.Contains(err.Error(), "initdb failed (3)") {
		t.Fatalf("err = %v", err)
	}
	if exists(dataDir) || exists(dataDir+".init") {
		t.Fatal("a failed build left a directory behind")
	}
}

func TestInitClusterClearsABuildAKilledRunLeftBehind(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "pgdata")
	if err := os.MkdirAll(dataDir+".init", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir+".init", "stale"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := InitCluster(bg, fakeInitdb(t, dir, ":"), dataDir); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(dataDir, "stale")) || !exists(filepath.Join(dataDir, "PG_VERSION")) {
		t.Fatal("the stale build survived")
	}
}

func TestInitClusterNamesAnInitdbThatCannotRun(t *testing.T) {
	err := InitCluster(bg, filepath.Join(t.TempDir(), "no-such-initdb"), filepath.Join(t.TempDir(), "pgdata"))
	if err == nil || !strings.Contains(err.Error(), "babychaos: initdb: ") {
		t.Fatalf("err = %v", err)
	}
}

func TestStartBootsTheEngineAndStopsItInReverseOrder(t *testing.T) {
	_, payload := payloadOf(t, "1")
	root := t.TempDir()
	pool := &fakePool{fail: map[string]error{"pg_database": pgx.ErrNoRows}}
	engine, err := fastBoot(pool).Start(bg, payload, root, func(what string) { t.Errorf("%s died unexpectedly", what) })
	if err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(root, ".grace", "babychaos", "pgdata", "PG_VERSION")) {
		t.Fatal("initdb did not run on a first boot")
	}
	if engine.PGPort == 0 || engine.ChaosPort == 0 || engine.PGPort == engine.ChaosPort {
		t.Fatalf("ports = %d, %d", engine.PGPort, engine.ChaosPort)
	}
	if want := "postgresql://grace@127.0.0.1:" + strconv.Itoa(engine.PGPort) + "/calliope"; engine.DatabaseURL != want {
		t.Fatalf("database url = %s", engine.DatabaseURL)
	}
	if want := "http://127.0.0.1:" + strconv.Itoa(engine.ChaosPort); engine.ChaosURL != want {
		t.Fatalf("chaos url = %s", engine.ChaosURL)
	}
	if n := len(pool.statements("CREATE DATABASE")); n != 2 {
		t.Fatalf("created %d databases", n)
	}
	engine.Stop()
	engine.Stop()
}

func TestASecondBootReusesTheDataDirectoryAndCreatesNoDatabase(t *testing.T) {
	_, payload := payloadOf(t, "1")
	root := t.TempDir()
	home := filepath.Join(root, ".grace", "babychaos", "pgdata")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "PG_VERSION"), []byte("17"), 0o644); err != nil {
		t.Fatal(err)
	}
	pool := &fakePool{}
	t.Setenv("DESKTOP_TEST_INITDB_EXIT", "9")
	engine, err := fastBoot(pool).Start(bg, payload, root, func(string) {})
	if err != nil {
		t.Fatalf("a second boot ran initdb: %v", err)
	}
	defer engine.Stop()
	if len(pool.statements("CREATE DATABASE")) != 0 {
		t.Fatal("a database that exists was created")
	}
}

func TestAChaosstoreThatNeverServesFailsTheBootAndStopsEverything(t *testing.T) {
	_, payload := payloadOf(t, "idle")
	boot := Boot{Attempts: 5, Interval: time.Millisecond, Connect: fakeConnect(&fakePool{})}
	_, err := boot.Start(bg, payload, t.TempDir(), func(string) { t.Error("a child died unexpectedly") })
	if err == nil || err.Error() != "babychaos: chaosstore never became ready" {
		t.Fatalf("err = %v", err)
	}
}

func TestAPostgresThatNeverAnswersFailsTheBoot(t *testing.T) {
	_, payload := payloadOf(t, "1")
	refuse := func(context.Context, string) (pgdb.DB, func(), error) { return nil, nil, errors.New("refused") }
	boot := Boot{Attempts: 3, Interval: time.Millisecond, Connect: refuse}
	_, err := boot.Start(bg, payload, t.TempDir(), func(string) {})
	if err == nil || err.Error() != "babychaos: postgres never became ready" {
		t.Fatalf("err = %v", err)
	}
}

func TestACancelledBootFails(t *testing.T) {
	_, payload := payloadOf(t, "1")
	ctx, cancel := context.WithCancel(bg)
	cancel()
	_, err := Boot{Attempts: 3, Interval: time.Millisecond, Connect: fakeConnect(&fakePool{})}.Start(ctx, payload, t.TempDir(), func(string) {})
	if err == nil {
		t.Fatal("a cancelled boot succeeded")
	}
}

func TestABootFailsNamingWhatCouldNotStart(t *testing.T) {
	_, payload := payloadOf(t, "1")
	payload.Chaosstore = filepath.Join(t.TempDir(), "gone")
	_, err := fastBoot(&fakePool{}).Start(bg, payload, t.TempDir(), func(string) {})
	if err == nil || !strings.Contains(err.Error(), "babychaos: start chaosstore") {
		t.Fatalf("err = %v", err)
	}
	_, payload = payloadOf(t, "1")
	payload.PGBin = filepath.Join(t.TempDir(), "nobin")
	_, err = fastBoot(&fakePool{}).Start(bg, payload, t.TempDir(), func(string) {})
	if err == nil {
		t.Fatal("a payload with no initdb booted")
	}
	t.Setenv("DESKTOP_TEST_INITDB_EXIT", "3")
	_, payload = payloadOf(t, "1")
	if _, err = fastBoot(&fakePool{}).Start(bg, payload, t.TempDir(), func(string) {}); err == nil || !strings.Contains(err.Error(), "initdb failed (3)") {
		t.Fatalf("err = %v", err)
	}
}

func TestADatabaseThatCannotBeEnsuredFailsTheBoot(t *testing.T) {
	boot := fastBoot(nil)
	for name, pool := range map[string]*fakePool{
		"lookup": {fail: map[string]error{"pg_database": errors.New("lookup refused")}},
		"create": {fail: map[string]error{"pg_database": pgx.ErrNoRows, "CREATE DATABASE": errors.New("create refused")}},
	} {
		boot.Connect = fakeConnect(pool)
		if err := boot.ensureDatabases(bg, "postgresql://x", "calliope"); err == nil {
			t.Errorf("%s: a database that could not be ensured passed", name)
		}
	}
	boot.Connect = func(context.Context, string) (pgdb.DB, func(), error) { return nil, nil, errors.New("down") }
	if err := boot.ensureDatabases(bg, "postgresql://x", "calliope"); err == nil {
		t.Error("an unreachable admin connection passed")
	}
}

func TestTheDefaultConnectionFailsFastOnABadURL(t *testing.T) {
	if _, _, err := (Boot{}).connect(bg, "postgresql://grace@127.0.0.1:1/postgres?connect_timeout=1"); err == nil {
		t.Fatal("connected to nothing")
	}
}

func TestBootDefaultsToTheDocumentedPollBudget(t *testing.T) {
	b := Boot{}
	if b.attempts() != pollAttempts || b.interval() != pollInterval {
		t.Fatalf("defaults = %d, %v", b.attempts(), b.interval())
	}
}

func TestTheChaosProbeNeedsAnOKOpenAPIDocument(t *testing.T) {
	status := http.StatusOK
	var mu sync.Mutex
	srv := newLoopback(t, func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.WriteHeader(status)
	})
	if err := probeChaos(srv)(bg); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	status = http.StatusServiceUnavailable
	mu.Unlock()
	if err := probeChaos(srv)(bg); err == nil {
		t.Fatal("a 503 passed the probe")
	}
	if err := probeChaos("http://127.0.0.1:1")(bg); err == nil {
		t.Fatal("a closed port passed the probe")
	}
	if err := probeChaos("http://[::bad")(bg); err == nil {
		t.Fatal("a malformed URL passed the probe")
	}
}
