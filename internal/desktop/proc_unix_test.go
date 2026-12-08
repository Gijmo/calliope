//go:build !windows

package desktop

import (
	"os/exec"
	"strings"
	"testing"

	"git.notusmi.com/rob/calliope/internal/asserts"
)

func TestTerminateNamesTheSignalThatCouldNotBeSent(t *testing.T) {
	t.Parallel()
	cmd := exec.CommandContext(t.Context(), "true")
	err := cmd.Run()
	asserts.NoErr(t, err)
	err = terminate(cmd.Process)
	if err == nil || !strings.Contains(err.Error(), "signal child") {
		t.Fatalf("err = %v", err)
	}
}
