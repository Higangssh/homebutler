package service

import (
	"time"

	"golang.org/x/sys/unix"
)

// processStart is when pid started, from the kernel's process table, to the
// microsecond. Zero when it cannot be read.
func processStart(pid int) time.Time {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || kp.Proc.P_starttime.Sec <= 0 {
		return time.Time{}
	}
	return time.Unix(kp.Proc.P_starttime.Sec, int64(kp.Proc.P_starttime.Usec)*1000)
}
