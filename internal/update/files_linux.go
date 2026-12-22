package update

import (
	"errors"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// cloneFile is left to io.Copy here: copy_file_range shares the blocks where the
// filesystem can.
func cloneFile(string, string) error { return errors.ErrUnsupported }

func timesOf(st *syscall.Stat_t) (atime, mtime unix.Timespec) {
	return unix.Timespec(st.Atim), unix.Timespec(st.Mtim)
}

// flushDisk writes out everything on the disk that holds dir.
func flushDisk(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return unix.Syncfs(int(d.Fd()))
}

// mountPoints lists where filesystems are mounted. A folder that is bound from
// elsewhere on the same disk has its parent's device number, and shows only here.
func mountPoints() []string {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	var out []string
	for line := range strings.Lines(string(data)) {
		if f := strings.Fields(line); len(f) > 4 {
			out = append(out, unescape.Replace(f[4]))
		}
	}
	return out
}
