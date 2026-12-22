//go:build !windows

package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/Higangssh/homebutler/internal/util"
)

// ownerOf is the uid that owns a file.
func ownerOf(info os.FileInfo) (int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Uid), true
}

// groupOf is the gid of a file.
func groupOf(info os.FileInfo) (int, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(st.Gid), true
}

// linkedFile is the same for all names of a file that has several, and empty for
// one that has not.
func linkedFile(info os.FileInfo) string {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Nlink < 2 {
		return ""
	}
	return fmt.Sprint(st.Dev, ":", st.Ino)
}

// fileNumber is the same for one file or folder wherever this kernel has it
// mounted, and is what stat prints for %d:%i.
func fileNumber(info os.FileInfo) string {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	return fmt.Sprint(st.Dev, ":", st.Ino)
}

// holdOpen says what a file or folder is, and keeps it open. A filesystem gives
// the number of a deleted one to the next one made, ext4 at once, so that
// os.SameFile takes a replacement for the original; it can't while the original
// is open. One that this user may not read is known by its number alone.
func holdOpen(path string) (os.FileInfo, *os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return info, nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return info, nil, nil
	}
	return info, f, nil
}

// sameFilesystem reports whether two files are on one device.
func sameFilesystem(a, b os.FileInfo) bool {
	x, ok1 := a.Sys().(*syscall.Stat_t)
	y, ok2 := b.Sys().(*syscall.Stat_t)
	return !ok1 || !ok2 || x.Dev == y.Dev
}

// freeBytes is the room a folder's disk has for this user. df is asked because
// every system this runs on but Windows has it, and says it in one form with -P.
func freeBytes(dir string) (int64, error) {
	out, err := util.RunCmdContext(context.Background(), cleanupTimeout, "df", "-Pk", dir)
	if err != nil {
		return 0, err
	}
	lines := strings.Split(out.Stdout, "\n")
	// The device's name can have spaces in it. The numbers come after it, the
	// free one before the percentage.
	col := strings.Fields(lines[len(lines)-1])
	at := slices.IndexFunc(col, func(s string) bool { return strings.HasSuffix(s, "%") })
	if at < 1 {
		return 0, errors.New("df gave no answer that can be read")
	}
	kb, err := strconv.ParseInt(col[at-1], 10, 64)
	return kb * 1024, err
}

// makePipe makes a named pipe that only its owner can use yet. A test replaces it.
var makePipe = func(path string) error { return syscall.Mkfifo(path, 0o600) }
