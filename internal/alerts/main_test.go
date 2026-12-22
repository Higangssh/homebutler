package alerts

import (
	"os"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/testhome"
)

// TestMain keeps the tests off this machine: no docker inspect or unpause, and a home of
// their own for the records of actions and deliberate restarts.
func TestMain(m *testing.M) {
	lastRun = func(string) (time.Time, time.Time, bool) { return time.Time{}, time.Time{}, false }
	resumeCutOff = func() []string { return nil }
	os.Exit(testhome.Run(m))
}
