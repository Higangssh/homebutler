package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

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

func (r *ValidationResult) checkChat(cfg *Config) {
	for _, f := range cfg.ChatProblems() {
		r.add(f.Severity, f.Field, f.Message, f.Hint)
	}
}
