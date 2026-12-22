//go:build !windows

package util

import (
	"errors"
	"syscall"
)

// ProcessAlive reports whether a process with this pid exists, whoever owns it.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
