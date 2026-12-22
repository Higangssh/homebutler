//go:build windows

package backup

import "os"

func ownerOf(os.FileInfo) (int, bool) { return 0, false }

func groupOf(os.FileInfo) (int, bool) { return 0, false }

func sameFilesystem(_, _ os.FileInfo) bool { return true }
