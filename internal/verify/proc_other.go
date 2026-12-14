//go:build !unix

package verify

import "os/exec"

// KillProcessGroupOnCancel falls back to exec's default (kill the direct
// child only) on platforms without process groups.
func KillProcessGroupOnCancel(cmd *exec.Cmd) {}
