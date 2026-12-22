package cmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/testhome"
)

func TestBackupPausesUnlessToldNotTo(t *testing.T) {
	pauses := testhome.OneAppDocker(t)
	dir := t.TempDir()
	config := filepath.Join(dir, "config.yaml")
	for _, tc := range []struct {
		config string
		flags  []string
		want   string
	}{
		{"", nil, "pause c1, unpause c1"},
		{"", []string{"--no-pause"}, ""},
		{"backup:\n  pause: false\n", nil, ""},
	} {
		if err := os.WriteFile(config, []byte(tc.config), 0o600); err != nil {
			t.Fatal(err)
		}
		args := append([]string{"backup", "--to", dir}, tc.flags...)
		if out, err := oneApp(t, config, args...); err != nil || strings.Contains(out, "Paused:   app-web-1 for ") != (tc.want != "") {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		if got := pauses(); got != tc.want {
			t.Errorf("config %q, flags %q: docker was told %q, want %q", tc.config, tc.flags, got, tc.want)
		}
	}
}

func TestWatchCheckResumesWhatAKilledBackupLeftPaused(t *testing.T) {
	pauses := testhome.OneAppDocker(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	note := filepath.Join(home, ".homebutler", "watch", "deliberate", "hold-app-web-1.json")
	writeFile(t, note, `{"by":"backup","pid":1073741824,"run":"2026-12-01T00:00:00Z","at":"2026-12-22T03:00:00Z","paused":true,"confirmed":true}`)
	config := filepath.Join(home, "config.yaml")
	writeFile(t, config, "")
	out, err := oneApp(t, config, "watch", "check")
	if err != nil || !strings.Contains(out, "app-web-1 had been left paused") || pauses() != "unpause c1" {
		t.Errorf("%v\n%s", err, out)
	}
	if _, err := os.Stat(note); err == nil {
		t.Error("the note is still there")
	}
}

// oneApp runs homebutler against the docker testhome.OneAppDocker put on PATH.
func oneApp(t *testing.T, config string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestHelperCommand$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), testhome.Marker, "HOMEBUTLER_TEST_COMMAND=1", "HOMEBUTLER_CONFIG="+config)
	out, err := cmd.CombinedOutput()
	return string(out), err
}
