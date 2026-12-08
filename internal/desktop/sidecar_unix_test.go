//go:build !windows

package desktop

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"
)

// killEngineChild kills the stand-in postgres of the engine under root.
func killEngineChild(t *testing.T, root string) {
	t.Helper()
	var pid int
	eventually(t, "the stand-in postgres to write its pid", func() bool {
		raw, err := os.ReadFile(filepath.Join(root, ".grace", "babychaos", "pgdata", "helper.pid"))
		if err != nil {
			return false
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
		pid = n

		return err == nil && n > 0
	})
	err := syscall.Kill(pid, syscall.SIGKILL)
	asserts.NoErr(t, err)
}
