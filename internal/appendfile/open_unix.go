//go:build !windows

package appendfile

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// OpenNoFollow refuses a symlink at the last component (O_NOFOLLOW fails
// with ELOOP) and does not block on a FIFO with no reader (O_NONBLOCK makes
// that ENXIO), so a planted pipe cannot hang the caller at startup. Both flags
// are inert on a regular file.
func OpenNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, perm)
}

func isSymlinkError(err error) bool { return errors.Is(err, syscall.ELOOP) }

// extraLinks reports a file with more than one name.
func extraLinks(info fs.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Nlink > 1
}
