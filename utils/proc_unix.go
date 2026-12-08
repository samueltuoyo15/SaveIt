//go:build !windows

package utils

import (
	"os/exec"
	"syscall"
	"time"
)

// KillGroup places cmd in its own process group so cancelling its context
// terminates the command and all child processes (e.g. deno, ffmpeg).
func KillGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 5 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
