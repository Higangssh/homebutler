//go:build !windows

package ledger

import (
	"errors"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/Higangssh/homebutler/internal/util"
)

// access(2)'s bits.
const (
	canRead  = 4
	canWrite = 2
	canEnter = 1
)

// remedy finds what under dir this user is locked out of, and says whose it
// is and the command that puts it right. Nothing is changed here: a run as
// root cannot tell a home it was lent from one it is meant to use.
func remedy(dir string) string {
	parent := canEnter
	if _, err := os.Lstat(dir); err != nil {
		parent |= canWrite // dir is still to be made
	}
	for _, c := range []struct {
		path string
		need int
	}{
		{filepath.Dir(dir), parent},
		{dir, canEnter | canWrite},
		{filepath.Join(dir, lockName), canRead | canWrite},
		{filepath.Join(dir, fileName), canRead | canWrite},
		{filepath.Join(dir, fileName+".1"), canRead},
	} {
		info, err := os.Lstat(c.path)
		if err != nil || syscall.Access(c.path, uint32(c.need)) == nil {
			continue
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return ""
		}
		owner, me := int(st.Uid), os.Geteuid()
		if owner == me {
			mode := "u+rw "
			if info.IsDir() {
				mode = "u+rwx "
			}
			return c.path + " belongs to " + userName(owner) + " without the permission needed; run: chmod " + mode + util.ShellQuote(c.path)
		}
		// What made one file here as somebody else may have made the rest.
		// Only this directory is taken whole: ~/.homebutler also holds app
		// data that belongs to the user an app runs as.
		give := "sudo chown -R " + userName(me) + " " + util.ShellQuote(dir)
		if c.path == filepath.Dir(dir) {
			own := "sudo chown " + userName(me) + " " + util.ShellQuote(c.path)
			// Whether dir is there cannot be seen from outside when this one
			// is closed, and then it is most likely as closed itself.
			if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
				give = own
			} else {
				give = own + " && " + give
			}
		}
		return c.path + " belongs to " + userName(owner) + "; run: " + give
	}
	return ""
}

func userName(uid int) string {
	if u, err := user.LookupId(strconv.Itoa(uid)); err == nil {
		return u.Username
	}
	return strconv.Itoa(uid)
}
