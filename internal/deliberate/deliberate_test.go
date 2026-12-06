package deliberate

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func useTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	saved := Dir
	Dir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { Dir = saved })
	return dir
}

func TestARestartHomebutlerPerformedIsKnownForItsWindowOnly(t *testing.T) {
	useTempDir(t)
	before := time.Now()
	done := Begin("restart", "nginx")
	mid := time.Now()
	done()
	end := time.Now()

	for name, at := range map[string]time.Time{
		"during":          mid,
		"at the end":      end,
		"just after":      end.Add(5 * time.Second),
		"a moment before": before.Add(-time.Second),
	} {
		if action, ok := During("nginx", at); !ok || action != "restart" {
			t.Errorf("%s: %q %v; want restart", name, action, ok)
		}
	}
	for name, at := range map[string]time.Time{
		"a minute later": end.Add(time.Minute),
		"well before":    before.Add(-time.Minute),
	} {
		if _, ok := During("nginx", at); ok {
			t.Errorf("%s counted as asked for: a crash then is a crash", name)
		}
	}
	if _, ok := During("redis", mid); ok {
		t.Error("another container counted as asked for")
	}
}

// An action that never wrote its end is still bounded.
func TestAnUnfinishedActionIsBounded(t *testing.T) {
	useTempDir(t)
	_ = Begin("restart", "nginx")
	if _, ok := During("nginx", time.Now().Add(30*time.Second)); !ok {
		t.Error("a restart still running did not count")
	}
	if _, ok := During("nginx", time.Now().Add(10*time.Minute)); ok {
		t.Error("an unfinished record counted for ever")
	}
}

// A name that is not a container name writes nothing anywhere.
func TestUnsafeNamesAreNotRecorded(t *testing.T) {
	dir := useTempDir(t)
	for _, name := range []string{"../escape", ".hidden", "a/b", ""} {
		Begin("restart", name)()
		if _, ok := During(name, time.Now()); ok {
			t.Errorf("%q counted", name)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("wrote %v", entries)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escape.json")); err == nil {
		t.Error("a name escaped the directory")
	}
}
