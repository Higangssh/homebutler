//go:build windows

package backup

import (
	"os"

	"golang.org/x/sys/windows"
)

func ownerOf(os.FileInfo) (int, bool) { return 0, false }

func groupOf(os.FileInfo) (int, bool) { return 0, false }

func linkedFile(os.FileInfo) string { return "" }

func sameFilesystem(_, _ os.FileInfo) bool { return true }

// freeBytes is the room a folder's disk has for this user.
func freeBytes(dir string) (int64, error) {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var free uint64
	err = windows.GetDiskFreeSpaceEx(name, &free, nil, nil)
	return int64(free), err
}
