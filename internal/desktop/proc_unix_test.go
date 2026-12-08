//go:build !windows

package desktop

import (
	"os/exec"
	"strings"
	"testing"
)

func TestTerminateNamesTheSignalThatCouldNotBeSent(t *testing.T) {
	t.Parallel()
	cmd := exec.CommandContext(t.Context(), "true")
	err := cmd.Run()
	if err != nil {
		t.Fatal(err)
	}
	err = terminate(cmd.Process)
	if err == nil || !strings.Contains(err.Error(), "signal child") {
		t.Fatalf("err = %v", err)
	}
}
