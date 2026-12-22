//go:build !windows

package util

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// ProcessAlive reports whether a process with this pid exists, whoever owns it.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// SameProgram reports whether the process with this pid runs the program this
// one does, going by its name. The number of a process that has ended is given
// out again, and most often to something else. When it cannot tell it says yes.
func SameProgram(pid int) bool {
	other, own := programName(pid), programName(os.Getpid())
	return other == "" || own == "" || other == own
}

func programName(pid int) string {
	// ps is not on every Linux, and busybox's cannot be asked for one process.
	if name, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm"); err == nil {
		return strings.TrimSpace(string(name))
	}
	out, err := RunCmd("ps", "-o", "comm=", "-p", strconv.Itoa(pid))
	if err != nil {
		return ""
	}
	return filepath.Base(strings.TrimSpace(out))
}
