package update

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// cloneFile makes a copy that shares its blocks with the original, on APFS.
func cloneFile(from, to string) error { return unix.Clonefile(from, to, unix.CLONE_NOFOLLOW) }

func timesOf(st *syscall.Stat_t) (atime, mtime unix.Timespec) {
	return unix.Timespec(st.Atimespec), unix.Timespec(st.Mtimespec)
}

func flushDisk(string) error { unix.Sync(); return nil }

func mountPoints() []string { return nil }
