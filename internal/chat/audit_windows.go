//go:build windows

package chat

import (
	"errors"
	"io/fs"
	"os"
)

var errAuditSymlink = errors.New("is a symbolic link, which the audit log does not follow")

// openNoFollow on Windows checks the path with Lstat before opening it, since
// there is no O_NOFOLLOW. That leaves a window between the check and the
// open, which the Unix build does not have; creating a symlink on Windows
// needs a privilege or developer mode, so the window is one an attacker
// with that much access would not need. The regular-file check after the
// open still applies.
func openNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, errAuditSymlink
	}
	return os.OpenFile(path, flag, perm)
}

func symlinkError(err error) error { return err }

// extraLinks is not checked on Windows, where os.Stat does not report a
// link count.
func extraLinks(fs.FileInfo) bool { return false }
