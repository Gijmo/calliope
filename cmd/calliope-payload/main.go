// Command calliope-payload assembles the babychaos payload the desktop sidecar
// boots beside its executable: the embedded Postgres binaries under pg/ and a
// chaosstore binary built from the chaos repository.
//
//	calliope-payload --platform linux|windows [--out DIR] [--chaos DIR]
package main

import (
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
	exit(run(context.Background(), os.Args[1:], os.Getenv, os.Stderr))
}

// run parses args and assembles the payload; the return is the exit code.
func run(ctx context.Context, args []string, getenv func(string) string, stderr io.Writer) int {
	fs := flag.NewFlagSet("calliope-payload", flag.ContinueOnError)
	fs.SetOutput(stderr)
	platform := fs.String("platform", "", "linux or windows (required)")
	out := fs.String("out", "", "payload directory (default dist/babychaos-<platform>)")
	chaos := fs.String("chaos", "", "chaos repository (default $CHAOS_REPO, else ../chaos)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	p := Platform(*platform)
	if _, err := p.flavor(); err != nil {
		fmt.Fprintln(stderr, "--platform linux|windows is required")
		return 2
	}
	if *out == "" {
		*out = filepath.Join("dist", "babychaos-"+*platform)
	}
	if *chaos == "" {
		*chaos = getenv("CHAOS_REPO")
	}
	if *chaos == "" {
		*chaos = filepath.Join("..", "chaos")
	}
	outAbs, err := filepath.Abs(*out)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	chaosAbs, err := filepath.Abs(*chaos)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	err = Assemble(ctx, Options{
		Platform: p, Out: outAbs, Chaos: chaosAbs, BaseURL: mavenBase,
		Client: &http.Client{Timeout: 10 * time.Minute}, Run: execRunner, Log: stderr,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
