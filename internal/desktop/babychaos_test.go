//go:build !windows

package desktop

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"github.com/fsnotify/fsnotify"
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
func helperFlag(args []string, flag string) string {
	for i, a := range args {
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}

	return ""
}

func helperInitdb(dir string) int {
	code, err := strconv.Atoi(os.Getenv("DESKTOP_TEST_INITDB_EXIT"))
	if err == nil && code != 0 {
		return code
	}
	ms, err := strconv.Atoi(os.Getenv("DESKTOP_TEST_INITDB_SLEEP_MS"))
	if err == nil {
		time.Sleep(time.Duration(ms) * time.Millisecond)
	}
	if os.MkdirAll(dir, 0o755) != nil || os.WriteFile(filepath.Join(dir, "PG_VERSION"), []byte("17\n"), 0o644) != nil {
		return 1
	}

	return 0
}

func helperChaos() int {
	if os.Getenv(helperEnv) == "idle" {
		time.Sleep(time.Hour)

		return 0
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/openapi.json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) })
	srv := &http.Server{
		Addr:              "127.0.0.1:" + os.Getenv("STELLAR_REST_PLAINTEXT_PORT"),
		Handler:           mux,
		ReadHeaderTimeout: time.Second,
	}
	_ = srv.ListenAndServe()

	return 1
}

func runHelper(args []string) int {
	if os.Getenv("DESKTOP_TEST_IGNORE_TERM") != "" {
		signal.Ignore(syscall.SIGTERM)
	}
	switch {
	case helperFlag(args, "-U") != "":
		return helperInitdb(helperFlag(args, "-D"))
	case helperFlag(args, "-D") != "":
		_ = os.WriteFile(filepath.Join(helperFlag(args, "-D"), "helper.pid"), []byte(strconv.Itoa(os.Getpid())), 0o644)
		time.Sleep(time.Hour)

		return 0
	default:
		return helperChaos()
	}
}

// payloadOf lays out a payload whose executables are the test binary, the
// chaosstore playing mode.
func payloadOf(t *testing.T, mode string) (string, Payload) {
	t.Helper()
	self, err := os.Executable()
	asserts.NoErr(t, err)
	base := t.TempDir()
	bin := filepath.Join(base, "pg", "bin")
	err = os.MkdirAll(bin, 0o755)
	asserts.NoErr(t, err)
	script := func(path, as string) {
		body := "#!/bin/sh\n" + helperEnv + "=" + as + " exec '" + self + "' \"$@\"\n"
		err := os.WriteFile(path, []byte(body), 0o755)
		asserts.NoErr(t, err)
	}
	script(filepath.Join(bin, "initdb"), "1")
	script(filepath.Join(bin, "postgres"), "1")
	script(filepath.Join(base, "chaosstore"), mode)

	return base, Payload{PGBin: bin, Chaosstore: filepath.Join(base, "chaosstore")}
}

func fakeConnect(pool *fakePool) func(context.Context, string) (pgdb.Conn, func(), error) {
	return func(context.Context, string) (pgdb.Conn, func(), error) { return pgdb.Conn{DB: pool}, func() {}, nil }
}

func fastBoot(pool *fakePool) Boot {
	return Boot{Attempts: 100, Interval: time.Millisecond, Connect: fakeConnect(pool)}
}

func lookupOf(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := env[k]

		return v, ok
	}
}

func TestResolvePayloadFindsTheLayoutBesideTheExecutableOrWhereTheEnvironmentSays(t *testing.T) {
	t.Parallel()
	base, want := payloadOf(t, "1")
	if got := ResolvePayload(lookupOf(map[string]string{EnvPayloadDir: base}), ""); got == nil || *got != want {
		t.Fatalf("env payload = %+v, want %+v", got, want)
	}
	exeDir := t.TempDir()
	err := os.Rename(base, filepath.Join(exeDir, "babychaos"))
	asserts.NoErr(t, err)
	if got := ResolvePayload(lookupOf(nil), exeDir); got == nil || !strings.HasPrefix(got.PGBin, exeDir) {
		t.Fatalf("beside-exe payload = %+v", got)
	}
}

func TestResolvePayloadIsNilWithoutTheLayout(t *testing.T) {
	t.Parallel()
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
	err := os.Remove(filepath.Join(base, "chaosstore"))
	asserts.NoErr(t, err)
	if ResolvePayload(lookupOf(map[string]string{EnvPayloadDir: base}), "") != nil {
		t.Fatal("a payload with no chaosstore resolved")
	}
}

// fakeInitdb is a stand-in initdb: -D <dir> arrives as $2; PG_VERSION at once.
func fakeInitdb(t *testing.T, dir, body string) string {
	t.Helper()
	path := filepath.Join(dir, "initdb")
	script := "#!/bin/sh\nmkdir -p \"$2\"\necho 17 > \"$2/PG_VERSION\"\n" + body + "\n"
	err := os.WriteFile(path, []byte(script), 0o755)
	asserts.NoErr(t, err)

	return path
}

func exists(path string) bool {
	_, err := os.Stat(path)

	return err == nil
}

func TestInitClusterShowsNoPGVersionAtTheRealPathUntilInitdbFinishes(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "pgdata")
	initdb := fakeInitdb(t, dir, "sleep 0.4")
	done := make(chan error, 1)
	go func() { done <- InitCluster(bg(), initdb, dataDir) }()
	time.Sleep(200 * time.Millisecond)
	if exists(filepath.Join(dataDir, "PG_VERSION")) {
		t.Fatal("PG_VERSION showed at the real path mid-build")
	}
	err := <-done
	asserts.NoErr(t, err)
	if !exists(filepath.Join(dataDir, "PG_VERSION")) || exists(dataDir+".init") {
		t.Fatal("the build was not renamed into place")
	}
}

func TestInitClusterLeavesNothingARetryWouldReadAsFinishedWhenInitdbFails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "pgdata")
	err := InitCluster(bg(), fakeInitdb(t, dir, "exit 3"), dataDir)
	if err == nil || !strings.Contains(err.Error(), "initdb failed (3)") {
		t.Fatalf("err = %v", err)
	}
	if exists(dataDir) || exists(dataDir+".init") {
		t.Fatal("a failed build left a directory behind")
	}
}

func TestInitClusterClearsABuildAKilledRunLeftBehind(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "pgdata")
	err := os.MkdirAll(dataDir+".init", 0o755)
	asserts.NoErr(t, err)
	err = os.WriteFile(filepath.Join(dataDir+".init", "stale"), []byte("x"), 0o644)
	asserts.NoErr(t, err)
	err = InitCluster(bg(), fakeInitdb(t, dir, ":"), dataDir)
	asserts.NoErr(t, err)
	if exists(filepath.Join(dataDir, "stale")) || !exists(filepath.Join(dataDir, "PG_VERSION")) {
		t.Fatal("the stale build survived")
	}
}

func TestInitClusterNamesAnInitdbThatCannotRun(t *testing.T) {
	t.Parallel()
	err := InitCluster(bg(), filepath.Join(t.TempDir(), "no-such-initdb"), filepath.Join(t.TempDir(), "pgdata"))
	if err == nil || !strings.Contains(err.Error(), "babychaos: initdb: ") {
		t.Fatalf("err = %v", err)
	}
}

func TestStartBootsTheEngineAndStopsItInReverseOrder(t *testing.T) {
	t.Parallel()
	_, payload := payloadOf(t, "1")
	root := t.TempDir()
	pool := &fakePool{fail: map[string]error{testPgDatabase: pgx.ErrNoRows}}
	engine, err := fastBoot(pool).Start(bg(), payload, root, func(what string) { t.Errorf("%s died unexpectedly", what) })
	asserts.NoErr(t, err)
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
	err := os.MkdirAll(home, 0o755)
	asserts.NoErr(t, err)
	err = os.WriteFile(filepath.Join(home, "PG_VERSION"), []byte("17"), 0o644)
	asserts.NoErr(t, err)
	pool := &fakePool{}
	t.Setenv("DESKTOP_TEST_INITDB_EXIT", "9")
	engine, err := fastBoot(pool).Start(bg(), payload, root, func(string) {})
	if err != nil {
		t.Fatalf("a second boot ran initdb: %v", err)
	}
	defer engine.Stop()
	if len(pool.statements("CREATE DATABASE")) != 0 {
		t.Fatal("a database that exists was created")
	}
}

func TestAChaosstoreThatNeverServesFailsTheBootAndStopsEverything(t *testing.T) {
	t.Parallel()
	_, payload := payloadOf(t, "idle")
	boot := Boot{Attempts: 5, Interval: time.Millisecond, Connect: fakeConnect(&fakePool{})}
	_, err := boot.Start(bg(), payload, t.TempDir(), func(string) { t.Error("a child died unexpectedly") })
	if err == nil || err.Error() != "babychaos: chaosstore never became ready" {
		t.Fatalf("err = %v", err)
	}
}

func TestAPostgresThatNeverAnswersFailsTheBoot(t *testing.T) {
	t.Parallel()
	_, payload := payloadOf(t, "1")
	refuse := func(context.Context, string) (pgdb.Conn, func(), error) { return pgdb.Conn{}, nil, errRefused }
	boot := Boot{Attempts: 3, Interval: time.Millisecond, Connect: refuse}
	_, err := boot.Start(bg(), payload, t.TempDir(), func(string) {})
	if err == nil || err.Error() != "babychaos: postgres never became ready" {
		t.Fatalf("err = %v", err)
	}
}

func TestACancelledBootFails(t *testing.T) {
	t.Parallel()
	_, payload := payloadOf(t, "1")
	root := t.TempDir()
	cluster := filepath.Join(root, ".grace", "babychaos", "pgdata")
	err := os.MkdirAll(cluster, 0o755)
	asserts.NoErr(t, err)
	err = os.WriteFile(filepath.Join(cluster, "PG_VERSION"), []byte("17"), 0o644)
	asserts.NoErr(t, err)
	ctx, cancel := context.WithCancel(bg())
	cancel()
	_, err = Boot{Attempts: 3, Interval: time.Millisecond, Connect: fakeConnect(&fakePool{})}.Start(
		ctx,
		payload,
		root,
		func(string) {},
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestABootFailsNamingWhatCouldNotStart(t *testing.T) {
	_, payload := payloadOf(t, "1")
	payload.Chaosstore = filepath.Join(t.TempDir(), "gone")
	_, err := fastBoot(&fakePool{}).Start(bg(), payload, t.TempDir(), func(string) {})
	if err == nil || !strings.Contains(err.Error(), "babychaos: start chaosstore") {
		t.Fatalf("err = %v", err)
	}
	_, payload = payloadOf(t, "1")
	payload.PGBin = filepath.Join(t.TempDir(), "nobin")
	_, err = fastBoot(&fakePool{}).Start(bg(), payload, t.TempDir(), func(string) {})
	if err == nil {
		t.Fatal("a payload with no initdb booted")
	}
	t.Setenv("DESKTOP_TEST_INITDB_EXIT", "3")
	_, payload = payloadOf(t, "1")
	_, err = fastBoot(&fakePool{}).Start(bg(), payload, t.TempDir(), func(string) {})
	if err == nil || !strings.Contains(err.Error(), "initdb failed (3)") {
		t.Fatalf("err = %v", err)
	}
}

func TestADatabaseThatCannotBeEnsuredFailsTheBoot(t *testing.T) {
	t.Parallel()
	boot := fastBoot(nil)
	for name, pool := range map[string]*fakePool{
		"lookup": {fail: map[string]error{testPgDatabase: errLookupRefused}},
		"create": {fail: map[string]error{testPgDatabase: pgx.ErrNoRows, "CREATE DATABASE": errCreateRefused}},
	} {
		boot.Connect = fakeConnect(pool)
		err := boot.ensureDatabases(bg(), "postgresql://x", "calliope")
		if err == nil {
			t.Errorf("%s: a database that could not be ensured passed", name)
		}
	}
	boot.Connect = func(context.Context, string) (pgdb.Conn, func(), error) { return pgdb.Conn{}, nil, errDown }
	err := boot.ensureDatabases(bg(), "postgresql://x", "calliope")
	if err == nil {
		t.Error("an unreachable admin connection passed")
	}
}

func TestBootDefaultsToTheDocumentedPollBudget(t *testing.T) {
	t.Parallel()
	b := Boot{}
	if b.attempts() != pollAttempts || b.interval() != pollInterval {
		t.Fatalf("defaults = %d, %v", b.attempts(), b.interval())
	}
}

func TestTheChaosProbeNeedsAnOKOpenAPIDocument(t *testing.T) {
	t.Parallel()
	status := http.StatusOK
	var lock sync.Mutex
	srv := newLoopback(t, func(w http.ResponseWriter, _ *http.Request) {
		lock.Lock()
		defer lock.Unlock()
		w.WriteHeader(status)
	})
	err := probeChaos(srv)(bg())
	asserts.NoErr(t, err)
	lock.Lock()
	status = http.StatusServiceUnavailable
	lock.Unlock()
	err = probeChaos(srv)(bg())
	if err == nil {
		t.Fatal("a 503 passed the probe")
	}
	err = probeChaos("http://127.0.0.1:1")(bg())
	if err == nil {
		t.Fatal("a closed port passed the probe")
	}
	err = probeChaos("http://[::bad")(bg())
	if err == nil {
		t.Fatal("a malformed URL passed the probe")
	}
}

func TestAChildThatIgnoresTermIsKilledAfterTheGrace(t *testing.T) {
	t.Setenv("DESKTOP_TEST_IGNORE_TERM", "1")
	_, payload := payloadOf(t, "1")
	boot := fastBoot(&fakePool{})
	boot.StopGrace = 300 * time.Millisecond
	engine, err := boot.Start(bg(), payload, t.TempDir(), func(string) {})
	asserts.NoErr(t, err)
	engine.Stop()
}

func TestTheDefaultListenerNamesTheAddressItCouldNotTake(t *testing.T) {
	t.Parallel()
	_, err := listenLoopback("tcp", "256.0.0.1:0")
	if err == nil || !strings.Contains(err.Error(), "256.0.0.1:0") {
		t.Fatalf("err = %v", err)
	}
}

func TestAFreePortThatCannotBeAskedForFailsTheBootAtEachAsk(t *testing.T) {
	t.Parallel()
	_, payload := payloadOf(t, "1")
	for failAt := 1; failAt <= 2; failAt++ {
		calls := 0
		boot := fastBoot(&fakePool{})
		boot.Listen = func(network, address string) (net.Listener, error) {
			calls++
			if calls == failAt {
				return nil, errNoPorts
			}

			return listenLoopback(network, address)
		}
		_, err := boot.Start(bg(), payload, t.TempDir(), func(string) {})
		if err == nil || err.Error() != "no ports" {
			t.Fatalf("ask %d: err = %v", failAt, err)
		}
	}
}

func TestAPayloadWithNoPostgresFailsTheBootNamingIt(t *testing.T) {
	t.Parallel()
	_, payload := payloadOf(t, "1")
	err := os.Remove(filepath.Join(payload.PGBin, "postgres"))
	asserts.NoErr(t, err)
	_, err = fastBoot(&fakePool{}).Start(bg(), payload, t.TempDir(), func(string) {})
	if err == nil || !strings.Contains(err.Error(), "babychaos: start postgres") {
		t.Fatalf("err = %v", err)
	}
}

func TestAWatcherThatCannotBeMadeLeavesTheTreeUnwatched(t *testing.T) {
	t.Parallel()
	noWatcher := func() (*fsnotify.Watcher, error) { return nil, errNoInotify }
	if w := startWatch(t.TempDir(), noWatcher, func(string) {}); w != nil {
		t.Fatal("a watcher started")
	}
}

func TestAStoreWhoseWatcherCannotBeMadeServesTheTreeUnwatched(t *testing.T) {
	t.Parallel()
	noWatcher := func() (*fsnotify.Watcher, error) { return nil, errNoInotify }
	r := newRig(t, Options{Files: Files{NewWatcher: noWatcher}})
	if r.store.watcher != nil {
		t.Fatal("a watcher started")
	}
}

func TestAddTreeOverAMissingDirectoryReportsNothing(t *testing.T) {
	t.Parallel()
	r := watched(t)
	addTree(r.store.watcher, r.root, filepath.Join(r.root, "missing"), func(string) { t.Error("a file was reported") })
}

// pgStub answers a Postgres client's startup and its simple queries, no more.
func pgStub(t *testing.T) string {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	asserts.NoErr(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	frame := func(kind byte, body ...byte) []byte {
		out := append(make([]byte, 0, 5+len(body)), kind, 0, 0, 0, 0)
		binary.BigEndian.PutUint32(out[1:], uint32(len(body)+4))

		return append(out, body...)
	}
	serve := func(conn net.Conn) {
		defer func() { _ = conn.Close() }()
		var head [4]byte
		_, err := io.ReadFull(conn, head[:])
		if err != nil {
			return
		}
		_, err = io.ReadFull(conn, make([]byte, binary.BigEndian.Uint32(head[:])-4))
		if err != nil {
			return
		}
		_, _ = conn.Write(append(frame('R', 0, 0, 0, 0), frame('Z', 'I')...))
		for {
			var handler [5]byte
			_, err := io.ReadFull(conn, handler[:])
			if err != nil {
				return
			}
			_, err = io.ReadFull(conn, make([]byte, binary.BigEndian.Uint32(handler[1:])-4))
			if err != nil {
				return
			}
			if handler[0] == 'X' {
				return
			}
			_, _ = conn.Write(append(frame('I'), frame('Z', 'I')...))
		}
	}
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()

	return "postgresql://grace@" + listener.Addr().String() + "/calliope?sslmode=disable"
}

func TestTheDefaultConnectionAndPoolOpenAgainstAPostgres(t *testing.T) {
	t.Parallel()
	dsn := pgStub(t)
	_, closeConn, err := Boot{}.connect(bg(), dsn)
	asserts.NoErr(t, err)
	closeConn()
	pool, closePool, err := openPool(bg(), dsn)
	if err != nil || pool.DB == nil {
		t.Fatalf("pool = %v, %v", pool, err)
	}
	closePool()
}

func TestADefaultConnectionToAClosedPortFails(t *testing.T) {
	t.Parallel()
	_, _, err := (Boot{}).connect(bg(), "postgresql://grace@127.0.0.1:1/postgres?sslmode=disable&connect_timeout=1")
	if err == nil {
		t.Fatal("connected to nothing")
	}
}

func TestARootThatCannotHoldTheEngineHomeFailsTheBoot(t *testing.T) {
	t.Parallel()
	_, payload := payloadOf(t, "1")
	file := filepath.Join(t.TempDir(), "file")
	err := os.WriteFile(file, []byte("x"), 0o644)
	asserts.NoErr(t, err)
	_, err = fastBoot(&fakePool{}).Start(bg(), payload, file, func(string) {})
	if err == nil {
		t.Fatal("a boot under a file succeeded")
	}
}

func TestAnAdminConnectionThatFailsAfterTheProbeFailsTheBoot(t *testing.T) {
	t.Parallel()
	_, payload := payloadOf(t, "1")
	calls := 0
	boot := Boot{Attempts: 50, Interval: time.Millisecond, Connect: func(
		context.Context,
		string,
	) (pgdb.Conn, func(), error) {
		calls++
		if calls > 1 {
			return pgdb.Conn{}, nil, errAdminRefused
		}

		return pgdb.Conn{DB: &fakePool{}}, func() {}, nil
	}}
	_, err := boot.Start(bg(), payload, t.TempDir(), func(string) {})
	if err == nil || err.Error() != "admin refused" {
		t.Fatalf("err = %v", err)
	}
}

const testPgDatabase = "pg_database"

var errRefused = errors.New("refused")

var errLookupRefused = errors.New("lookup refused")

var errCreateRefused = errors.New("create refused")

var errDown = errors.New("down")

var errNoPorts = errors.New("no ports")

var errNoInotify = errors.New("no inotify")

var errAdminRefused = errors.New("admin refused")

func TestInitClusterNamesAPublishThatCannotRename(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "pgdata")
	err := os.MkdirAll(dataDir, 0o755)
	asserts.NoErr(t, err)
	err = os.WriteFile(filepath.Join(dataDir, "occupied"), []byte("x"), 0o644)
	asserts.NoErr(t, err)
	err = InitCluster(bg(), fakeInitdb(t, dir, "true"), dataDir)
	if err == nil || !strings.Contains(err.Error(), "publish data dir") {
		t.Fatalf("err = %v", err)
	}
}
