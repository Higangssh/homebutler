package doctor

import (
	"path/filepath"
	"slices"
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
	// For a user of the chat: it takes nobody to send it to.
	keep := func() {
		t.Helper()
		done, _ := notify.Hold(1002, notify.Event{Name: "web", Status: "critical", Time: time.Now()})
		if err := done(false); err != nil {
			t.Fatal(err)
		}
	}
	keep()
	cfg := &config.Config{}
	cfg.Notify.Telegram = &notify.TelegramConfig{BotToken: "SECRET", ChatID: "1001"}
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
	r, err := Run(cfg, doctorFuncs(healthyStatus(), nil, nil, nil, nil), Options{Now: time.Now().Add(11 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(r.Findings, func(f Finding) bool { return f.Title == got[0].Title }) {
		t.Errorf("doctor itself does not say it: %+v", r.Findings)
	}
	// Enough for the chat, and notify test would only complain about chat_id.
	cfg.Notify.Telegram.ChatID = ""
	if got := check(cfg, 11*time.Minute); len(got) != 1 || got[0].Command != "" || !strings.Contains(got[0].Action, "The log of homebutler watch start") {
		t.Errorf("without a chat_id: %+v", got)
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
	off := *cfg
	off.Chat.Enabled = false
	for name, cfg := range map[string]*config.Config{"another channel": other, "a user who was taken off": &left, "the chat switched off": &off, "no config": nil} {
		if got := check(cfg, 11*time.Minute); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
