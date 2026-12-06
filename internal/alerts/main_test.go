package alerts

import (
	"os"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
)

// TestMain keeps the tests off this machine: no docker inspect, and records
// of deliberate restarts in a directory of their own.
func TestMain(m *testing.M) {
	lastRun = func(string) (time.Time, time.Time, bool) { return time.Time{}, time.Time{}, false }
	dir, err := os.MkdirTemp("", "deliberate")
	if err != nil {
		panic(err)
	}
	deliberate.Dir = func() (string, error) { return dir, nil }
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
