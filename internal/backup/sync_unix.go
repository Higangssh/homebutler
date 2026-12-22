//go:build !windows

package backup

import (
	"errors"
	"os"
	"syscall"
)

// openPlain opens a regular file, and neither what a link leads to nor a pipe
// that never answers. It is for a folder somebody else can write to.
func openPlain(path string, flag int, perm os.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, perm)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New(path + " is not a regular file")
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// syncDir makes a rename in dir survive a power cut. Syncing the file covers
// its contents; the name belongs to the folder.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
