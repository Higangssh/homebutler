// Package testhome gives a package's tests a home directory of their own.
// Everything homebutler keeps is under ~/.homebutler, and a test that acts
// through the real code would otherwise write its records of actions and
// deliberate restarts beside the ones a running watch service reads.
package testhome

import (
	"os"
	"testing"
)

// marker says HOME is already a test's, so that a test binary run again as a
// helper process keeps the HOME its parent gave it.
const marker = "HOMEBUTLER_TEST_HOME"

// Marker is what a test that builds a helper's environment itself puts in it.
const Marker = marker + "=1"

// Run is m.Run in an empty home that is removed afterwards. A package calls it
// from TestMain.
func Run(m *testing.M) int {
	if os.Getenv(marker) != "" {
		return m.Run()
	}
	home, err := os.MkdirTemp("", "homebutler-test-home-")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(home) }()
	for _, name := range []string{"HOME", "USERPROFILE"} {
		if err := os.Setenv(name, home); err != nil {
			panic(err)
		}
	}
	_ = os.Setenv(marker, "1")
	return m.Run()
}
