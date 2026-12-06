package config

import (
	"encoding/json"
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
		{"a digest at a time of day", Config{Notify: notify.ProviderConfig{Telegram: token}, Chat: ChatConfig{Enabled: true, AllowedUsers: []int64{42}, Digest: &ChatDigestConfig{At: "08:00"}}}, nil},
		{"a digest at 7:30", Config{Notify: notify.ProviderConfig{Telegram: token}, Chat: ChatConfig{Enabled: true, AllowedUsers: []int64{42}, Digest: &ChatDigestConfig{At: "7:30"}}}, nil},
		{"a digest at 24:00", Config{Notify: notify.ProviderConfig{Telegram: token}, Chat: ChatConfig{Enabled: true, AllowedUsers: []int64{42}, Digest: &ChatDigestConfig{At: "24:00"}}}, []string{"chat.digest.at"}},
		{"a digest at 8am", Config{Notify: notify.ProviderConfig{Telegram: token}, Chat: ChatConfig{Enabled: true, AllowedUsers: []int64{42}, Digest: &ChatDigestConfig{At: "8am"}}}, []string{"chat.digest.at"}},
		{"a digest with no time", Config{Chat: ChatConfig{Digest: &ChatDigestConfig{}}}, []string{"chat.digest.at"}},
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

func TestChatModelProblems(t *testing.T) {
	cases := []struct {
		name   string
		model  ChatModelConfig
		fields []string
	}{
		{"anthropic", ChatModelConfig{Provider: "anthropic", Model: "claude-opus-5-5", APIKey: "k"}, nil},
		{"ollama", ChatModelConfig{Provider: "openai-compatible", Model: "qwen3", BaseURL: "http://127.0.0.1:11434/v1"}, nil},
		{"no provider", ChatModelConfig{Model: "m"}, []string{"chat.model.provider"}},
		{"unknown provider", ChatModelConfig{Provider: "gemini", Model: "m"}, []string{"chat.model.provider"}},
		{"no model", ChatModelConfig{Provider: "openai", APIKey: "k"}, []string{"chat.model.model"}},
		{"hosted without a key", ChatModelConfig{Provider: "openai", Model: "m"}, []string{"chat.model.api_key"}},
		{"compatible without a url", ChatModelConfig{Provider: "openai-compatible", Model: "m"}, []string{"chat.model.base_url"}},
		{"not a url", ChatModelConfig{Provider: "openai-compatible", Model: "m", BaseURL: "ollama:11434"}, []string{"chat.model.base_url"}},
		{"a key in the clear", ChatModelConfig{Provider: "anthropic", Model: "m", APIKey: "k", BaseURL: "http://proxy.example.com"}, []string{"chat.model.base_url"}},
		{"a key over http on the LAN", ChatModelConfig{Provider: "openai-compatible", Model: "m", APIKey: "k", BaseURL: "http://192.168.1.20:8000/v1"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.model
			cfg := Config{Chat: ChatConfig{Model: &m}}
			var fields []string
			for _, f := range cfg.ChatProblems() {
				fields = append(fields, f.Field)
			}
			if strings.Join(fields, ",") != strings.Join(tc.fields, ",") {
				t.Errorf("fields %v, want %v", fields, tc.fields)
			}
		})
	}
}

// Whether a model may read container logs. Only an address that cannot be
// anywhere else counts as local without saying so.
func TestChatModelIsLocal(t *testing.T) {
	yes, no := true, false
	cases := []struct {
		model ChatModelConfig
		want  bool
	}{
		{ChatModelConfig{Provider: "openai-compatible", BaseURL: "http://127.0.0.1:11434/v1"}, true},
		{ChatModelConfig{Provider: "openai-compatible", BaseURL: "http://localhost:8080/v1"}, true},
		{ChatModelConfig{Provider: "openai-compatible", BaseURL: "http://[::1]:8080/v1"}, true},
		{ChatModelConfig{Provider: "openai-compatible", BaseURL: "http://192.168.1.20:8000/v1"}, true},
		{ChatModelConfig{Provider: "openai-compatible", BaseURL: "http://10.0.0.5/v1"}, true},
		{ChatModelConfig{Provider: "openai-compatible", BaseURL: "http://ollama.lan/v1"}, false},
		{ChatModelConfig{Provider: "openai-compatible", BaseURL: "https://api.together.xyz/v1"}, false},
		{ChatModelConfig{Provider: "openai-compatible", BaseURL: "http://192.168.1.20:4000", Local: &no}, false},
		{ChatModelConfig{Provider: "anthropic"}, false},
		{ChatModelConfig{Provider: "openai", BaseURL: "http://10.0.0.5:4000/v1"}, false},
		{ChatModelConfig{Provider: "openai", BaseURL: "https://gateway.example.com/v1", Local: &yes}, true},
	}
	for _, tc := range cases {
		if got := tc.model.IsLocal(); got != tc.want {
			t.Errorf("%s %s local=%v: IsLocal %v, want %v", tc.model.Provider, tc.model.BaseURL, tc.model.Local, got, tc.want)
		}
	}
}

// api_key is a credential like bot_token: it makes the config subject to
// the 0600 rule, and is never serialized.
func TestChatModelKeyIsASecret(t *testing.T) {
	cfg := &Config{Chat: ChatConfig{Model: &ChatModelConfig{Provider: "anthropic", Model: "m", APIKey: "sk-ant-secret"}}}
	if !hasSecrets(cfg) {
		t.Error("a config holding chat.model.api_key is not treated as holding a secret")
	}
	b, err := json.Marshal(cfg.Chat.Model)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "sk-ant-secret") {
		t.Errorf("the key was serialized: %s", b)
	}
}

func TestValidateChecksAlertsSustain(t *testing.T) {
	for value, bad := range map[string]bool{`"90s"`: false, `"0s"`: false, `"a minute"`: true, `"-1m"`: true} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte("alerts:\n  sustain: "+value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, f := range Validate(path).Findings {
			if f.Field == "alerts.sustain" && f.Severity == SeverityError {
				found = true
			}
		}
		if found != bad {
			t.Errorf("sustain %s: error %v, want %v", value, found, bad)
		}
	}
}
