package notify

import (
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// sinceBoot is which run of the machine this is and how long it has run. A
// Raspberry Pi has no clock of its own: it starts with the time of its last
// shutdown and jumps when it reaches a time server, and this does not jump
// with it. Not /proc/uptime, which in a Proxmox container is the container's.
func sinceBoot() (id string, up time.Duration) {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	var ts unix.Timespec
	if err != nil || unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts) != nil {
		return "", 0
	}
	return strings.TrimSpace(string(data)), time.Duration(ts.Nano())
}
