package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	buildTimeout = 5 * time.Minute
	runTimeout   = time.Minute
)

// buildBin compiles this command with coverage counters, so the runs count
// toward the suite's profile through GOCOVERDIR, and answers the binary's path.
func buildBin(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bin")
	args := []string{"build", "-cover", "-coverpkg=."}
	if mode := testing.CoverMode(); mode != "" {
		args = append(args, "-covermode="+mode)
	}
	ctx, cancel := context.WithTimeout(t.Context(), buildTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "go", append(args, "-o", bin, ".")...).CombinedOutput()
	if err != nil {
		t.Fatalf("building the binary: %v\n%s", err, out)
	}

	return bin
}

// coverDir is where the suite's coverage counters go, or "" without coverage.
func coverDir() string {
	if f := flag.Lookup("test.gocoverdir"); f != nil && f.Value.String() != "" {
		return f.Value.String()
	}

	return os.Getenv("GOCOVERDIR")
}

// runBin runs the binary with only PATH and env in its environment and answers
// its exit code and stderr.
func runBin(t *testing.T, bin string, env []string, args ...string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), runTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	if dir := coverDir(); dir != "" {
		cmd.Env = append(cmd.Env, "GOCOVERDIR="+dir)
	}
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	err := cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return 0, errOut.String()
	case errors.As(err, &exitErr):
		return exitErr.ExitCode(), errOut.String()
	default:
		t.Fatalf("running %s %v: %v", bin, args, err)

		return -1, ""
	}
}

// TestTheProbeWordsAskTheServingDoor runs the built binary as the kubelet's
// exec probes would: healthcheck and readycheck answer 0 against a serving
// calliope's door and 1 when nothing serves, and a word the star does not
// know is refused.
func TestTheProbeWordsAskTheServingDoor(t *testing.T) {
	t.Parallel()
	bin := buildBin(t)
	served := serveStar(t, fixtureEnv(), Seams{})
	port := served.URL[strings.LastIndex(served.URL, ":")+1:]
	for _, word := range []string{"healthcheck", "readycheck"} {
		if code, out := runBin(t, bin, []string{"STELLAR_REST_PLAINTEXT_PORT=" + port}, word); code != 0 {
			t.Errorf("%s against a serving door = %d: %s", word, code, out)
		}
		if code, _ := runBin(t, bin, []string{"STELLAR_REST_PLAINTEXT_PORT=1"}, word); code == 0 {
			t.Errorf("%s against nothing = 0, want a failure", word)
		}
	}
	if code, _ := runBin(t, bin, nil, "serve"); code == 0 {
		t.Error("an unknown word must be refused")
	}
}
