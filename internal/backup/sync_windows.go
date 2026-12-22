//go:build windows

package backup

import (
	"errors"
	"os"
)

// openPlain opens a regular file, and not what a link leads to.
func openPlain(path string, flag int, perm os.FileMode) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, errors.New(path + " is not a regular file")
	}
	return os.OpenFile(path, flag, perm)
}

// syncDir does nothing: Windows has no sync for a folder.
func syncDir(string) error { return nil }
