// Command calliope-sidecar is the desktop sidecar Grace's Tauri shell spawns:
// it serves a directory of markdown files as note bodies on loopback, over a
// bundled Postgres and chaosstore. Its stdout carries one line,
// {"event":"listening","port":N}, once it is listening.
package main

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"git.notusmi.com/rob/calliope/internal/desktop"
)

var exit = os.Exit

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	exe, _ := os.Executable()
	code := desktop.Run(ctx, desktop.ProductionConfig(os.Args[1:], filepath.Dir(exe)))
	stop()
	exit(code)
}
