//go:build windows

package utils

import (
	"os/exec"
	"time"
)

// KillGroup sets a bounded WaitDelay on Windows.
func KillGroup(cmd *exec.Cmd) {
	cmd.WaitDelay = 5 * time.Second
}
