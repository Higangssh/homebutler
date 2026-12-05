package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/notify"
)

func TestChatProblems(t *testing.T) {
	token := &notify.TelegramConfig{BotToken: "123:abc"}
	cases := []struct {
		name   string
		cfg    Config
		fields []string
	}{
		{"off and empty", Config{}, nil},
		{"on and complete", Config{Notify: notify.ProviderConfig{Telegram: token}, Chat: ChatConfig{Enabled: true, AllowedUsers: []int64{42}}}, nil},
		{"on with nobody allowed", Config{Notify: notify.ProviderConfig{Telegram: token}, Chat: ChatConfig{Enabled: true}}, []string{"chat.allowed_users"}},
		{"on with no bot", Config{Chat: ChatConfig{Enabled: true, AllowedUsers: []int64{42}}}, []string{"notify.telegram.bot_token"}},
		{"a group chat id as a user", Config{Notify: notify.ProviderConfig{Telegram: token}, Chat: ChatConfig{Enabled: true, AllowedUsers: []int64{42, -100123}}}, []string{"chat.allowed_users[1]"}},
		{"a ceiling that is not a class", Config{Notify: notify.ProviderConfig{Telegram: token}, Chat: ChatConfig{Enabled: true, AllowedUsers: []int64{42}, MaxRisk: "admin"}}, []string{"chat.max_risk"}},
		// Off, the block is still checked for values that are wrong in any
		// state, so turning it on later does not surprise anyone.
		{"off with a bad ceiling", Config{Chat: ChatConfig{MaxRisk: "admin"}}, []string{"chat.max_risk"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.cfg.ChatProblems()
			var fields []string
			for _, f := range got {
				if f.Severity != SeverityError {
					t.Errorf("%s is %s; a chat that will not start is an error", f.Field, f.Severity)
				}
				fields = append(fields, f.Field)
			}
			if strings.Join(fields, ",") != strings.Join(tc.fields, ",") {
				t.Errorf("fields %v, want %v", fields, tc.fields)
			}
		})
	}
}

func TestChatDefaults(t *testing.T) {
	var c ChatConfig
	if c.Risk() != capability.RiskRead {
		t.Errorf("default max_risk is %s, want read", c.Risk())
	}
	home, _ := os.UserHomeDir()
	if got, want := c.AuditLogPath(), filepath.Join(home, ".homebutler", "chat", "audit.jsonl"); got != want {
		t.Errorf("default audit log %s, want %s", got, want)
	}
	c.AuditLog = "~/logs/chat.jsonl"
	if got, want := c.AuditLogPath(), filepath.Join(home, "logs", "chat.jsonl"); got != want {
		t.Errorf("audit log %s, want %s", got, want)
	}
}

func TestValidateReportsAChatThatWillNotStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	data := `notify:
  telegram:
    bot_token: "123:abc"
    chat_id: "42"
chat:
  enabled: true
`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	r := Validate(path)
	if r.Valid {
		t.Fatal("a chat with nobody allowed validated")
	}
	found := false
	for _, f := range r.Findings {
		if f.Field == "chat.allowed_users" && f.Severity == SeverityError {
			found = true
		}
		if strings.Contains(f.Message, "not found") && strings.Contains(f.Field, "chat") {
			t.Errorf("chat reported as an unknown key: %+v", f)
		}
	}
	if !found {
		t.Errorf("no allowed_users error in %+v", r.Findings)
	}
	for _, s := range r.Sections {
		if s.Name == "chat" && (!s.Present || !strings.Contains(s.Summary, "0 allowed users")) {
			t.Errorf("chat section: %+v", s)
		}
	}
}
