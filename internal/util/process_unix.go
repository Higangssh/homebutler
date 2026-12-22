//go:build !windows

package util

import (
	"errors"
	"math"
	"os/exec"
	"syscall"
)

func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// ProcessAlive reports whether a process with this pid exists, whoever owns it.
func ProcessAlive(pid int) bool {
	// The kernel reads 32 bits of it, so 4294967297 would be asked as 1.
	if pid <= 0 || pid > math.MaxInt32 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
