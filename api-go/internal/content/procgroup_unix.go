//go:build !windows

package content

import (
	"os/exec"
	"syscall"
)

// setProcGroup puts git in its own process group — Node's spawn
// `detached: true`. The kill below then reaches the transport helpers
// (git-remote-https, ssh) that git delegates to, instead of orphaning them
// holding the socket and the disk writes.
func setProcGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcGroup is `process.kill(-pid, 'SIGKILL')`. The "already gone" case
// (ESRCH) is exactly as ignorable here as Node's empty catch says.
func killProcGroup(cmd *exec.Cmd, sig syscall.Signal) {
	if cmd.Process != nil {
		syscall.Kill(-cmd.Process.Pid, sig) //nolint:errcheck // already gone
	}
}
