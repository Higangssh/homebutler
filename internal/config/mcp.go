package config

import (
	"fmt"
	"regexp"
	"slices"

	"github.com/Higangssh/homebutler/internal/capability"
	"gopkg.in/yaml.v3"
)

// MCPConfig is what homebutler mcp reads for itself.
//
// Having the block at all is what turns approval on. Something wrong in it is
// therefore a problem and never "off": somebody who misspelt a key meant to be
// asked, and would otherwise find out that they were not from what the agent
// did. For the same reason there is no enabled key to leave out.
type MCPConfig struct {
	// Approval is nil when there is no such section that can be read, which
	// MCPProblems reports.
	Approval *ApprovalConfig `yaml:"approval,omitempty"`

	// problems is what is wrong with how the block is written.
	problems []Finding
}

// ApprovalConfig is who homebutler mcp asks before it changes something, and
// the bot it asks through.
type ApprovalConfig struct {
	// BotToken is a bot of its own. Telegram gives each press to one reader,
	// so one that the chat reads would lose answers.
	BotToken string `yaml:"bot_token,omitempty" json:"-" secret:"true"`
	// Approver is the Telegram user who is asked, and the only one whose
	// answer counts.
	Approver int64 `yaml:"approver,omitempty"`
	// MinRisk is the lowest tool class that is asked about. Empty is write.
	MinRisk string `yaml:"min_risk,omitempty"`
}

// Risk is min_risk with its default applied.
func (a ApprovalConfig) Risk() capability.Risk {
	if a.MinRisk == "" {
		return capability.RiskWrite
	}
	return capability.Risk(a.MinRisk)
}

var (
	botToken = regexp.MustCompile(`^([0-9]+):([A-Za-z0-9_-]{10,})$`)
	userID   = regexp.MustCompile(`^[1-9][0-9]*$`)
	// quotableKey is a key that can be repeated in a message. A token somebody
	// pasted in the place of one is not: it is longer or has a colon.
	quotableKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,23}$`)
)

// SplitBotToken takes a token as Telegram writes one apart: the bot's ID,
// which is not a secret, and the part that is. No character of that part is
// changed by going through a URL, so text that quotes a request still holds it
// as it is.
func SplitBotToken(token string) (bot, secret string, ok bool) {
	m := botToken.FindStringSubmatch(token)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// UnmarshalYAML reads the block and keeps what is wrong with it for
// MCPProblems. It never fails: a config that does not load stops every command
// and says so where an agent cannot see it. No message repeats a value, which
// can be the token in the wrong place.
func (m *MCPConfig) UnmarshalYAML(node *yaml.Node) error {
	*m = MCPConfig{}
	m.section(node, "mcp", []string{"approval"}, func(_ string, approval *yaml.Node) {
		var a ApprovalConfig
		if !m.section(approval, "mcp.approval", []string{"bot_token", "approver", "min_risk"}, a.set(m)) {
			return
		}
		m.Approval = &a
	})
	return nil
}

// set reads one key of the approval section into a.
func (a *ApprovalConfig) set(m *MCPConfig) func(string, *yaml.Node) {
	return func(key string, value *yaml.Node) {
		field := "mcp.approval." + key
		if value.Kind != yaml.ScalarNode {
			m.problem(field, fmt.Sprintf("Line %d: %s takes one value.", value.Line, key), "")
			return
		}
		if value.ShortTag() == "!!null" {
			return // the same as leaving it out
		}
		switch key {
		case "bot_token":
			a.BotToken = value.Value
		case "min_risk":
			a.MinRisk = value.Value
		case "approver":
			// Not what YAML makes of 1e9 or 0755: the ID that is asked has to
			// be the one that can be read in the file.
			if value.ShortTag() != "!!int" || !userID.MatchString(value.Value) || value.Decode(&a.Approver) != nil {
				m.problem(field, "It is not one Telegram user ID.", "A user ID is a positive whole number, written without quotes. A negative number is a group's ID.")
			}
		}
	}
}

// section calls read for each known key of node and reports the rest. It is
// false when node is not a section with something in it.
func (m *MCPConfig) section(node *yaml.Node, field string, known []string, read func(string, *yaml.Node)) bool {
	node = unalias(node)
	if node.Kind != yaml.MappingNode || len(node.Content) == 0 {
		m.problem(field, "It is there, but it is not a section with settings.",
			"Approval needs mcp.approval.bot_token and mcp.approval.approver. Remove the mcp key to turn approval off.")
		return false
	}
	seen := map[string]bool{}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, line := node.Content[i].Value, node.Content[i].Line
		switch {
		case !slices.Contains(known, key):
			name, hint := "a key", ""
			if quotableKey.MatchString(key) {
				name = "field " + key
			}
			if best, ok := closestKey(key, known); ok {
				hint = fmt.Sprintf("Did you mean %q?", best)
			}
			m.problem(field, fmt.Sprintf("Line %d: %s is not one that %s has.", line, name, field), hint)
		case seen[key]:
			m.problem(field+"."+key, fmt.Sprintf("Line %d: it is there twice.", line), "")
		default:
			seen[key] = true
			read(key, unalias(node.Content[i+1]))
		}
	}
	return true
}

// unalias is what an alias stands for.
func unalias(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode {
		return node.Alias
	}
	return node
}

func (m *MCPConfig) problem(field, message, hint string) {
	m.problems = append(m.problems, Finding{Severity: SeverityError, Field: field, Message: message, Hint: hint})
}

// bareMCP is an mcp key with nothing under it, or nil when data has no such
// key. yaml.v3 does not call UnmarshalYAML for one and leaves the field nil, as
// it does for a file that never mentions mcp.
func bareMCP(data []byte) (*MCPConfig, error) {
	var raw struct {
		MCP yaml.Node `yaml:"mcp"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	if raw.MCP.Kind == 0 {
		return nil, nil
	}
	m := &MCPConfig{}
	return m, m.UnmarshalYAML(&raw.MCP)
}

// MCPProblems lists what keeps homebutler mcp from asking for approval, as
// config validate reports it. homebutler mcp starts all the same and refuses
// what it would have to ask about, on the same list, so the two cannot
// disagree about whether a config is usable. It is empty without an mcp block.
func (c *Config) MCPProblems() []Finding {
	if c == nil || c.MCP == nil {
		return nil
	}
	out := slices.Clone(c.MCP.problems)
	add := func(field, message, hint string) {
		if !slices.ContainsFunc(out, func(f Finding) bool { return f.Field == field }) {
			out = append(out, Finding{Severity: SeverityError, Field: field, Message: message, Hint: hint})
		}
	}
	if c.Source == SourceCwd {
		// Which folder a client starts its servers in is not the owner's
		// choice, and a cloned repository could name its own approver.
		out = append(out, Finding{Severity: SeverityError, Field: "mcp",
			Message: "It is in ./homebutler.yaml, the file of whatever folder homebutler was started in, so it does not say who approves.",
			Hint:    "Move the settings to ~/.config/homebutler/config.yaml, or name the file with --config or $HOMEBUTLER_CONFIG."})
	}
	a := c.MCP.Approval
	if a == nil {
		if len(c.MCP.problems) > 0 {
			return out // which say why
		}
		add("mcp.approval", "It is not set.", "Add mcp.approval.bot_token and mcp.approval.approver, or remove the mcp key to turn approval off.")
		return out
	}

	bot, _, ok := SplitBotToken(a.BotToken)
	switch {
	case a.BotToken == "":
		add("mcp.approval.bot_token", "There is no token for a bot to ask through.", "Make a bot with @BotFather for this machine alone.")
	case !ok:
		add("mcp.approval.bot_token", "It is not a bot token.", "A token is a number, a colon, and letters, digits, _ or -, as @BotFather sends it.")
	default:
		if t := c.Notify.Telegram; t != nil {
			// The same bot with an older token is still the same bot.
			if other, _, ok := SplitBotToken(t.BotToken); t.BotToken == a.BotToken || ok && other == bot {
				add("mcp.approval.bot_token", "It is the bot of notify.telegram.bot_token, and the chat may read that one.",
					"Telegram gives each answer to one reader. Make a second bot with @BotFather.")
			}
		}
	}
	if a.Approver <= 0 {
		add("mcp.approval.approver", "There is no Telegram user to ask.", "Set the numeric user ID of the one person who approves.")
	}
	if r := a.Risk(); r != capability.RiskWrite && r != capability.RiskDestructive {
		add("mcp.approval.min_risk", "It is not a class that can be asked about.", `Valid values are "write", the default, and "destructive".`)
	}
	return out
}

func (r *ValidationResult) checkMCP(cfg *Config) {
	r.Findings = append(r.Findings, cfg.MCPProblems()...)
}
