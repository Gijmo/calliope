package desktop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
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

// defaultStopGrace is how long a child gets to end on its own before it is killed.
const defaultStopGrace = 5 * time.Second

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
		_, err := os.Stat(need)
		if err != nil {
			return nil
		}
	}

	return &Payload{PGBin: pgBin, Chaosstore: chaosstore}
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
	Connect func(ctx context.Context, url string) (pgdb.Conn, func(), error)
	// Listen asks for a free port; nil is net.Listen.
	Listen func(network, address string) (net.Listener, error)
	// StopGrace is how long a child gets to end on its own before it is
	// killed; zero is 5s.
	StopGrace time.Duration
}

// Start boots the engine under root: initdb on first run, Postgres, the
// databases, chaosstore, each readiness-gated. onExit fires when a child dies
// unexpectedly, after the boot and before Stop: the crash-only signal the
// sidecar turns into its own exit.
func (b Boot) Start(ctx context.Context, payload Payload, root string, onExit func(string)) (*Engine, error) {
	home := filepath.Join(root, ".grace", "babychaos")
	dataDir := filepath.Join(home, "pgdata")
	err := os.MkdirAll(home, dirMode)
	if err != nil {
		return nil, fmt.Errorf("os.MkdirAll: %w", err)
	}
	_, err = os.Stat(filepath.Join(dataDir, "PG_VERSION"))
	if err != nil {
		initErr := InitCluster(ctx, filepath.Join(payload.PGBin, exeName("initdb")), dataDir)
		if initErr != nil {
			return nil, initErr
		}
	}
	kids := &children{onExit: onExit, grace: b.StopGrace}
	engine, err := b.launch(ctx, kids, payload, dataDir)
	if err != nil {
		kids.stopAll()

		return nil, err
	}
	engine.stop = kids.stopAll

	return engine, nil
}

// freePort is a loopback port the OS offered.
func (b Boot) freePort() (int, error) {
	listen := b.Listen
	if listen == nil {
		listen = listenLoopback
	}
	listener, err := listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = listener.Close() }()

	return int(netip.MustParseAddrPort(listener.Addr().String()).Port()), nil
}

// listenLoopback is the production way a free port is asked for.
func listenLoopback(network, address string) (net.Listener, error) {
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), network, address)
	if err != nil {
		return nil, fmt.Errorf("listening on %s: %w", address, err)
	}

	return listener, nil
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

func (b Boot) connect(ctx context.Context, url string) (pgdb.Conn, func(), error) {
	if b.Connect != nil {
		return b.Connect(ctx, url)
	}
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return pgdb.Conn{}, nil, fmt.Errorf("pgx.Connect: %w", err)
	}

	return pgdb.FromPgx(conn), func() { _ = conn.Close(context.WithoutCancel(ctx)) }, nil
}

// await polls probe until it answers nil or the attempts are spent. what names
// the component in the refusal.
func (b Boot) await(ctx context.Context, what string, probe func(context.Context) error) error {
	policy := retry.Policy{
		MaxAttempts: b.attempts(),
		Classify:    func(error) retry.Class { return retry.Delayed },
		Delay:       func(int, error) time.Duration { return b.interval() },
	}
	err := retry.Do(ctx, policy, probe)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("babychaos: probe: %w", ctx.Err())
		}

		return fmt.Errorf("%w: %s never became ready", errBabychaos, what)
	}

	return nil
}

func probeChaos(url string) func(context.Context) error {
	return func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/openapi.json", nil)
		if err != nil {
			return fmt.Errorf("http.NewRequestWithContext: %w", err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return fmt.Errorf("http.Client.Do: %w", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("%w %s", errBabychaosOpenapiAnswered, resp.Status)
		}

		return nil
	}
}

// engineCommand is the command that runs the engine binary at path: the payload
// resolves the path, so no PATH lookup stands in front of it.
func engineCommand(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "./engine")
	cmd.Path = path
	cmd.Args = append([]string{path}, args...)

	return cmd
}

// InitCluster builds a Postgres cluster at dataDir without exposing a partial
// one. initdb is slow on a network-mounted root and writes PG_VERSION in its
// first second, so a kill mid-run would leave a directory the presence check
// reads as finished: the cluster is built beside dataDir and renamed into place
// when initdb succeeds.
func InitCluster(ctx context.Context, initdb, dataDir string) error {
	building := dataDir + ".init"
	_ = os.RemoveAll(building)
	cmd := engineCommand(ctx, initdb, "-D", building, "-U", pgUser, "-E", "UTF8", "--auth=trust")
	cmd.Stderr = os.Stderr
	hide(cmd)
	err := cmd.Run()
	if err != nil {
		_ = os.RemoveAll(building)
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return fmt.Errorf("%w%d) — first run cannot proceed", errBabychaosInitdbFailed, exit.ExitCode())
		}

		return fmt.Errorf("babychaos: initdb: %w", err)
	}

	err = os.Rename(building, dataDir)
	if err != nil {
		return fmt.Errorf("babychaos: publish data dir: %w", err)
	}

	return nil
}

// children tracks the engine's processes: which are expected to die and which
// are not.
type children struct {
	mu       sync.Mutex
	procs    []*child
	stopping bool
	onExit   func(string)
	grace    time.Duration
}

type child struct {
	name string
	cmd  *exec.Cmd
	done chan struct{}
}

func (c *children) start(name string, cmd *exec.Cmd) error {
	cmd.Stderr = os.Stderr
	hide(cmd)
	err := cmd.Start()
	if err != nil {
		return fmt.Errorf("babychaos: start %s: %w", name, err)
	}
	queue := &child{name: name, cmd: cmd, done: make(chan struct{})}
	c.mu.Lock()
	c.procs = append(c.procs, queue)
	c.mu.Unlock()
	go func() {
		_ = cmd.Wait()
		close(queue.done)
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
	grace := c.grace
	c.mu.Unlock()
	if grace <= 0 {
		grace = defaultStopGrace
	}
	for _, child := range slices.Backward(procs) {
		select {
		case <-child.done:
			continue
		default:
		}
		_ = terminate(child.cmd.Process)
		select {
		case <-child.done:
		case <-time.After(grace):
			_ = child.cmd.Process.Kill()
			<-child.done
		}
	}
}

func (b Boot) probePG(url string) func(context.Context) error {
	return func(ctx context.Context) error {
		database, closeConn, err := b.connect(ctx, url)
		if err != nil {
			return err
		}
		defer closeConn()
		var one int

		return database.QueryRow(ctx, "SELECT 1").Scan(&one)
	}
}

func (b Boot) launch(ctx context.Context, kids *children, payload Payload, dataDir string) (*Engine, error) {
	pgPort, err := b.freePort()
	if err != nil {
		return nil, err
	}
	pgArgs := []string{"-D", dataDir, "-p", strconv.Itoa(pgPort), "-c", "listen_addresses=127.0.0.1"}
	if runtime.GOOS != "windows" {
		pgArgs = append(pgArgs, "-k", "")
	}
	err = kids.start(
		"postgres",
		engineCommand(context.WithoutCancel(ctx), filepath.Join(payload.PGBin, exeName("postgres")), pgArgs...),
	)
	if err != nil {
		return nil, err
	}
	base := "postgresql://" + pgUser + "@127.0.0.1:" + strconv.Itoa(pgPort) + "/"
	err = b.await(ctx, "postgres", b.probePG(base+"postgres"))
	if err != nil {
		return nil, err
	}
	err = b.ensureDatabases(ctx, base+"postgres", databaseCalliope, databaseChaos)
	if err != nil {
		return nil, err
	}
	chaosPort, err := b.freePort()
	if err != nil {
		return nil, err
	}
	store := engineCommand(context.WithoutCancel(ctx), payload.Chaosstore)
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
	err = kids.start("chaosstore", store)
	if err != nil {
		return nil, err
	}
	chaosURL := "http://127.0.0.1:" + strconv.Itoa(chaosPort)
	err = b.await(ctx, "chaosstore", probeChaos(chaosURL))
	if err != nil {
		return nil, err
	}

	return &Engine{PGPort: pgPort, ChaosPort: chaosPort, DatabaseURL: base + databaseCalliope, ChaosURL: chaosURL}, nil
}

// ensureDatabases creates each named database the cluster lacks.
func (b Boot) ensureDatabases(ctx context.Context, adminURL string, names ...string) error {
	dbConn, closeConn, err := b.connect(ctx, adminURL)
	if err != nil {
		return err
	}
	defer closeConn()
	for _, name := range names {
		var one int
		err := dbConn.QueryRow(ctx, `SELECT 1 FROM pg_database WHERE datname = $1`, name).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			_, err = dbConn.Exec(ctx, "CREATE DATABASE "+name)
		}
		if err != nil {
			return fmt.Errorf("pgdb.DB.Exec: %w", err)
		}
	}

	return nil
}

const dirMode os.FileMode = 0o755
