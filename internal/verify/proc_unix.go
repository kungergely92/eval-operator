//go:build unix

package verify

import (
	"os/exec"
	"syscall"
)

// KillProcessGroupOnCancel makes cancellation kill the whole process tree.
//
// Dafny starts the Z3 solver as a child process. By default, cancelling only
// kills dafny itself, and Z3 keeps running as an orphan, still burning CPU and
// memory. Starting dafny in its own process group and killing the group (the
// negative PID) takes Z3 down with it.
func KillProcessGroupOnCancel(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
