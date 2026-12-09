//go:build unix

package relayclient

import (
	"os/exec"
	"syscall"
)

// ownGroup starts cmd in a process group of its own, so that what it starts
// can be stopped with it.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killGroup stops everything left in cmd's process group. A server started
// through a launcher often leaves the real program behind when the launcher
// is stopped.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
