package alerts

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/testhome"
)

// TestMain keeps the tests off this machine: no docker inspect or unpause, and a home of
// their own for the records of actions and deliberate restarts.
func TestMain(m *testing.M) {
	// Only the docker of dockerWith is asked, never the one of the machine.
	lastRun = func(name string) (time.Time, time.Time, bool) {
		if _, err := os.Stat(filepath.Join(fakeDockerDir(), "list")); err != nil {
			return time.Time{}, time.Time{}, false
		}
		return realLastRun(name)
	}
	resumeCutOff = func() []string { return nil }
	os.Exit(testhome.Run(m))
}
