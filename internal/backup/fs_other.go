//go:build !linux

package backup

// mountPoints is only readable as a list on Linux. Elsewhere a mount point is
// told by its device number.
func mountPoints() []string { return nil }

func flushFilesystem(string) {}
