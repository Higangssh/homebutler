//go:build windows

package backup

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func ownerOf(os.FileInfo) (int, bool) { return 0, false }

func groupOf(os.FileInfo) (int, bool) { return 0, false }

func linkedFile(os.FileInfo) string { return "" }

func fileNumber(os.FileInfo) string { return "" }

// holdOpen says what a file or folder is. It is not kept open: that would keep
// it from being renamed, and NTFS does not give a number out twice. The number
// is read here, because os.Lstat leaves that for the first comparison, when
// nothing is at this path any more.
func holdOpen(path string) (os.FileInfo, *os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	os.SameFile(info, info)
	return info, nil, nil
}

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

var makePipe = func(string) error { return errors.ErrUnsupported }
