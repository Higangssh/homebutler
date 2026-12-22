//go:build !windows

package install

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// openTheirs opens a file in what may be another user's folder to read it. Only a
// plain file will do.
func openTheirs(path string) (*os.File, error) { return openPlain(path, os.O_RDONLY) }

func openPlain(path string, flag int) (*os.File, error) {
	f, err := os.OpenFile(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New(path + " is not a plain file")
	}
	return f, nil
}

// openLockOf opens the lock file of an app in another user's home, and makes one
// when no job of that user ever has.
func openLockOf(path string) (*os.File, error) {
	f, err := openTheirs(path)
	if errors.Is(err, fs.ErrNotExist) {
		f, err = openPlain(path, os.O_RDWR|os.O_CREATE|os.O_EXCL)
		if errors.Is(err, fs.ErrExist) {
			f, err = openTheirs(path)
		}
	}
	if err == nil {
		keepToOwner(f, filepath.Dir(path))
	}
	return f, err
}

// keepToOwner sees that only the user whose folder apps is, and root, can open the
// lock file f. One that 1.16.0 made can be opened by everybody, and one that a run
// with sudo made is root's.
//
// Root does this in a folder where that user can put any file. So a file with a
// second name is left alone, and one of root's is given away only when there is
// nothing in it to read, or everybody could read it.
func keepToOwner(f *os.File, apps string) {
	info, err := f.Stat()
	if err != nil {
		return
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Nlink != 1 {
		return
	}
	mode := info.Mode().Perm()
	uid, gid := homeOwner(apps)
	if int(st.Uid) != uid {
		if st.Uid != 0 || os.Geteuid() != 0 || mode != 0o644 && info.Size() > 0 {
			return
		}
		if f.Chown(uid, gid) != nil {
			_ = f.Chmod(0o644) // or that user could not lock it at all
			return
		}
	}
	if mode != 0o600 {
		_ = f.Chmod(0o600)
	}
}

// homeOwner is the user whose <home>/.homebutler/apps this is. A run with sudo can
// have made the inner folders, which are root's then.
func homeOwner(apps string) (uid, gid int) {
	for _, dir := range []string{apps, filepath.Dir(apps), filepath.Dir(filepath.Dir(apps))} {
		if info, err := os.Stat(dir); err == nil {
			if uid, gid, ok := fileOwner(info); ok && uid != 0 {
				return uid, gid
			}
		}
	}
	return 0, 0
}
