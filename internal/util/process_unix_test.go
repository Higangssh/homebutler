//go:build !windows

package util

import (
	"os"
	"testing"
)

// The kernel takes 32 bits of a process number, so 1<<32+1 was asked as 1.
func TestProcessAliveDoesNotWrapAround(t *testing.T) {
	if !ProcessAlive(os.Getpid()) || !ProcessAlive(1) {
		t.Error("a process that runs is not alive")
	}
	for _, pid := range []int64{0, -1, 1<<32 + 1, 1<<32 - 1} {
		if ProcessAlive(int(pid)) && int64(int(pid)) == pid {
			t.Errorf("%d is alive", pid)
		}
	}
}
