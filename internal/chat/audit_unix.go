//go:build !windows

package chat

import (
	"errors"
	"os"
	"syscall"
)

// openNoFollow refuses a symlink at the last component (O_NOFOLLOW fails
// with ELOOP) and does not block on a FIFO with no reader (O_NONBLOCK makes
// that ENXIO), so a planted pipe cannot hang the chat at startup. Both flags
// are inert on a regular file.
func openNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, perm)
}

func symlinkError(err error) error {
	if errors.Is(err, syscall.ELOOP) {
		return errors.New("is a symbolic link, which the audit log does not follow")
	}
	return err
}
