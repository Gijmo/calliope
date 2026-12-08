//go:build !windows

package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"git.notusmi.com/rob/calliope/internal/asserts"

	"git.notusmi.com/rob/calliope/internal/chaosdial"
	"git.notusmi.com/rob/calliope/internal/pgdb"
)

func TestParseArgsReadsRootPortAndTheParentGuard(t *testing.T) {
	t.Parallel()
	for _, testCase := range []struct {
		in   []string
		want Args
	}{
		{[]string{root2, "/x", port2, "8321"}, Args{Root: "/x", Port: 8321}},
		{[]string{root2, "/x", "--parent-guard"}, Args{Root: "/x", ParentGuard: true}},
		{nil, Args{}},
		{[]string{port2, "70000"}, Args{}},
		{[]string{port2, "-1"}, Args{}},
		{[]string{port2, "abc"}, Args{}},
		{[]string{port2, "0"}, Args{}},
		{[]string{root2}, Args{}},
		{[]string{port2}, Args{}},
		{[]string{"stray", root2, "/y"}, Args{Root: "/y"}},
	} {
		if got := ParseArgs(testCase.in); got != testCase.want {
			t.Errorf("ParseArgs(%q) = %+v, want %+v", testCase.in, got, testCase.want)
		}
	}
}

// syncBuffer is a bytes.Buffer safe to write while it is read.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

// sidecar is a Run in flight.
type sidecar struct {
	stdout, stderr *syncBuffer
	stdin          *io.PipeWriter
	cancel         context.CancelFunc
	exited         chan struct{}
	code           int
	closed         chan struct{}
}

type tweaks struct {
	args    []string
	boot    Boot
	pool    *fakePool
	openErr error
	dial    func(string) chaosdial.Dial
}

func launch(t *testing.T, root string, twoWay tweaks) *sidecar {
	t.Helper()
	base, _ := payloadOf(t, "1")
	pool := twoWay.pool
	if pool == nil {
		pool = &fakePool{}
	}
	boot := twoWay.boot
	if boot.Connect == nil {
		boot = fastBoot(&fakePool{})
	}
	stdinR, stdinW := io.Pipe()
	ctx, cancel := context.WithCancel(bg())
	text := &sidecar{
		stdout: &syncBuffer{}, stderr: &syncBuffer{}, stdin: stdinW, cancel: cancel,
		exited: make(chan struct{}), closed: make(chan struct{}),
	}
	dial := twoWay.dial
	if dial == nil {
		dial = func(string) chaosdial.Dial { return chaosdial.NewFixture() }
	}
	args := twoWay.args
	if args == nil {
		args = []string{root2, root, port2, "0", "--parent-guard"}
	}
	go func() {
		defer close(text.exited)
		text.code = Run(ctx, Config{
			Args: args, Env: lookupOf(map[string]string{EnvPayloadDir: base}),
			Stdin: stdinR, Stdout: text.stdout, Stderr: text.stderr, Boot: boot,
			OpenPool: func(context.Context, string) (pgdb.Conn, func(), error) {
				if twoWay.openErr != nil {
					return pgdb.Conn{}, nil, twoWay.openErr
				}

				return pgdb.Conn{DB: pool}, func() { close(text.closed) }, nil
			},
			Dial: dial,
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-text.exited:
		case <-time.After(10 * time.Second):
			t.Error("the sidecar did not stop")
		}
	})

	return text
}

// handshake waits for the one stdout line and answers its port.
func (s *sidecar) handshake(t *testing.T) int {
	t.Helper()
	var line string
	eventually(t, "the handshake line", func() bool {
		out := s.stdout.String()
		if before, _, ok := strings.Cut(out, "\n"); ok {
			line = before

			return true
		}

		return false
	})
	var hello struct {
		Event string `json:"event"`
		Port  int    `json:"port"`
	}
	err := json.Unmarshal([]byte(line), &hello)
	if err != nil || hello.Port == 0 || line != fmt.Sprintf(`{"event":"listening","port":%d}`, hello.Port) {
		t.Fatalf("handshake = %q (%v)", line, err)
	}
	if strings.Count(s.stdout.String(), "\n") != 1 {
		t.Fatalf("stdout carries more than the handshake: %q", s.stdout.String())
	}

	return hello.Port
}

func (s *sidecar) get(t *testing.T, port int) map[string]any {
	t.Helper()
	resp, err := httpGet(t, fmt.Sprintf("http://127.0.0.1:%d/health", port))
	asserts.NoErr(t, err)
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)

	return out
}

func (s *sidecar) engine(t *testing.T, port int, state string) {
	t.Helper()
	eventually(t, "engine "+state, func() bool { return s.get(t, port)["engine"] == state })
}

func (s *sidecar) post(t *testing.T, port int, body string) (int, map[string]any) {
	t.Helper()
	resp, err := httpPost(t, fmt.Sprintf("http://127.0.0.1:%d/body", port), strings.NewReader(body))
	asserts.NoErr(t, err)
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)

	return resp.StatusCode, out
}

func (s *sidecar) exit(t *testing.T) int {
	t.Helper()
	select {
	case <-s.exited:
		return s.code
	case <-time.After(15 * time.Second):
		t.Fatal("the sidecar never exited")

		return -1
	}
}

func readySidecar(t *testing.T, root string) (*sidecar, int) {
	t.Helper()
	sidecar := launch(t, root, tweaks{})
	port := sidecar.handshake(t)
	sidecar.engine(t, port, "ready")

	return sidecar, port
}

func TestTheSidecarAnswersItsHealthWithTheEnginePorts(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	sidecar, port := readySidecar(t, root)
	health := sidecar.get(t, port)
	if health["ok"] != true || health["backend"] != "engine" || health["root"] != root {
		t.Fatalf("health = %v", health)
	}
	ports := asserts.Map(t, health["engine_ports"])
	if asserts.Float(t, ports["pg"]) == 0 || asserts.Float(t, ports["chaos"]) == 0 {
		t.Fatalf("ports = %v", ports)
	}
}

func TestTheSidecarServesAndStopsOnItsSignal(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	sidecar, port := readySidecar(t, root)
	status, body := sidecar.post(
		t,
		port,
		`{"verb":"write_body","args":{"node_id":"note.md","sections":[{"text":"served"}]}}`,
	)
	if status != 200 || body["ok"] != true {
		t.Fatalf("write = %d %v", status, body)
	}
	raw, err := os.ReadFile(filepath.Join(root, testNoteMd))
	if err != nil || string(raw) != "served" {
		t.Fatalf("file = %q, %v", raw, err)
	}
	if status, _ := sidecar.post(t, port, `{}`); status != 400 {
		t.Fatalf("an empty envelope = %d", status)
	}
	sidecar.cancel()
	if code := sidecar.exit(t); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	select {
	case <-sidecar.closed:
	default:
		t.Fatal("the database pool was not closed")
	}
	if !strings.Contains(sidecar.stderr.String(), "engine ready (pg 127.0.0.1:") {
		t.Fatalf("stderr = %s", sidecar.stderr.String())
	}
}

func TestTheHandshakeComesBeforeTheEngineIsReady(t *testing.T) {
	slow := Boot{Attempts: 200, Interval: 10 * time.Millisecond, Connect: fakeConnect(&fakePool{})}
	t.Setenv("DESKTOP_TEST_INITDB_SLEEP_MS", "300")
	s := launch(t, t.TempDir(), tweaks{boot: slow})
	port := s.handshake(t)
	if state := s.get(t, port)["engine"]; state != testBooting {
		t.Fatalf("engine = %v right after the handshake", state)
	}
	s.engine(t, port, "ready")
}

func TestClosingStdinUnderTheParentGuardStopsTheSidecar(t *testing.T) {
	t.Parallel()
	s := launch(t, t.TempDir(), tweaks{})
	port := s.handshake(t)
	s.engine(t, port, "ready")
	_ = s.stdin.Close()
	if code := s.exit(t); code != 0 {
		t.Fatalf("exit = %d", code)
	}
}

func TestWithoutTheParentGuardClosedStdinChangesNothing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s := launch(t, root, tweaks{args: []string{root2, root}})
	port := s.handshake(t)
	_ = s.stdin.Close()
	time.Sleep(100 * time.Millisecond)
	if s.get(t, port) == nil {
		t.Fatal("the sidecar stopped serving")
	}
}

func TestAFailedEngineBootReportsFailedAndRefusesEveryBodyVerb(t *testing.T) {
	t.Parallel()
	sidecar := launch(t, t.TempDir(), tweaks{openErr: errRefused})
	port := sidecar.handshake(t)
	sidecar.engine(t, port, "failed")
	if sidecar.get(t, port)["ok"] != false {
		t.Fatal("a failed engine reported ok")
	}
	status, body := sidecar.post(t, port, `{"verb":"read_body","args":{"node_id":"a.md"}}`)
	if status != 500 || body["error"] != "store_error: the engine failed to boot: refused" {
		t.Fatalf("read = %d %v", status, body)
	}
	if !strings.Contains(sidecar.stderr.String(), "engine boot failed: refused") {
		t.Fatalf("stderr = %s", sidecar.stderr.String())
	}
}

type unregisterable struct{ *chaosdial.Fixture }

func (unregisterable) RegisterGraph(context.Context, string) error { return errNoGraph }

func TestAnEngineWhoseBlobSchemaOrGraphsCannotBeSetUpFails(t *testing.T) {
	t.Parallel()
	for name, tw := range map[string]tweaks{
		"blob schema": {pool: &fakePool{fail: map[string]error{"blob": errNoSchema}}},
		"graphs":      {dial: func(string) chaosdial.Dial { return unregisterable{chaosdial.NewFixture()} }},
	} {
		s := launch(t, t.TempDir(), tw)
		port := s.handshake(t)
		s.engine(t, port, "failed")
		if !strings.Contains(s.stderr.String(), "engine boot failed: ") {
			t.Errorf("%s: stderr = %s", name, s.stderr.String())
		}
	}
}

func TestACrashedEngineChildIsACrashOnlyExit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	sidecar := launch(t, root, tweaks{})
	port := sidecar.handshake(t)
	sidecar.engine(t, port, "ready")
	killEngineChild(t, root)
	if code := sidecar.exit(t); code != 1 {
		t.Fatalf("exit = %d", code)
	}
	if !strings.Contains(sidecar.stderr.String(), "crash-only exit") {
		t.Fatalf("stderr = %s", sidecar.stderr.String())
	}
}

func TestRunRefusesWhatItCannotServe(t *testing.T) {
	t.Parallel()
	base, _ := payloadOf(t, "1")
	file := filepath.Join(t.TempDir(), "a-file")
	err := os.WriteFile(file, []byte("x"), 0o644)
	asserts.NoErr(t, err)
	env := lookupOf(map[string]string{EnvPayloadDir: base})
	for name, testCase := range map[string]struct {
		cfg  Config
		want string
	}{
		"no root":    {Config{Env: env}, "--root <directory> is required"},
		"bad root":   {Config{Env: env, Args: []string{root2, filepath.Join(t.TempDir(), "nope")}}, "bad root:"},
		"root file":  {Config{Env: env, Args: []string{root2, file}}, "bad root:"},
		"no payload": {Config{Env: lookupOf(nil), Args: []string{root2, t.TempDir()}}, "no engine payload"},
	} {
		stderr := &syncBuffer{}
		cfg := testCase.cfg
		cfg.Stderr, cfg.Stdout = stderr, &syncBuffer{}
		if code := Run(bg(), cfg); code != 1 || !strings.Contains(stderr.String(), testCase.want) {
			t.Errorf("%s: exit %d, stderr %q", name, code, stderr.String())
		}
	}
}

func TestRunExitsWhenItsPortIsTaken(t *testing.T) {
	t.Parallel()
	taken, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	asserts.NoErr(t, err)
	defer func() { _ = taken.Close() }()
	root := t.TempDir()
	var addr *net.TCPAddr
	asserts.As(t, taken.Addr(), &addr)
	port := addr.Port
	s := launch(t, root, tweaks{args: []string{root2, root, port2, strconv.Itoa(port)}})
	if code := s.exit(t); code != 1 {
		t.Fatalf("exit = %d", code)
	}
	if s.stdout.String() != "" {
		t.Fatalf("stdout = %q, want no handshake", s.stdout.String())
	}
}

func TestTheDefaultPoolOpenerRefusesAnEmptyDSN(t *testing.T) {
	t.Parallel()
	_, _, err := openPool(bg(), "")
	if err == nil {
		t.Fatal("an empty DSN opened")
	}
}

func TestProductionConfigWiresTheRealProcess(t *testing.T) {
	t.Parallel()
	cfg := ProductionConfig([]string{root2, "/x"}, "/bin")
	if cfg.Env == nil || cfg.OpenPool == nil || cfg.Dial == nil || cfg.Stdout != os.Stdout || cfg.ExeDir != "/bin" ||
		len(cfg.Args) != 2 {
		t.Fatalf("config = %+v", cfg)
	}
	if cfg.Dial("http://127.0.0.1:1") == nil {
		t.Fatal("the production dial is nil")
	}
}

func TestReadyGivesUpWhenItsRequestDoes(t *testing.T) {
	t.Parallel()
	state := &bootState{ready: make(chan struct{})}
	ctx, cancel := context.WithCancel(bg())
	cancel()
	_, err := state.Ready(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

var errNoGraph = errors.New("no graph")

var errNoSchema = errors.New("no schema")

func httpGet(t *testing.T, url string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	asserts.NoErr(t, err)

	return http.DefaultClient.Do(req)
}

func httpPost(t *testing.T, url string, body io.Reader) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, body)
	asserts.NoErr(t, err)
	req.Header.Set("Content-Type", "application/json")

	return http.DefaultClient.Do(req)
}
