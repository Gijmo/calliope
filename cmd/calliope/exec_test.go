package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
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
