// Command calliope-payload assembles the babychaos payload the desktop sidecar
// boots beside its executable: the embedded Postgres binaries under pg/ and a
// chaosstore binary built from the chaos repository.
package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

var exit = os.Exit

func main() {
	exit(run(context.Background(), os.Args[1:], os.Getenv, os.Stderr, Assemble))
}

// run parses args and assembles the payload through assemble; the return is
// the exit code.
func run(
	ctx context.Context,
	args []string,
	getenv func(string) string,
	stderr io.Writer,
	assemble func(context.Context, Options) error,
) int {
	fs := flag.NewFlagSet("calliope-payload", flag.ContinueOnError)
	fs.SetOutput(stderr)
	platform := fs.String("platform", "", "linux or windows (required)")
	out := fs.String("out", "", "payload directory (default dist/babychaos-<platform>)")
	chaos := fs.String("chaos", "", "chaos repository (default $CHAOS_REPO, else ../chaos)")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	pool := Platform(*platform)
	if _, err := pool.flavor(); err != nil {
		_, _ = fmt.Fprintln(stderr, "--platform linux|windows is required")

		return exitUsage
	}
	outAbs, err := filepath.Abs(cmp.Or(*out, filepath.Join("dist", "babychaos-"+*platform)))
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)

		return 1
	}
	chaosAbs, err := filepath.Abs(cmp.Or(*chaos, getenv("CHAOS_REPO"), filepath.Join("..", "chaos")))
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)

		return 1
	}
	err = assemble(ctx, Options{
		Platform: pool, Out: outAbs, Chaos: chaosAbs, BaseURL: mavenBase,
		Client: &http.Client{Timeout: downloadTimeout}, Run: execRunner, Log: stderr,
	})
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)

		return 1
	}

	return 0
}

const (
	exitUsage       = 2
	downloadTimeout = 10 * time.Minute
)
