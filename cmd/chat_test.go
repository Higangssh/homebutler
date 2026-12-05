package cmd

import (
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/notify"
)

func TestChatRefusesToStartWithoutAllowedUsers(t *testing.T) {
	c := &config.Config{
		Notify: notify.ProviderConfig{Telegram: &notify.TelegramConfig{BotToken: "123:abc"}},
		Chat:   config.ChatConfig{Enabled: true},
	}
	_, err := newChatBot(c, "", "", false, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "chat.allowed_users") {
		t.Fatalf("want a refusal naming chat.allowed_users, got %v", err)
	}
	if strings.Contains(err.Error(), "123:abc") {
		t.Fatalf("the refusal carried the token: %v", err)
	}
}

func TestChatRefusesWhenNotEnabled(t *testing.T) {
	c := &config.Config{
		Notify: notify.ProviderConfig{Telegram: &notify.TelegramConfig{BotToken: "123:abc"}},
		Chat:   config.ChatConfig{AllowedUsers: []int64{42}},
	}
	_, err := newChatBot(c, "", "", false, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "chat.enabled") {
		t.Fatalf("want a refusal naming chat.enabled, got %v", err)
	}
}

// watch start keeps its monitors when the chat cannot start: the refusal is a
// warning, and the channel watch start waits on at shutdown is already closed.
func TestWatchStartCarriesOnWithoutAChatThatCannotStart(t *testing.T) {
	saved := cfg
	t.Cleanup(func() { cfg = saved })
	cfg = &config.Config{
		Notify: notify.ProviderConfig{Telegram: &notify.TelegramConfig{BotToken: "123:abc"}},
		Chat:   config.ChatConfig{Enabled: true, AuditLog: filepath.Join(t.TempDir(), "audit.jsonl")},
	}
	done := startWatchChat(t.Context())
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("a chat that cannot start left watch start waiting on it")
	}
}
