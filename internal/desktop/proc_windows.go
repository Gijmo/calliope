//go:build windows

package desktop

import (
	"os"
	"os/exec"
	"syscall"
)

// createNoWindow is the process creation flag that gives a console child no
// console window.
const createNoWindow = 0x08000000

// exeSuffix is the extension of an executable.
const exeSuffix = ".exe"

// terminate ends a child: Windows has no SIGTERM to send.
func terminate(p *os.Process) error { return p.Kill() }

// hide keeps a child from opening a console window under the GUI shell.
func hide(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
