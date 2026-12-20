//go:build !linux && !darwin

package server

import (
	"os"
	"time"
)

// fileTimes is the file's modification time twice where there is no
// status-change time to read; no watch service is supervised on these systems
// anyway.
func fileTimes(path string) (mtime, changed time.Time) {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}, time.Time{}
	}
	return info.ModTime(), info.ModTime()
}
