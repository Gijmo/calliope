package main

import (
	"log/slog"
	"os"
	"testing"
)

// TestMain keeps the stars' lifecycle and request logs out of the test output:
// every case boots and drains its own star.
func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.DiscardHandler))
	os.Exit(m.Run())
}
