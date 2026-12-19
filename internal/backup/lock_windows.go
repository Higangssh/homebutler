//go:build windows

package backup

import (
	"os"

	"golang.org/x/sys/windows"
)

// The locked byte is far past anything written, so the holder's name at the
// start of the file stays readable to the job that is refused: a Windows lock
// blocks reads of the range it covers.
const lockOffsetHigh = 1

// tryLock takes an exclusive lock on one byte without waiting. A lock belongs
// to the handle, so two opens in one process conflict as two processes do.
func tryLock(f *os.File) error {
	ol := &windows.Overlapped{OffsetHigh: lockOffsetHigh}
	return windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol)
}

func unlock(f *os.File) {
	ol := &windows.Overlapped{OffsetHigh: lockOffsetHigh}
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
}
