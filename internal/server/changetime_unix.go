//go:build linux || darwin

package server

import (
	"time"

	"golang.org/x/sys/unix"
)

// fileTimes reads the file's modification time, and when it last changed: the
// later of the modification and status-change times. A copy put in place with
// its old modification time kept (cp -p, rsync -a, scp -p, tar, mv of an older
// file, Syncthing) still moves the status-change time, which no ordinary
// program can set. It follows a symlink, so a link re-pointed at an older file
// is not seen. Both are zero when the file cannot be read.
func fileTimes(path string) (mtime, changed time.Time) {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return time.Time{}, time.Time{}
	}
	mtime = time.Unix(st.Mtim.Unix())
	return mtime, later(mtime, time.Unix(st.Ctim.Unix()))
}
