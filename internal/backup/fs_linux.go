package backup

import (
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// mountPoints lists where filesystems are mounted, as this process sees them.
// A bind mount of a folder on the same disk is only visible here: its device
// number is its parent's, and renaming it fails all the same.
func mountPoints() []string {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	var points []string
	for _, line := range strings.Split(string(data), "\n") {
		if fields := strings.Fields(line); len(fields) > 4 {
			points = append(points, unescapeMount(fields[4]))
		}
	}
	return points
}

// unescapeMount undoes the octal escapes mountinfo writes for a space, a tab,
// a newline and a backslash.
func unescapeMount(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// flushFilesystem writes out what is still in memory for the filesystem that
// holds path, so a power cut after the swap does not find empty files.
func flushFilesystem(path string) {
	if f, err := os.Open(path); err == nil {
		_ = unix.Syncfs(int(f.Fd()))
		f.Close()
	}
}
