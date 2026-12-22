package update

import (
	"io/fs"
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

// lockedBy names the flag that keeps a file from being moved or removed, and what
// takes it off.
func lockedBy(_ string, info fs.FileInfo) (flag, off string) {
	switch flags := statOf(info).Flags; {
	case flags&(unix.UF_IMMUTABLE|unix.SF_IMMUTABLE) != 0:
		return "immutable", "chflags nouchg,noschg"
	case flags&(unix.UF_APPEND|unix.SF_APPEND) != 0:
		return "append-only", "chflags nouappnd,nosappnd"
	}
	return "", ""
}
