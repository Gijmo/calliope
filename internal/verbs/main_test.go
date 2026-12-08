package verbs

import (
	"log/slog"
	"os"
	"testing"
)

// TestMain keeps the verbs' request and fault logs out of the test output: the
// fault sweep refuses thousands of calls on purpose.
func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.DiscardHandler))
	os.Exit(m.Run())
}
