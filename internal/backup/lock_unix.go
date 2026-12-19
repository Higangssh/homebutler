//go:build !windows

package backup

import (
	"os"
	"syscall"
)

// tryLock takes an exclusive flock without waiting. flock belongs to the open
// file, so two opens in one process conflict as two processes do.
func tryLock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

func unlock(f *os.File) {
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
