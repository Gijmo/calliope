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
		return errors.New("tar failed")
	}
	bin := filepath.Join(args[len(args)-1], "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(bin, f.initdb), nil, 0o755)
}

func jarBytes(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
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
	if err := os.MkdirAll(filepath.Join(dir, "cmd", "chaos"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestAssembleLinux(t *testing.T) {
	srv, seen := serve(t, http.StatusOK, jarBytes(t, map[string]string{"x/pg.txz": "xz"}))
	out := filepath.Join(t.TempDir(), "babychaos-linux")
	chaos := chaosRepo(t)
	fr := &fakeRun{initdb: "initdb"}
	var log bytes.Buffer
	err := Assemble(context.Background(), Options{
		Platform: Linux, Out: out, Chaos: chaos, BaseURL: srv.URL, Client: srv.Client(), Run: fr.run, Log: &log,
	})
	if err != nil {
		t.Fatal(err)
	}
	req := (*seen)[0]
	wantPath := "/embedded-postgres-binaries-linux-amd64/17.5.0/embedded-postgres-binaries-linux-amd64-17.5.0.jar"
	if req.URL.Path != wantPath {
		t.Fatalf("path %q, want %q", req.URL.Path, wantPath)
	}
	if got := req.Header.Get("User-Agent"); got != "forge-research/1.0 (https://git.notusmi.com/rob/stellar-core)" {
		t.Fatalf("user agent %q", got)
	}
	if len(fr.calls) != 2 || fr.calls[0].name != "tar" || fr.calls[1].name != "go" {
		t.Fatalf("calls %+v", fr.calls)
	}
	build := fr.calls[1]
	if build.dir != chaos || len(build.env) != 0 {
		t.Fatalf("build dir %q env %v", build.dir, build.env)
	}
	wantArgs := []string{"build", "-mod=vendor", "-o", filepath.Join(out, "chaosstore"), "./cmd/chaos"}
	if strings.Join(build.args, " ") != strings.Join(wantArgs, " ") {
		t.Fatalf("build args %v", build.args)
	}
	if _, err := os.Stat(filepath.Join(out, ".work")); !os.IsNotExist(err) {
		t.Fatalf("work directory left behind: %v", err)
	}
	if !strings.Contains(log.String(), "payload ready: "+out) {
		t.Fatalf("log %q", log.String())
	}
}

func TestAssembleWindowsCrossBuilds(t *testing.T) {
	srv, seen := serve(t, http.StatusOK, jarBytes(t, map[string]string{"pg.txz": "xz"}))
	out := filepath.Join(t.TempDir(), "babychaos-windows")
	fr := &fakeRun{initdb: "initdb.exe"}
	err := Assemble(context.Background(), Options{
		Platform: Windows, Out: out, Chaos: chaosRepo(t), BaseURL: srv.URL, Client: srv.Client(), Run: fr.run, Log: io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains((*seen)[0].URL.Path, "windows-amd64") {
		t.Fatalf("path %q", (*seen)[0].URL.Path)
	}
	build := fr.calls[1]
	if strings.Join(build.env, " ") != "GOOS=windows GOARCH=amd64" {
		t.Fatalf("env %v", build.env)
	}
	if build.args[3] != filepath.Join(out, "chaosstore.exe") {
		t.Fatalf("output %q", build.args[3])
	}
}

func TestAssembleFaults(t *testing.T) {
	good := jarBytes(t, map[string]string{"pg.txz": "xz"})
	cases := []struct {
		name   string
		status int
		body   []byte
		chaos  func(*testing.T) string
		tar    bool
		want   string
	}{
		{"http error", http.StatusNotFound, nil, chaosRepo, false, "pg fetch: HTTP 404"},
		{"no txz", http.StatusOK, jarBytes(t, map[string]string{"readme": "x"}), chaosRepo, false, "no .txz inside the zonky jar"},
		{"not a zip", http.StatusOK, []byte("nope"), chaosRepo, false, "zip"},
		{"tar fails", http.StatusOK, good, chaosRepo, true, "tar failed"},
		{"chaos missing", http.StatusOK, good, func(t *testing.T) string { return t.TempDir() }, false, "chaos repo not found"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, _ := serve(t, c.status, c.body)
			fr := &fakeRun{tarFail: c.tar, initdb: "initdb"}
			err := Assemble(context.Background(), Options{
				Platform: Linux, Out: filepath.Join(t.TempDir(), "o"), Chaos: c.chaos(t),
				BaseURL: srv.URL, Client: srv.Client(), Run: fr.run, Log: io.Discard,
			})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
		})
	}
}

func TestAssembleMalformedPayload(t *testing.T) {
	srv, _ := serve(t, http.StatusOK, jarBytes(t, map[string]string{"pg.txz": "xz"}))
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
	err := Assemble(context.Background(), Options{Platform: "darwin", Out: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "want linux or windows") {
		t.Fatalf("err %v", err)
	}
}

func TestDownloadFaults(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	if err := download(context.Background(), http.DefaultClient, url, filepath.Join(t.TempDir(), "x")); err == nil {
		t.Fatal("want a transport error")
	}
	if err := download(context.Background(), http.DefaultClient, "http://[::1", ""); err == nil {
		t.Fatal("want a url error")
	}
	ok, _ := serve(t, http.StatusOK, []byte("body"))
	if err := download(context.Background(), ok.Client(), ok.URL, filepath.Join(t.TempDir(), "absent", "x")); err == nil {
		t.Fatal("want a create error")
	}
}

func TestExecRunner(t *testing.T) {
	dir := t.TempDir()
	if err := execRunner(context.Background(), dir, []string{"X=1"}, "sh", "-c", `test "$X" = 1`); err != nil {
		t.Fatal(err)
	}
	err := execRunner(context.Background(), dir, nil, "sh", "-c", "exit 3")
	if err == nil || !strings.Contains(err.Error(), "sh -c exit 3") {
		t.Fatalf("err %v", err)
	}
}

func TestRun(t *testing.T) {
	none := func(string) string { return "" }
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"--bogus"}, none, &stderr); code != 2 {
		t.Fatalf("bad flag code %d", code)
	}
	stderr.Reset()
	if code := run(context.Background(), nil, none, &stderr); code != 2 || !strings.Contains(stderr.String(), "--platform linux|windows is required") {
		t.Fatalf("missing platform code %d %q", code, stderr.String())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	args := []string{"--platform", "linux", "--out", t.TempDir()}
	if code := run(ctx, args, func(string) string { return t.TempDir() }, &stderr); code != 1 {
		t.Fatalf("assemble failure code %d", code)
	}
}

func TestMainExits(t *testing.T) {
	var got int
	exit = func(c int) { got = c }
	defer func() { exit = os.Exit }()
	old := os.Args
	os.Args = []string{"calliope-payload"}
	defer func() { os.Args = old }()
	main()
	if got != 2 {
		t.Fatalf("exit %d", got)
	}
}
