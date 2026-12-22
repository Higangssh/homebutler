package alerts

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/ledger"
)

// TestMain keeps the tests off this machine: no docker inspect, and records
// of deliberate restarts and actions in a directory of their own.
func TestMain(m *testing.M) {
	lastRun = func(string) (time.Time, time.Time, bool) { return time.Time{}, time.Time{}, false }
	dir, err := os.MkdirTemp("", "deliberate")
	if err != nil {
		panic(err)
	}
	deliberate.Dir = func() (string, error) { return dir, nil }
	ledger.Dir = func() (string, error) { return filepath.Join(dir, "actions"), nil }
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
