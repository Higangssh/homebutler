//go:build !windows

package install

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// openTheirs opens a file in another user's folder to read it. Only a plain file
// will do.
func openTheirs(path string) (*os.File, error) { return openPlain(path, os.O_RDONLY) }

func openPlain(path string, flag int) (*os.File, error) {
	f, err := os.OpenFile(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o644)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New(path + " is not a plain file")
	}
	return f, nil
}

// openLockOf opens the lock file of the app in dir, and makes one when no job of
// that user ever has. It is then that user's, who has to be able to lock it too.
func openLockOf(path, dir string) (*os.File, error) {
	f, err := openTheirs(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return f, err
	}
	f, err = openPlain(path, os.O_RDWR|os.O_CREATE|os.O_EXCL)
	if errors.Is(err, fs.ErrExist) {
		return openTheirs(path)
	}
	if err != nil {
		return nil, err
	}
	_ = f.Chmod(0o644) // whatever the umask is
	if info, err := os.Stat(dir); err == nil {
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			_ = f.Chown(int(st.Uid), int(st.Gid))
		}
	}
	return f, nil
}
