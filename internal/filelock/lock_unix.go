//go:build !windows

package filelock

import (
	"os"
	"syscall"
)

// errHeld is EAGAIN on every system flock is used on here.
var errHeld = syscall.EWOULDBLOCK

// Try takes an exclusive flock without waiting. flock belongs to the open
// file, so two opens in one process conflict as two processes do.
func Try(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

// Unlock releases what Try took.
func Unlock(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
