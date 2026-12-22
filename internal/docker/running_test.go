package docker

import (
	"strings"
	"testing"
	"time"
)

// Only a container whose status is running has a run for an action to end.
// One restarting in a policy's backoff is not, though .State.Running says so.
func TestRunsFrom(t *testing.T) {
	at := "2026-12-06T09:00:00.123456789Z"
	want, _ := time.Parse(time.RFC3339Nano, at)
	for out, running := range map[string]bool{
		"running|" + at:    true,
		"restarting|" + at: false,
		"paused|" + at:     false,
		"exited|" + at:     false,
		"running|garbage":  false,
		"":                 false,
	} {
		got, last := runsFrom(out + "\n")
		if running && !got.Equal(want) || !running && !got.IsZero() {
			t.Errorf("%q: %v", out, got)
		}
		if known := strings.HasSuffix(out, at); known != last.Equal(want) {
			t.Errorf("%q: the last run %v", out, last)
		}
	}
}
