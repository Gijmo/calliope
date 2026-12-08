package desktop

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"git.notusmi.com/rob/calliope/internal/blobs"
	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/pgdb"
	"git.notusmi.com/rob/calliope/internal/tree"
)

// Args is the sidecar's command line.
type Args struct {
	// Root is the directory to serve; empty when --root was not given.
	Root string
	// Port is the loopback port to listen on; zero asks the OS.
	Port int
	// ParentGuard makes the sidecar exit when its stdin closes: the shell holds
	// the other end of a pipe for as long as it lives.
	ParentGuard bool
}

// ParseArgs reads --root, --port and --parent-guard. A port that is not an
// integer in [0, 65536) is ignored.
func ParseArgs(args []string) Args {
	var out Args
	for idx := 0; idx < len(args); idx++ {
		switch args[idx] {
		case root2:
			if idx+1 < len(args) {
				idx++
				out.Root = args[idx]
			}
		case "--parent-guard":
			out.ParentGuard = true
		case port2:
			if idx+1 < len(args) {
				idx++
				n, err := strconv.Atoi(args[idx])
				if err == nil && n >= 0 && n < 65536 {
					out.Port = n
				}
			}
		}
	}

	return out
}

// Config is everything Run reads from its process; ProductionConfig fills the
// parts that are the real thing.
type Config struct {
	Args []string
	// Env reads the environment.
	Env func(string) (string, bool)
	// ExeDir is the directory of the running executable.
	ExeDir string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Boot   Boot
	// OpenPool opens the engine's calliope database. The returned func closes it.
	OpenPool func(ctx context.Context, dsn string) (pgdb.Conn, func(), error)
	// Dial dials the engine's chaosstore.
	Dial func(chaosURL string) chaosdial.Dial
}

// ProductionConfig is a Config over the real process: its environment, stdio,
// a pgx pool on the engine's database and a LocalDial on its chaosstore.
func ProductionConfig(args []string, exeDir string) Config {
	return Config{
		Args: args, Env: os.LookupEnv, ExeDir: exeDir,
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		OpenPool: openPool,
		Dial:     func(chaosURL string) chaosdial.Dial { return NewLocalDial(chaosURL) },
	}
}

func openPool(ctx context.Context, dsn string) (pgdb.Conn, func(), error) {
	pool, err := pgdb.Open(ctx, dsn, nil)
	if err != nil {
		return pgdb.Conn{}, nil, fmt.Errorf("pgdb.Open: %w", err)
	}

	return pgdb.FromPgx(pool), pool.Close, nil
}

// bootState is the Backend the sidecar serves: the engine's lifecycle as the
// boot goroutine moves it, and the gate requests wait behind.
type bootState struct {
	root  string
	ready chan struct{}

	mu     sync.Mutex
	state  EngineState
	ports  *EnginePorts
	store  *Store
	failed error
	closer func()
}

func (b *bootState) State() EngineState {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.state
}

func (b *bootState) Ports() *EnginePorts {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.ports
}

func (b *bootState) Root() string { return b.root }

func (b *bootState) Ready(ctx context.Context) (*Store, error) {
	select {
	case <-b.ready:
		b.mu.Lock()
		defer b.mu.Unlock()

		return b.store, b.failed
	case <-ctx.Done():
		return nil, fmt.Errorf("sidecar wait: %w", ctx.Err())
	}
}

func (b *bootState) setPorts(p *EnginePorts) {
	b.mu.Lock()
	b.ports = p
	b.mu.Unlock()
}

func (b *bootState) setCloser(f func()) {
	b.mu.Lock()
	b.closer = f
	b.mu.Unlock()
}

// closeDB closes the engine's database pool, if one was opened.
func (b *bootState) closeDB() {
	b.mu.Lock()
	f := b.closer
	b.closer = nil
	b.mu.Unlock()
	if f != nil {
		f()
	}
}

func (b *bootState) succeed(store *Store) {
	b.mu.Lock()
	b.state, b.store = EngineReady, store
	b.mu.Unlock()
	close(b.ready)
}

func (b *bootState) fail(err error) {
	b.mu.Lock()
	b.state = EngineFailed
	b.failed = refuse(CodeStoreError, "the engine failed to boot: "+err.Error())
	b.mu.Unlock()
	close(b.ready)
}

// Run is the sidecar: it serves a root directory's markdown bodies on loopback
// until it is told to stop or its engine dies, and answers the process's exit
// status. The handshake is exactly one stdout line, {"event":"listening",
// "port":N}, written once the listener is bound, with the engine still booting;
// requests wait for the engine rather than failing.
func Run(ctx context.Context, cfg Config) int {
	logf := func(format string, a ...any) { _, _ = fmt.Fprintf(cfg.Stderr, "calliope-sidecar: "+format+"\n", a...) }
	args := ParseArgs(cfg.Args)
	root, payload, ok := cfg.preflight(args, logf)
	if !ok {
		return 1
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	exit := make(chan int, exitBuffer)
	state := &bootState{root: root, state: EngineBooting, ready: make(chan struct{})}
	boot := cfg.startBoot(ctx, *payload, root, state, logf, exit)

	server, err := cfg.listen(ctx, args, root, state, exit, logf)
	if err != nil {
		logf("%v", err)
		cancel()
		<-boot.done
		stopEngine(boot.engine)

		return 1
	}

	if args.ParentGuard && cfg.Stdin != nil {
		go func() {
			_, _ = io.Copy(io.Discard, cfg.Stdin)
			exit <- 0
		}()
	}
	code := 0
	select {
	case code = <-exit:
	case <-ctx.Done():
	}

	cancel()
	state.closeStore()
	shutdown, stop := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer stop()
	_ = server.Shutdown(shutdown)
	<-boot.done
	state.closeDB()
	stopEngine(boot.engine)

	return code
}

func (cfg Config) listen(
	ctx context.Context,
	args Args,
	root string,
	state *bootState,
	exit chan int,
	logf func(string, ...any),
) (*http.Server, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(args.Port)))
	if err != nil {
		return nil, fmt.Errorf("net.ListenConfig.Listen: %w", err)
	}
	port := int(netip.MustParseAddrPort(listener.Addr().String()).Port())
	server := &http.Server{Handler: NewHandler(state), ReadHeaderTimeout: headerTimeout}
	go func() {
		_ = server.Serve(listener)
		exit <- 1
	}()
	_, _ = fmt.Fprintf(cfg.Stdout, "{\"event\":\"listening\",\"port\":%d}\n", port)
	logf("serving %s on http://127.0.0.1:%d", root, port)

	return server, nil
}

func (b *bootState) closeStore() {
	b.mu.Lock()
	store := b.store
	b.mu.Unlock()
	if store != nil {
		store.Close()
	}
}

// preflight is the root and engine payload Run serves; ok is false once it has
// said why it cannot.
func (cfg Config) preflight(args Args, logf func(string, ...any)) (string, *Payload, bool) {
	if args.Root == "" {
		logf("--root <directory> is required")

		return "", nil, false
	}
	info, err := os.Stat(args.Root)
	if err != nil || !info.IsDir() {
		logf("bad root: %s", args.Root)

		return "", nil, false
	}
	payload := ResolvePayload(cfg.Env, cfg.ExeDir)
	if payload == nil {
		logf("no engine payload (babychaos/ beside the binary or %s) — nothing to serve", EnvPayloadDir)

		return "", nil, false
	}
	root, _ := filepath.Abs(args.Root)

	return root, payload, true
}

// bootRun is the engine boot Run started: the engine once the goroutine is done.
type bootRun struct {
	engine *Engine
	done   chan struct{}
}

func (cfg Config) startBoot(
	ctx context.Context,
	payload Payload,
	root string,
	state *bootState,
	logf func(string, ...any),
	exit chan<- int,
) *bootRun {
	run := &bootRun{done: make(chan struct{})}
	go func() {
		defer close(run.done)
		started, store, bootErr := cfg.bring(ctx, payload, root, state, func(what string) {
			logf("engine child died (%s) — crash-only exit", what)
			exit <- 1
		})
		run.engine = started
		if bootErr != nil {
			logf("engine boot failed: %v", bootErr)
			state.fail(bootErr)

			return
		}
		state.succeed(store)
		logf("engine ready (pg 127.0.0.1:%d, chaos 127.0.0.1:%d)", started.PGPort, started.ChaosPort)
		store.Scan(ctx)
	}()

	return run
}

// stopEngine stops the engine if the boot got as far as starting one.
func stopEngine(engine *Engine) {
	if engine != nil {
		engine.Stop()
	}
}

// bring boots the engine and the store over it: the calliope database, the
// blob schema, a dial onto chaosstore and a graph registered for every tenant.
// A failure after the engine is up leaves it to the caller to stop.
func (cfg Config) bring(
	ctx context.Context,
	payload Payload,
	root string,
	state *bootState,
	onExit func(string),
) (*Engine, *Store, error) {
	engine, err := cfg.Boot.Start(ctx, payload, root, onExit)
	if err != nil {
		return nil, nil, err
	}
	state.setPorts(&EnginePorts{PG: engine.PGPort, Chaos: engine.ChaosPort})
	pool, closePool, err := cfg.OpenPool(ctx, engine.DatabaseURL)
	if err != nil {
		return engine, nil, err
	}
	state.setCloser(closePool)
	store := blobs.NewStore(pool)
	err = store.EnsureSchema(ctx)
	if err != nil {
		return engine, nil, fmt.Errorf("blobs.Store.EnsureSchema: %w", err)
	}
	dial := cfg.Dial(engine.ChaosURL)
	for _, tenant := range chaosdial.Tenants() {
		err := dial.RegisterGraph(ctx, chaosdial.TenantScope(tenant, nil))
		if err != nil {
			return engine, nil, fmt.Errorf("chaosdial.Dial.RegisterGraph: %w", err)
		}
	}
	facet := &tree.Facet{Blobs: store, Dial: dial}

	return engine, New(root, facet, Options{Pool: pool}), nil
}

const (
	exitBuffer      = 4
	headerTimeout   = 10 * time.Second
	shutdownTimeout = 5 * time.Second
)
