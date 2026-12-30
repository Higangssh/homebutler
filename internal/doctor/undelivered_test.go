package doctor

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/notify"
)

func TestAlertsThatCouldNotBeSentAreReported(t *testing.T) {
	dir, old := filepath.Join(t.TempDir(), "waiting"), notify.Dir
	t.Cleanup(func() { notify.Dir = old })
	notify.Dir = func() (string, error) { return dir, nil }
	// For a user of the chat: this package has no other way to keep one
	// without sending it.
	keep := func() {
		t.Helper()
		if err := notify.KeepFor(1002, notify.Event{Name: "web", Status: "critical", Time: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	keep()
	cfg := &config.Config{}
	cfg.Notify.Telegram = &notify.TelegramConfig{BotToken: "SECRET"}
	cfg.Chat = config.ChatConfig{Enabled: true, AllowedUsers: []int64{1002}}
	check := func(cfg *config.Config, after time.Duration) []Finding {
		r := &Result{}
		checkUndelivered(r, cfg, time.Now().Add(after))
		return r.Findings
	}

	if got := check(cfg, 5*time.Minute); len(got) != 0 {
		t.Errorf("after 5 minutes: %+v", got)
	}
	got := check(cfg, 11*time.Minute)
	if len(got) != 1 || got[0].Severity != SeverityWarn || got[0].Category != "notifications" || got[0].Tool != "notify_test" ||
		got[0].Title != "1 alert could not be sent through telegram" || !strings.HasPrefix(got[0].Detail, "It is from ") || strings.Contains(got[0].Detail, "SECRET") {
		t.Errorf("after 11 minutes: %+v", got)
	}
	keep()
	if got := check(cfg, 11*time.Minute); len(got) != 1 || got[0].Title != "2 alerts could not be sent through telegram" {
		t.Errorf("two of them: %+v", got)
	}

	// Nothing the config can still send, nothing to put right.
	other := &config.Config{}
	other.Notify.Ntfy = &notify.NtfyConfig{URL: "https://ntfy.example", Topic: "x"}
	left := *cfg
	left.Chat.AllowedUsers = []int64{1001}
	for name, cfg := range map[string]*config.Config{"another channel": other, "a user who was taken off": &left, "no config": nil} {
		if got := check(cfg, 11*time.Minute); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
