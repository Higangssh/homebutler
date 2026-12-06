package cmd

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/chat"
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
	done, _ := startWatchChat(t.Context(), chat.DefaultAPIURL)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("a chat that cannot start left watch start waiting on it")
	}
}

// A panic in the chat outside any one update must not end watch start: an
// unrecovered panic in any goroutine takes the whole process, monitors and
// all.
func TestAChatPanicDoesNotReachWatchStart(t *testing.T) {
	returned := make(chan struct{})
	go func() {
		defer close(returned)
		runChat(t.Context(), func(context.Context) error { panic("the chat fell over") })
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("runChat did not return after the panic")
	}
}

// The plain Telegram line is skipped only where the chat already sends the
// alert: a chat_id that is one of the allowed users' private chats.
func TestChatCoversTelegram(t *testing.T) {
	for chatID, want := range map[string]bool{
		"1001":        true,
		" 1001 ":      true,
		"1002":        false,
		"-1001234567": false,
		"@channel":    false,
		"":            false,
	} {
		c := &config.Config{
			Notify: notify.ProviderConfig{Telegram: &notify.TelegramConfig{BotToken: "123:abc", ChatID: chatID}},
			Chat:   config.ChatConfig{Enabled: true, AllowedUsers: []int64{1001}},
		}
		if got := chatCoversTelegram(c); got != want {
			t.Errorf("chat_id %q: %v, want %v", chatID, got, want)
		}
	}
	if chatCoversTelegram(&config.Config{Chat: config.ChatConfig{AllowedUsers: []int64{1001}}}) {
		t.Error("no notify.telegram block covered")
	}
}
