package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
)

// ChatConfig is the two-way Telegram chat (#434). It reuses
// notify.telegram.bot_token rather than taking a token of its own: one bot,
// already kept under the 0600 rule that bot_token is tagged for.
//
// A bot token is not who may use the chat. Anyone can find a bot and message
// it, so allowed_users is required and has no default that lets anyone in.
type ChatConfig struct {
	Enabled bool `yaml:"enabled,omitempty"`
	// AllowedUsers are Telegram user IDs. A message or a button press from
	// anyone else is ignored and written to the audit log.
	AllowedUsers []int64 `yaml:"allowed_users,omitempty"`
	// MaxRisk is the highest tool class the chat offers, enforced by the
	// same gate as mcp --max-risk. Empty means read.
	MaxRisk string `yaml:"max_risk,omitempty"`
	// AuditLog is the append-only JSON lines file every request goes to.
	// Empty means ~/.homebutler/chat/audit.jsonl.
	AuditLog string `yaml:"audit_log,omitempty"`
	// Model answers messages that are not commands. Without it the chat
	// answers commands only, as it always has.
	Model *ChatModelConfig `yaml:"model,omitempty"`
	// Digest sends the allowed users a summary once a day. Without it no
	// digest is sent.
	Digest *ChatDigestConfig `yaml:"digest,omitempty"`
}

// ChatDigestConfig is the daily digest: what changed and what needs
// attention, built from report, doctor and watch history.
type ChatDigestConfig struct {
	// At is the local time of day it is sent, as HH:MM on a 24-hour clock.
	At string `yaml:"at,omitempty"`
}

// DigestTime reads at as hours and minutes past midnight. ok is false when
// it is not a time of day.
func (d ChatDigestConfig) DigestTime() (hour, minute int, ok bool) {
	t, err := time.Parse("15:04", strings.TrimSpace(d.At))
	if err != nil {
		return 0, 0, false
	}
	return t.Hour(), t.Minute(), true
}

// The providers chat.model.provider accepts.
const (
	ProviderAnthropic        = "anthropic"
	ProviderOpenAI           = "openai"
	ProviderOpenAICompatible = "openai-compatible"
)

// ChatModelConfig is the model that answers questions in plain words. It
// only words what the tools return and picks which one to call; anything it
// calls above read is a proposal a person approves.
type ChatModelConfig struct {
	// Provider is anthropic, openai, or openai-compatible for any server
	// speaking OpenAI's chat completions API: Ollama, llama.cpp, vLLM.
	Provider string `yaml:"provider,omitempty"`
	// Model is the provider's model ID.
	Model string `yaml:"model,omitempty"`
	// APIKey is the provider's key. Kept like bot_token: it makes the
	// config subject to the 0600 rule, and is never logged or serialized.
	APIKey string `yaml:"api_key,omitempty" json:"-" secret:"true"`
	// BaseURL is the API's address. anthropic and openai have a default;
	// openai-compatible needs one.
	BaseURL string `yaml:"base_url,omitempty"`
	// Local says whether the endpoint is on hardware you control, which is
	// what decides whether it may read container logs. Unset, an
	// openai-compatible base_url at localhost or a loopback, private or
	// link-local IP address is local, and everything else is hosted.
	Local *bool `yaml:"local,omitempty"`
}

// IsLocal is whether the model may be sent what a hosted one is not.
//
// anthropic and openai are hosted unless local is set: a base_url for them
// is most often a proxy in front of the provider, at whatever address. A
// host name other than localhost is hosted too, because what it resolves to
// can change after this was decided.
func (m ChatModelConfig) IsLocal() bool {
	if m.Local != nil {
		return *m.Local
	}
	if m.Provider != ProviderOpenAICompatible {
		return false
	}
	return LocalAddress(m.BaseURL)
}

// LocalAddress reports whether a URL's host is this machine or a private
// network: localhost, or a loopback, private or link-local IP address.
func LocalAddress(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	host := u.Hostname()
	// ASCII only: EqualFold folds ſ (U+017F) to s and K (U+212A) to k, so
	// "localhoſt" would otherwise pass, while a resolver treats it as some
	// other name.
	for i := 0; i < len(host); i++ {
		if host[i] >= 0x80 {
			return false
		}
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// Risk is max_risk with its default applied.
func (c ChatConfig) Risk() capability.Risk {
	if c.MaxRisk == "" {
		return capability.RiskRead
	}
	return capability.Risk(c.MaxRisk)
}

// AuditLogPath is audit_log with ~ expanded and its default applied.
func (c ChatConfig) AuditLogPath() string {
	if c.AuditLog != "" {
		return expandHome(c.AuditLog)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".homebutler", "chat", "audit.jsonl")
	}
	return filepath.Join(home, ".homebutler", "chat", "audit.jsonl")
}

// ChatProblems lists what keeps the chat from starting, as config validate
// reports it. Starting the chat refuses on the same list, so the two cannot
// disagree about whether a config is usable.
func (c *Config) ChatProblems() []Finding {
	chat := c.Chat
	var out []Finding
	add := func(field, message, hint string) {
		out = append(out, Finding{Severity: SeverityError, Field: field, Message: message, Hint: hint})
	}

	if chat.MaxRisk != "" && !slices.Contains(capability.Risks(), capability.Risk(chat.MaxRisk)) {
		add("chat.max_risk", fmt.Sprintf("Unknown value %q.", chat.MaxRisk),
			`Valid values are "read", "write" and "destructive".`)
	}
	for i, id := range chat.AllowedUsers {
		if id <= 0 {
			// Group and channel chat IDs are negative. A user ID never is,
			// and a chat ID here would let nobody in while looking right.
			add(fmt.Sprintf("chat.allowed_users[%d]", i),
				fmt.Sprintf("%d is not a Telegram user ID.", id),
				"User IDs are positive. A negative number is a group's chat ID; list the people in it instead.")
		}
	}
	if chat.Model != nil {
		out = append(out, chat.Model.problems()...)
	}
	if d := chat.Digest; d != nil {
		if _, _, ok := d.DigestTime(); !ok {
			msg := fmt.Sprintf("%q is not a time of day.", d.At)
			if strings.TrimSpace(d.At) == "" {
				msg = "No time to send the digest at."
			}
			add("chat.digest.at", msg, `Use HH:MM on a 24-hour clock, in this machine's local time, such as "08:00". Remove the digest block to send none.`)
		}
	}
	if !chat.Enabled {
		return out
	}
	if len(chat.AllowedUsers) == 0 {
		add("chat.allowed_users",
			"Chat is enabled but allowed_users is empty, so it will not start.",
			"List the Telegram user IDs that may use the chat. Anyone can find a bot and message it, so there is no default.")
	}
	if c.Notify.Telegram == nil || c.Notify.Telegram.BotToken == "" {
		add("notify.telegram.bot_token",
			"Chat is enabled but there is no notify.telegram.bot_token for it to answer through.",
			"The chat uses the bot notify.telegram already sends alerts with.")
	}
	return out
}

func (m ChatModelConfig) problems() []Finding {
	var out []Finding
	add := func(field, message, hint string) {
		out = append(out, Finding{Severity: SeverityError, Field: "chat.model." + field, Message: message, Hint: hint})
	}
	switch m.Provider {
	case ProviderAnthropic, ProviderOpenAI, ProviderOpenAICompatible:
	case "":
		add("provider", "No provider, so the chat would not know how to ask the model.",
			`Use "anthropic", "openai", or "openai-compatible" for Ollama, llama.cpp, vLLM and the like.`)
	default:
		add("provider", fmt.Sprintf("Unknown provider %q.", m.Provider),
			`Valid values are "anthropic", "openai" and "openai-compatible".`)
	}
	if m.Model == "" {
		add("model", "No model ID.", "Name the model the provider should answer with.")
	}
	if m.APIKey == "" && (m.Provider == ProviderAnthropic || m.Provider == ProviderOpenAI) {
		add("api_key", fmt.Sprintf("%s needs an api_key.", m.Provider),
			"It is kept like bot_token: the config file has to be mode 0600.")
	}
	if m.BaseURL == "" && m.Provider == ProviderOpenAICompatible {
		add("base_url", "openai-compatible needs a base_url.", "For Ollama on this machine: http://127.0.0.1:11434/v1")
	}
	if m.BaseURL != "" {
		u, err := url.Parse(m.BaseURL)
		switch {
		case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
			add("base_url", "Not an http or https URL.", "")
		case u.Scheme == "http" && m.APIKey != "" && !LocalAddress(m.BaseURL):
			// The key would cross a network nobody here controls in the clear.
			add("base_url", "The api_key would be sent over plain http to an address that is not local.", "Use https.")
		}
	}
	return out
}

func (r *ValidationResult) checkChat(cfg *Config) {
	for _, f := range cfg.ChatProblems() {
		r.add(f.Severity, f.Field, f.Message, f.Hint)
	}
}
