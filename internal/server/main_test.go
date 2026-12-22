package server

import (
	"os"
	"testing"

	"github.com/Higangssh/homebutler/internal/ledger"
)

// TestMain keeps the action ledger these tests write, or read, out of the
// home directory of whoever runs them.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "homebutler-ledger-")
	if err != nil {
		panic(err)
	}
	ledger.Dir = func() (string, error) { return dir, nil }
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
