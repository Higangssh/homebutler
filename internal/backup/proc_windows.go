//go:build windows

package backup

import (
	"os"
	"os/exec"
	"syscall"
)

func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func ownerOf(os.FileInfo) (int, bool) { return 0, false }

func groupOf(os.FileInfo) (int, bool) { return 0, false }

func sameFilesystem(_, _ os.FileInfo) bool { return true }
