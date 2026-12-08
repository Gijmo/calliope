//go:build !windows

package desktop

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// exeSuffix is the extension of an executable.
const exeSuffix = ""

// terminate asks a child to stop.
func terminate(p *os.Process) error {
	err := p.Signal(syscall.SIGTERM)
	if err != nil {
		return fmt.Errorf("signal child: %w", err)
	}

	return nil
}

// hide leaves a child's console alone; there is none to hide off Windows.
func hide(*exec.Cmd) {}
