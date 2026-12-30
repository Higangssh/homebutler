package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Higangssh/homebutler/internal/config"
)

// watchBackupsFor runs what watch start runs for the backups, for some hours
// from now.
func watchBackupsFor(t *testing.T, configFile string, d time.Duration) {
	t.Helper()
	loaded, err := config.Load(configFile)
	if err != nil {
		t.Fatal(err)
	}
	saved := cfg
	cfg = loaded
	defer func() { cfg = saved }()

	now := time.Now()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(now)) // the clock in here begins in 2000
		ctx, cancel := context.WithCancel(t.Context())
		watchBackups(ctx, &cfg.Notify)
		time.Sleep(d)
		cancel()
	})
}

// The whole way: a backup that fails, the record it leaves, and the message.
// What docker said can hold a password, and none of it may be in there.
func TestABackupThatFailsReachesTheChannel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	fakeDocker(t, `echo "cannot reach postgres://app:hunter2@db" >&2; exit 1`)
	got := make(chan string, 10)
	var refuse atomic.Int32 // how many messages the channel does not take
	hook := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if refuse.Add(-1) >= 0 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		got <- body["source"] + " " + body["name"] + " " + body["status"] + ": " + body["details"]
	}))
	hook.Config.SetKeepAlivesEnabled(false) // a connection left open holds up the clock of the test
	hook.Start()
	defer hook.Close()

	folder := t.TempDir()
	configFile := filepath.Join(t.TempDir(), "config.yaml")
	channel := "notify:\n  webhook:\n    url: " + hook.URL + "\n"
	writeFile(t, configFile, channel+"backup:\n  dir: "+folder+"\n")
	out, err := oneApp(t, configFile, "backup")
	if err == nil || !strings.Contains(out, "hunter2") {
		t.Fatalf("the backup did not fail as it should: %v\n%s", err, out)
	}

	// Nobody asked to be told.
	watchBackupsFor(t, configFile, 48*time.Hour)
	state := filepath.Join(home, ".homebutler", "watch", "backup-alert.json")
	if _, err := os.Stat(state); err == nil || len(got) != 0 {
		t.Errorf("without alert_after: state file %v, %d messages", err == nil, len(got))
	}

	writeFile(t, configFile, channel+"backup:\n  dir: "+folder+"\n  alert_after: 26h\n")
	// One that is kept is sent late, and not told again at the next look.
	refuse.Store(1)
	watchBackupsFor(t, configFile, 48*time.Hour)
	waiting := filepath.Join(home, ".homebutler", "notify", "waiting")
	if files, _ := filepath.Glob(filepath.Join(waiting, "*.json")); len(got) != 0 || len(files) != 1 {
		t.Fatalf("%d messages and %d kept, want 0 and 1", len(got), len(files))
	}

	// One that could not be kept either is told at a later look.
	for _, gone := range []string{filepath.Dir(waiting), state} {
		if err := os.RemoveAll(gone); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Dir(waiting), "in the way")
	refuse.Store(2)
	watchBackupsFor(t, configFile, 48*time.Hour)
	if len(got) != 1 {
		t.Fatalf("%d messages, want 1", len(got))
	}
	said := <-got
	if !strings.HasPrefix(said, "backup backup failed: The backup that started ") || !strings.Contains(said, "There is no backup in "+folder) {
		t.Errorf("told %q", said)
	}
	data, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(said+string(data), "hunter2") {
		t.Errorf("the password is in the message or the state:\n%s\n%s", said, data)
	}
}

func TestWatchStartSaysWhyNobodyIsToldAboutBackups(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	configFile := filepath.Join(dir, "config.yaml")
	for file, want := range map[string]string{
		"backup:\n  alert_after: 26h\n": "no notification channel is configured",
		"backup:\n  alert_after: 26\n":  `backup.alert_after: "26" is not an age`,
		"":                              "",
	} {
		writeFile(t, configFile, file)
		said := stderrOf(t, func() { watchBackupsFor(t, configFile, time.Hour) })
		if (said != "") != (want != "") || !strings.Contains(said, want) {
			t.Errorf("%q: said %q, want %q", file, said, want)
		}
	}
}
