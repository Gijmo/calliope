//go:build !windows

package desktop

import (
	"os"
	"os/exec"
	"syscall"
)

// exeSuffix is the extension of an executable.
const exeSuffix = ""

// terminate asks a child to stop.
func terminate(p *os.Process) error { return p.Signal(syscall.SIGTERM) }

// hide leaves a child's console alone; there is none to hide off Windows.
func hide(*exec.Cmd) {}
