package config

import (
	"os"
	"testing"
)

// TestMain points HOME at an empty directory. A save checks for
// ~/.homebutler/alerts.yaml, and a developer's own file there would otherwise
// decide whether these tests pass.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "homebutler-config-test-home-")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("HOME", home)
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
