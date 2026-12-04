package desktop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"git.notusmi.com/rob/aiws-lib/resilience/retry"
	"git.notusmi.com/rob/calliope/internal/pgdb"
)

const (
	// EnvPayloadDir names the directory that holds the engine payload; unset, the
	// payload is expected in babychaos/ beside the executable.
	EnvPayloadDir = "CALLIOPE_BABYCHAOS_DIR"

	pgUser           = "grace"
	pollAttempts     = 120
	pollInterval     = 500 * time.Millisecond
	databaseCalliope = "calliope"
	databaseChaos    = "chaos"
)

// stopGrace is how long a child gets to end on its own before it is killed.
var stopGrace = 5 * time.Second

// Payload is the engine layout beside the sidecar binary.
type Payload struct {
	// PGBin is the directory holding initdb and postgres.
	PGBin string
	// Chaosstore is the chaosstore binary.
	Chaosstore string
}

func exeName(name string) string { return name + exeSuffix }

// ResolvePayload finds the bundled payload: the environment's override for
// development, else babychaos/ beside the executable. Nil when the layout is
// absent, so there is nothing to serve.
func ResolvePayload(lookup func(string) (string, bool), exeDir string) *Payload {
	base := ""
	if dir, ok := lookup(EnvPayloadDir); ok && dir != "" {
		base = dir
	} else if exeDir != "" {
		base = filepath.Join(exeDir, "babychaos")
	}
	if base == "" {
		return nil
	}
	pgBin := filepath.Join(base, "pg", "bin")
	chaosstore := filepath.Join(base, exeName("chaosstore"))
	for _, need := range []string{filepath.Join(pgBin, exeName("initdb")), chaosstore} {
		if _, err := os.Stat(need); err != nil {
			return nil
		}
	}
	return &Payload{PGBin: pgBin, Chaosstore: chaosstore}
}

// listen is how a free port is asked for.
var listen = net.Listen

// freePort is a loopback port the OS offered.
func freePort() (int, error) {
	l, err := listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// Engine is a running local engine: Postgres with the calliope and chaos
// databases, and a chaosstore over the chaos one.
type Engine struct {
	PGPort    int
	ChaosPort int
	// DatabaseURL is the local calliope database: blobs and the sovereign tables.
	DatabaseURL string
	// ChaosURL is the local chaosstore door.
	ChaosURL string
	stop     func()
}

// Stop ends the engine's children in reverse order of their start. It is safe
// to call twice.
func (e *Engine) Stop() { e.stop() }

// Boot configures the engine bring-up; the zero value is production.
type Boot struct {
	// Attempts is how many times each component's readiness is polled; zero is 120.
	Attempts int
	// Interval is the pause between polls; zero is 500ms.
	Interval time.Duration
	// Connect opens one Postgres connection; nil is pgx.Connect. The returned
	// func closes it.
	Connect func(ctx context.Context, url string) (pgdb.DB, func(), error)
}

func (b Boot) attempts() int {
	if b.Attempts > 0 {
		return b.Attempts
	}
	return pollAttempts
}

func (b Boot) interval() time.Duration {
	if b.Interval > 0 {
		return b.Interval
	}
	return pollInterval
}

func (b Boot) connect(ctx context.Context, url string) (pgdb.DB, func(), error) {
	if b.Connect != nil {
		return b.Connect(ctx, url)
	}
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return nil, nil, err
	}
	return conn, func() { _ = conn.Close(context.Background()) }, nil
}

// await polls probe until it answers nil or the attempts are spent. what names
// the component in the refusal.
func (b Boot) await(ctx context.Context, what string, probe func(context.Context) error) error {
	policy := retry.Policy{
		MaxAttempts: b.attempts(),
		Classify:    func(error) retry.Class { return retry.Delayed },
		Delay:       func(int, error) time.Duration { return b.interval() },
	}
	if err := retry.Do(ctx, policy, probe); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("babychaos: %s never became ready", what)
	}
	return nil
}

func (b Boot) probePG(url string) func(context.Context) error {
	return func(ctx context.Context) error {
		db, closeConn, err := b.connect(ctx, url)
		if err != nil {
			return err
		}
		defer closeConn()
		var one int
		return db.QueryRow(ctx, "SELECT 1").Scan(&one)
	}
}

func probeChaos(url string) func(context.Context) error {
	return func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/openapi.json", nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return errors.New("openapi.json answered " + resp.Status)
		}
		return nil
	}
}

// InitCluster builds a Postgres cluster at dataDir without exposing a partial
// one. initdb is slow on a network-mounted root and writes PG_VERSION in its
// first second, so a kill mid-run would leave a directory the presence check
// reads as finished: the cluster is built beside dataDir and renamed into place
// when initdb succeeds.
func InitCluster(ctx context.Context, initdb, dataDir string) error {
	building := dataDir + ".init"
	_ = os.RemoveAll(building)
	cmd := exec.CommandContext(ctx, initdb, "-D", building, "-U", pgUser, "-E", "UTF8", "--auth=trust")
	cmd.Stderr = os.Stderr
	hide(cmd)
	if err := cmd.Run(); err != nil {
		_ = os.RemoveAll(building)
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return fmt.Errorf("babychaos: initdb failed (%d) — first run cannot proceed", exit.ExitCode())
		}
		return fmt.Errorf("babychaos: initdb: %w", err)
	}
	return os.Rename(building, dataDir)
}

// children tracks the engine's processes: which are expected to die and which
// are not.
type children struct {
	mu       sync.Mutex
	procs    []*child
	stopping bool
	onExit   func(string)
}

type child struct {
	name string
	cmd  *exec.Cmd
	done chan struct{}
}

func (c *children) start(name string, cmd *exec.Cmd) error {
	cmd.Stderr = os.Stderr
	hide(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("babychaos: start %s: %w", name, err)
	}
	ch := &child{name: name, cmd: cmd, done: make(chan struct{})}
	c.mu.Lock()
	c.procs = append(c.procs, ch)
	c.mu.Unlock()
	go func() {
		_ = cmd.Wait()
		close(ch.done)
		c.mu.Lock()
		unexpected := !c.stopping
		c.mu.Unlock()
		if unexpected {
			c.onExit(name)
		}
	}()
	return nil
}

func (c *children) stopAll() {
	c.mu.Lock()
	if c.stopping {
		c.mu.Unlock()
		return
	}
	c.stopping = true
	procs := append([]*child(nil), c.procs...)
	c.mu.Unlock()
	for i := len(procs) - 1; i >= 0; i-- {
		ch := procs[i]
		select {
		case <-ch.done:
			continue
		default:
		}
		_ = terminate(ch.cmd.Process)
		select {
		case <-ch.done:
		case <-time.After(stopGrace):
			_ = ch.cmd.Process.Kill()
			<-ch.done
		}
	}
}

// Start boots the engine under root: initdb on first run, Postgres, the
// databases, chaosstore, each readiness-gated. onExit fires when a child dies
// unexpectedly, after the boot and before Stop: the crash-only signal the
// sidecar turns into its own exit.
func (b Boot) Start(ctx context.Context, payload Payload, root string, onExit func(string)) (*Engine, error) {
	home := filepath.Join(root, ".grace", "babychaos")
	dataDir := filepath.Join(home, "pgdata")
	if err := os.MkdirAll(home, 0o755); err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(dataDir, "PG_VERSION")); err != nil {
		if err := InitCluster(ctx, filepath.Join(payload.PGBin, exeName("initdb")), dataDir); err != nil {
			return nil, err
		}
	}
	kids := &children{onExit: onExit}
	engine, err := b.launch(ctx, kids, payload, dataDir)
	if err != nil {
		kids.stopAll()
		return nil, err
	}
	engine.stop = kids.stopAll
	return engine, nil
}

func (b Boot) launch(ctx context.Context, kids *children, payload Payload, dataDir string) (*Engine, error) {
	pgPort, err := freePort()
	if err != nil {
		return nil, err
	}
	pgArgs := []string{"-D", dataDir, "-p", strconv.Itoa(pgPort), "-c", "listen_addresses=127.0.0.1"}
	if runtime.GOOS != "windows" {
		pgArgs = append(pgArgs, "-k", "")
	}
	if err := kids.start("postgres", exec.Command(filepath.Join(payload.PGBin, exeName("postgres")), pgArgs...)); err != nil {
		return nil, err
	}
	base := "postgresql://" + pgUser + "@127.0.0.1:" + strconv.Itoa(pgPort) + "/"
	if err := b.await(ctx, "postgres", b.probePG(base+"postgres")); err != nil {
		return nil, err
	}
	if err := b.ensureDatabases(ctx, base+"postgres", databaseCalliope, databaseChaos); err != nil {
		return nil, err
	}
	chaosPort, err := freePort()
	if err != nil {
		return nil, err
	}
	store := exec.Command(payload.Chaosstore)
	store.Env = append(os.Environ(),
		"CHAOS_BIGINT_DATABASE_URL="+base+databaseChaos,
		"STELLAR_REST_PLAINTEXT_PORT="+strconv.Itoa(chaosPort),
		"KAFKA_BOOTSTRAP=",
		"CHAOS_GO_KAFKA_BOOTSTRAP=",
		"OTEL_SDK_DISABLED=true",
		"CHAOS_OBJECT_GUARD_MODE=enforce",
		"CHAOS_CARDINALITY_GUARD_MODE=enforce",
		"CHAOS_SHAPE_GUARD_MODE=enforce",
		"CHAOS_SHAPE_CORE_MODE=enforce",
		"CHAOS_WRITE_PERMISSION_MODE=enforce",
	)
	if err := kids.start("chaosstore", store); err != nil {
		return nil, err
	}
	chaosURL := "http://127.0.0.1:" + strconv.Itoa(chaosPort)
	if err := b.await(ctx, "chaosstore", probeChaos(chaosURL)); err != nil {
		return nil, err
	}
	return &Engine{PGPort: pgPort, ChaosPort: chaosPort, DatabaseURL: base + databaseCalliope, ChaosURL: chaosURL}, nil
}

// ensureDatabases creates each named database the cluster lacks.
func (b Boot) ensureDatabases(ctx context.Context, adminURL string, names ...string) error {
	db, closeConn, err := b.connect(ctx, adminURL)
	if err != nil {
		return err
	}
	defer closeConn()
	for _, name := range names {
		var one int
		err := db.QueryRow(ctx, `SELECT 1 FROM pg_database WHERE datname = $1`, name).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			_, err = db.Exec(ctx, "CREATE DATABASE "+name)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
