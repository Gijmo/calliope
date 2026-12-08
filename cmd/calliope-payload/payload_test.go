package main

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"
)

type call struct {
	dir  string
	env  []string
	name string
	args []string
}

// fakeRun records the commands and, for tar, lays down the payload's initdb.
type fakeRun struct {
	calls   []call
	tarFail bool
	initdb  string
}

func (f *fakeRun) run(_ context.Context, dir string, env []string, name string, args ...string) error {
	f.calls = append(f.calls, call{dir, env, name, args})
	if name != "tar" {
		return nil
	}
	if f.tarFail {
		return errTarFailed
	}
	bin := filepath.Join(args[len(args)-1], "bin")
	err := os.MkdirAll(bin, 0o755)
	if err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(bin, f.initdb), nil, 0o755)
}

func jarBytes(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := writer.Create(name)
		asserts.NoErr(t, err)
		_, err = io.WriteString(w, body)
		asserts.NoErr(t, err)
	}
	err := writer.Close()
	asserts.NoErr(t, err)

	return buf.Bytes()
}

func serve(t *testing.T, status int, body []byte) (*httptest.Server, *[]*http.Request) {
	t.Helper()
	var seen []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r)
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	return srv, &seen
}

func chaosRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	err := os.MkdirAll(filepath.Join(dir, "cmd", "chaos"), 0o755)
	asserts.NoErr(t, err)

	return dir
}

func TestAssembleLinux(t *testing.T) {
	t.Parallel()
	srv, seen := serve(t, http.StatusOK, jarBytes(t, map[string]string{"x/pg.txz": "xz"}))
	out := filepath.Join(t.TempDir(), "babychaos-linux")
	chaos := chaosRepo(t)
	runner := &fakeRun{initdb: initdb}
	var log bytes.Buffer
	err := Assemble(context.Background(), Options{
		Platform: Linux, Out: out, Chaos: chaos, BaseURL: srv.URL, Client: srv.Client(), Run: runner.run, Log: &log,
	})
	asserts.NoErr(t, err)
	req := (*seen)[0]
	wantPath := "/embedded-postgres-binaries-linux-amd64/17.5.0/embedded-postgres-binaries-linux-amd64-17.5.0.jar"
	if req.URL.Path != wantPath {
		t.Fatalf("path %q, want %q", req.URL.Path, wantPath)
	}
	if got := req.Header.Get("User-Agent"); got != "forge-research/1.0 (https://git.notusmi.com/rob/stellar-core)" {
		t.Fatalf("user agent %q", got)
	}
	if len(runner.calls) != 2 || runner.calls[0].name != "tar" || runner.calls[1].name != "go" {
		t.Fatalf("calls %+v", runner.calls)
	}
	checkBuildCall(t, runner.calls[1], chaos, out)
	_, err = os.Stat(filepath.Join(out, ".work"))
	if !os.IsNotExist(err) {
		t.Fatalf("work directory left behind: %v", err)
	}
	if !strings.Contains(log.String(), "payload ready: "+out) {
		t.Fatalf("log %q", log.String())
	}
}

func TestAssembleWindowsCrossBuilds(t *testing.T) {
	t.Parallel()
	srv, seen := serve(t, http.StatusOK, jarBytes(t, map[string]string{testPgTxz: "xz"}))
	out := filepath.Join(t.TempDir(), "babychaos-windows")
	runner := &fakeRun{initdb: "initdb.exe"}
	err := Assemble(context.Background(), Options{
		Platform: Windows, Out: out, Chaos: chaosRepo(t), BaseURL: srv.URL, Client: srv.Client(),
		Run: runner.run, Log: io.Discard,
	})
	asserts.NoErr(t, err)
	if !strings.Contains((*seen)[0].URL.Path, "windows-amd64") {
		t.Fatalf("path %q", (*seen)[0].URL.Path)
	}
	build := runner.calls[1]
	if strings.Join(build.env, " ") != "GOOS=windows GOARCH=amd64" {
		t.Fatalf("env %v", build.env)
	}
	if build.args[3] != filepath.Join(out, "chaosstore.exe") {
		t.Fatalf("output %q", build.args[3])
	}
}

func TestAssembleFaults(t *testing.T) {
	t.Parallel()
	good := jarBytes(t, map[string]string{testPgTxz: "xz"})
	cases := []struct {
		name   string
		status int
		body   []byte
		chaos  func(*testing.T) string
		tar    bool
		want   string
	}{
		{"http error", http.StatusNotFound, nil, chaosRepo, false, "pg fetch: HTTP 404"},
		{"no txz", http.StatusOK, jarBytes(
			t,
			map[string]string{"readme": "x"},
		), chaosRepo, false, "no .txz inside the zonky jar"},
		{"not a zip", http.StatusOK, []byte("nope"), chaosRepo, false, "zip"},
		{"tar fails", http.StatusOK, good, chaosRepo, true, "tar failed"},
		{
			"chaos missing",
			http.StatusOK,
			good,
			func(t *testing.T) string {
				t.Helper()

				return t.TempDir()
			},
			false,
			"chaos repo not found",
		},
	}
	for _, client := range cases {
		t.Helper()
		t.Run(client.name, func(t *testing.T) {
			t.Parallel()
			srv, _ := serve(t, client.status, client.body)
			fr := &fakeRun{tarFail: client.tar, initdb: initdb}
			err := Assemble(context.Background(), Options{
				Platform: Linux, Out: filepath.Join(t.TempDir(), "o"), Chaos: client.chaos(t),
				BaseURL: srv.URL, Client: srv.Client(), Run: fr.run, Log: io.Discard,
			})
			if err == nil || !strings.Contains(err.Error(), client.want) {
				t.Fatalf("err %v, want %q", err, client.want)
			}
		})
	}
}

func TestAssembleMalformedPayload(t *testing.T) {
	t.Parallel()
	srv, _ := serve(t, http.StatusOK, jarBytes(t, map[string]string{testPgTxz: "xz"}))
	noop := func(context.Context, string, []string, string, ...string) error { return nil }
	err := Assemble(context.Background(), Options{
		Platform: Linux, Out: filepath.Join(t.TempDir(), "o"), Chaos: chaosRepo(t),
		BaseURL: srv.URL, Client: srv.Client(), Run: noop, Log: io.Discard,
	})
	if err == nil || !strings.Contains(err.Error(), "payload malformed") {
		t.Fatalf("err %v", err)
	}
}

func TestAssembleRefusesUnknownPlatform(t *testing.T) {
	t.Parallel()
	err := Assemble(context.Background(), Options{Platform: "darwin", Out: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "want linux or windows") {
		t.Fatalf("err %v", err)
	}
}

func TestDownloadFaults(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	err := download(context.Background(), http.DefaultClient, url, filepath.Join(t.TempDir(), "x"))
	if err == nil {
		t.Fatal("want a transport error")
	}
	err = download(context.Background(), http.DefaultClient, "http://[::1", "")
	if err == nil {
		t.Fatal("want a url error")
	}
	ok, _ := serve(t, http.StatusOK, []byte("body"))
	err = download(context.Background(), ok.Client(), ok.URL, filepath.Join(t.TempDir(), "absent", "x"))
	if err == nil {
		t.Fatal("want a create error")
	}
}

func TestExecRunner(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	err := execRunner(context.Background(), dir, []string{"X=1"}, "sh", "-c", `test "$X" = 1`)
	asserts.NoErr(t, err)
	err = execRunner(context.Background(), dir, nil, "sh", "-c", "exit 3")
	if err == nil || !strings.Contains(err.Error(), "sh -c exit 3") {
		t.Fatalf("err %v", err)
	}
	err = execRunner(context.Background(), dir, nil, "calliope-no-such-tool")
	if err == nil || !strings.Contains(err.Error(), "exec.LookPath") {
		t.Fatalf("a tool that is not on PATH: err %v", err)
	}
}

func checkBuildCall(t *testing.T, build call, chaos, out string) {
	t.Helper()
	if build.dir != chaos || len(build.env) != 0 {
		t.Fatalf("build dir %q env %v", build.dir, build.env)
	}
	wantArgs := []string{"build", "-mod=vendor", "-o", filepath.Join(out, "chaosstore"), "./cmd/chaos"}
	if strings.Join(build.args, " ") != strings.Join(wantArgs, " ") {
		t.Fatalf("build args %v", build.args)
	}
}

func recordingAssemble(got *Options) func(context.Context, Options) error {
	return func(_ context.Context, o Options) error {
		*got = o

		return nil
	}
}

func TestRunDefaultsAndSuccess(t *testing.T) {
	t.Chdir(t.TempDir())
	workDir, err := os.Getwd()
	asserts.NoErr(t, err)
	var got Options
	assemble := recordingAssemble(&got)
	none := func(string) string { return "" }
	if code := run(context.Background(), []string{testPlatform, testLinux}, none, io.Discard, assemble); code != 0 {
		t.Fatalf("code %d", code)
	}
	if got.Platform != Linux || got.Out != filepath.Join(workDir, "dist", "babychaos-linux") ||
		got.Chaos != filepath.Join(filepath.Dir(workDir), "chaos") {
		t.Fatalf("options %+v", got)
	}
	if got.BaseURL != mavenBase || got.Client == nil || got.Run == nil {
		t.Fatalf("options %+v", got)
	}
}

func TestRunTakesTheChaosRepoFromTheEnvironmentAndTheFlag(t *testing.T) {
	t.Parallel()
	var got Options
	assemble := recordingAssemble(&got)
	env := func(k string) string {
		if k == "CHAOS_REPO" {
			return "/srv/chaos"
		}

		return ""
	}
	args := []string{testPlatform, "windows", testOut, testTmpO}
	if code := run(context.Background(), args, env, io.Discard, assemble); code != 0 || got.Chaos != "/srv/chaos" ||
		got.Out != testTmpO {
		t.Fatalf("env default: %+v", got)
	}
	args = []string{testPlatform, "windows", testOut, testTmpO, "--chaos", "/flag/chaos"}
	if code := run(context.Background(), args, env, io.Discard, assemble); code != 0 || got.Chaos != "/flag/chaos" {
		t.Fatalf("flag wins: %+v", got)
	}
}

func TestRunRefusals(t *testing.T) {
	t.Parallel()
	none := func(string) string { return "" }
	never := func(context.Context, Options) error {
		t.Fatal("assembled")

		return nil
	}
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"--bogus"}, none, &stderr, never); code != 2 {
		t.Fatalf("bad flag code %d", code)
	}
	stderr.Reset()
	if code := run(context.Background(), nil, none, &stderr, never); code != 2 ||
		!strings.Contains(stderr.String(), "--platform linux|windows is required") {
		t.Fatalf("missing platform code %d %q", code, stderr.String())
	}
	stderr.Reset()
	failing := func(context.Context, Options) error { return errAssembleFailed }
	if code := run(context.Background(), []string{testPlatform, testLinux}, none, &stderr, failing); code != 1 ||
		!strings.Contains(stderr.String(), "assemble failed") {
		t.Fatalf("assemble failure code %d %q", code, stderr.String())
	}
}

func TestRunRefusesWhenTheWorkingDirectoryIsGone(t *testing.T) {
	gone := t.TempDir()
	t.Chdir(gone)
	err := os.RemoveAll(gone)
	asserts.NoErr(t, err)
	none := func(string) string { return "" }
	never := func(context.Context, Options) error {
		t.Fatal("assembled")

		return nil
	}
	var stderr bytes.Buffer
	if code := run(
		context.Background(),
		[]string{testPlatform, testLinux, testOut, "rel"},
		none,
		&stderr,
		never,
	); code != 1 ||
		stderr.Len() == 0 {
		t.Fatalf("relative out: code %d %q", code, stderr.String())
	}
	stderr.Reset()
	if code := run(
		context.Background(),
		[]string{testPlatform, testLinux, testOut, testTmpO, "--chaos", "rel"},
		none,
		&stderr,
		never,
	); code != 1 ||
		stderr.Len() == 0 {
		t.Fatalf("relative chaos: code %d %q", code, stderr.String())
	}
}

func TestBuildFailureIsReturned(t *testing.T) {
	t.Parallel()
	srv, _ := serve(t, http.StatusOK, jarBytes(t, map[string]string{testPgTxz: "xz"}))
	runner := &fakeRun{initdb: initdb}
	failBuild := func(ctx context.Context, dir string, env []string, name string, args ...string) error {
		if name == "go" {
			return errBuildFailed
		}

		return runner.run(ctx, dir, env, name, args...)
	}
	err := Assemble(context.Background(), Options{
		Platform: Linux, Out: filepath.Join(t.TempDir(), "o"), Chaos: chaosRepo(t),
		BaseURL: srv.URL, Client: srv.Client(), Run: failBuild, Log: io.Discard,
	})
	if err == nil || !strings.Contains(err.Error(), "build failed") {
		t.Fatalf("err %v", err)
	}
}

func TestAssembleRefusesAnOutputUnderAFile(t *testing.T) {
	t.Parallel()
	file := filepath.Join(t.TempDir(), "file")
	err := os.WriteFile(file, nil, 0o644)
	asserts.NoErr(t, err)
	err = Assemble(context.Background(), Options{Platform: Linux, Out: filepath.Join(file, "out"), Log: io.Discard})
	if err == nil {
		t.Fatal("want an error")
	}
}

func TestADownloadCutShortIsAnError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("short"))
		panic(http.ErrAbortHandler)
	}))
	defer srv.Close()
	err := download(context.Background(), srv.Client(), srv.URL, filepath.Join(t.TempDir(), "x"))
	if err == nil {
		t.Fatal("want an error")
	}
}

func writeJar(t *testing.T, build func(*zip.Writer)) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	build(zw)
	err := zw.Close()
	asserts.NoErr(t, err)
	path := filepath.Join(t.TempDir(), "pg.jar")
	err = os.WriteFile(path, buf.Bytes(), 0o644)
	asserts.NoErr(t, err)

	return path
}

func TestExtractTxzFaults(t *testing.T) {
	t.Parallel()
	good := writeJar(t, func(zw *zip.Writer) {
		w, _ := zw.Create(testPgTxz)
		_, _ = w.Write([]byte("xz"))
	})
	_, err := extractTxz(good, filepath.Join(t.TempDir(), "absent"))
	if err == nil {
		t.Fatal("want a create error")
	}
	unsupported := writeJar(t, func(zw *zip.Writer) {
		w, _ := zw.CreateRaw(&zip.FileHeader{Name: testPgTxz, Method: 99})
		_, _ = w.Write([]byte("xz"))
	})
	_, err = extractTxz(unsupported, t.TempDir())
	if err == nil {
		t.Fatal("want an open error")
	}
}

func TestMainExits(t *testing.T) {
	t.Parallel()
	got, _ := runBin(t, buildBin(t), nil)
	if got != 2 {
		t.Fatalf("exit %d", got)
	}
}

const testPgTxz = "pg.txz"

const testPlatform = "--platform"

const testLinux = "linux"

const testOut = "--out"

const testTmpO = "/tmp/o"

var errTarFailed = errors.New("tar failed")

var errAssembleFailed = errors.New("assemble failed")

var errBuildFailed = errors.New("build failed")
