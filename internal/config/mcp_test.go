package config

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/capability"
	"gopkg.in/yaml.v3"
)

const (
	mcpToken  = "7654321:AAH-not-a-real-token"
	mcpSecret = "AAH-not-a-real-token"
	goodMCP   = "mcp:\n  approval:\n    bot_token: \"" + mcpToken + "\"\n    approver: 123456789\n"
)

func writeMCP(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Load, which homebutler mcp starts on, and Validate, which the owner is told
// to run, have to say the same about every file.
func mcpProblems(t *testing.T, path string) (*Config, []Finding) {
	t.Helper()
	cfg, err := LoadResolved(path)
	if err != nil {
		t.Fatalf("a problem in the mcp block stopped the config from loading: %v", err)
	}
	problems := cfg.MCPProblems()
	var reported []Finding
	for _, f := range Validate(path).Findings {
		// A warning is about a key called mcp somewhere else.
		if f.Severity == SeverityError && f.Field == "mcp" || strings.HasPrefix(f.Field, "mcp.") {
			reported = append(reported, f)
		}
	}
	if !slices.Equal(problems, reported) {
		t.Errorf("startup and config validate disagree:\n%+v\n%+v", problems, reported)
	}
	return cfg, problems
}

func TestMCPBlockThatCanBeUsed(t *testing.T) {
	for name, tt := range map[string]struct {
		yaml string
		risk capability.Risk
	}{
		"the default asks from write on": {goodMCP, capability.RiskWrite},
		"write":                          {goodMCP + "    min_risk: write\n", capability.RiskWrite},
		"destructive":                    {goodMCP + "    min_risk: destructive\n", capability.RiskDestructive},
		"nothing after min_risk":         {goodMCP + "    min_risk:\n", capability.RiskWrite},
		"another bot for notify":         {goodMCP + "notify:\n  telegram: {bot_token: \"1234:AAH-not-a-real-token\", chat_id: \"1\"}\n", capability.RiskWrite},
		"an alias": {"mcp:\n  approval:\n    bot_token: &t \"" + mcpToken + "\"\n    approver: 123456789\n    min_risk: &r destructive\n" +
			"backup_dir: *r\n", capability.RiskDestructive},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, problems := mcpProblems(t, writeMCP(t, tt.yaml))
			if len(problems) != 0 {
				t.Fatalf("problems: %+v", problems)
			}
			a := cfg.MCP.Approval
			if a.BotToken != mcpToken || a.Approver != 123456789 || a.Risk() != tt.risk {
				t.Errorf("read as %+v, asking from %s", a, a.Risk())
			}
		})
	}
}

func TestNoMCPKeyIsNoApproval(t *testing.T) {
	for _, content := range []string{"", "servers: []\n", "chat:\n  mcp: x\n", "# mcp:\n"} {
		cfg, problems := mcpProblems(t, writeMCP(t, content))
		if cfg.MCP != nil || len(problems) != 0 {
			t.Errorf("%q: %+v, %+v", content, cfg.MCP, problems)
		}
	}
}

// Each of these was written by somebody who wants to be asked.
func TestEveryMistakeInTheMCPBlockIsAProblem(t *testing.T) {
	approval := func(lines ...string) string { return "mcp:\n  approval:\n    " + strings.Join(lines, "\n    ") + "\n" }
	token, approver := `bot_token: "`+mcpToken+`"`, "approver: 123456789"
	for name, tt := range map[string]struct {
		yaml  string
		field string
	}{
		"a bare mcp":                      {"mcp:\n", "mcp"},
		"a bare mcp between others":       {"servers: []\nmcp:\nalerts: {cpu: 80}\n", "mcp"},
		"mcp null":                        {"mcp: null\n", "mcp"},
		"mcp ~ quoted key":                {"\"mcp\": ~\n", "mcp"},
		"mcp from a merge key":            {"wake: &w []\nbackup: &b {mcp: }\n<<: *b\n", "mcp"},
		"mcp yes":                         {"mcp: yes\n", "mcp"},
		"mcp false":                       {"mcp: false\n", "mcp"},
		"mcp empty":                       {"mcp: {}\n", "mcp"},
		"mcp a list":                      {"mcp:\n  - approval: {}\n", "mcp"},
		"mcp the token":                   {"mcp: " + mcpToken + "\n", "mcp"},
		"approval misspelt":               {"mcp:\n  aproval:\n    " + token + "\n    " + approver + "\n", "mcp"},
		"approval left out":               {"mcp:\n  " + token + "\n  " + approver + "\n", "mcp"},
		"another key beside approval":     {goodMCP + "  enabled: false\n", "mcp"},
		"a bare approval":                 {"mcp:\n  approval:\n", "mcp.approval"},
		"approval yes":                    {"mcp:\n  approval: yes\n", "mcp.approval"},
		"approval the token":              {"mcp:\n  approval: " + mcpToken + "\n", "mcp.approval"},
		"approval twice":                  {goodMCP + "  approval: {}\n", "mcp.approval"},
		"no token":                        {approval(approver), "mcp.approval.bot_token"},
		"an empty token":                  {approval(`bot_token: ""`, approver), "mcp.approval.bot_token"},
		"a token with nothing after it":   {approval("bot_token:", approver), "mcp.approval.bot_token"},
		"not a token":                     {approval("bot_token: "+mcpSecret, approver), "mcp.approval.bot_token"},
		"a token with a space":            {approval(`bot_token: "`+mcpToken+` "`, approver), "mcp.approval.bot_token"},
		"a list of tokens":                {approval("bot_token: ["+mcpToken+"]", approver), "mcp.approval.bot_token"},
		"token misspelt":                  {approval(`bot_tokn: "`+mcpToken+`"`, approver), "mcp.approval.bot_token"},
		"the token as a key":              {approval(token, approver, `"`+mcpToken+`": x`), "mcp.approval"},
		"the secret part as a key":        {approval(token, approver, mcpSecret+"0123456789: x"), "mcp.approval"},
		"no approver":                     {approval(token), "mcp.approval.approver"},
		"approver 0":                      {approval(token, "approver: 0"), "mcp.approval.approver"},
		"a group":                         {approval(token, "approver: -100123"), "mcp.approval.approver"},
		"a quoted approver":               {approval(token, `approver: "123456789"`), "mcp.approval.approver"},
		"an approver that is a name":      {approval(token, "approver: alice"), "mcp.approval.approver"},
		"an approver YAML reads as octal": {approval(token, "approver: 0123456"), "mcp.approval.approver"},
		"an approver with an exponent":    {approval(token, "approver: 1.0e9"), "mcp.approval.approver"},
		"an approver too long to be one":  {approval(token, "approver: 99999999999999999999"), "mcp.approval.approver"},
		"two approvers":                   {approval(token, "approver: [1, 2]"), "mcp.approval.approver"},
		"approver twice":                  {approval(token, approver, "approver: 5"), "mcp.approval.approver"},
		"min_risk read":                   {goodMCP + "    min_risk: read\n", "mcp.approval.min_risk"},
		"min_risk misspelt":               {goodMCP + "    min_risk: distructive\n", "mcp.approval.min_risk"},
		"min_risk the token":              {goodMCP + "    min_risk: " + mcpToken + "\n", "mcp.approval.min_risk"},
		"min_risk key misspelt":           {goodMCP + "    minrisk: destructive\n", "mcp.approval"},
		"enabled":                         {goodMCP + "    enabled: false\n", "mcp.approval"},
		"the bot of notify":               {goodMCP + "notify:\n  telegram: {bot_token: \"" + mcpToken + "\", chat_id: \"1\"}\n", "mcp.approval.bot_token"},
		"the bot of notify, older token":  {goodMCP + "notify:\n  telegram: {bot_token: \"7654321:BBH-an-older-token\", chat_id: \"1\"}\n", "mcp.approval.bot_token"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, problems := mcpProblems(t, writeMCP(t, tt.yaml))
			if cfg.MCP == nil {
				t.Fatal("read as approval that is off")
			}
			if !slices.ContainsFunc(problems, func(f Finding) bool { return f.Field == tt.field && f.Severity == SeverityError }) {
				t.Errorf("no problem with %s: %+v", tt.field, problems)
			}
			for _, f := range problems {
				if strings.Contains(f.Field+f.Message+f.Hint, mcpSecret) {
					t.Errorf("a problem repeats the token: %+v", f)
				}
			}
		})
	}
}

func TestMCPBlockFromTheWorkingDirectory(t *testing.T) {
	path := writeMCP(t, goodMCP)
	dir := t.TempDir()
	if err := os.Rename(path, filepath.Join(dir, "homebutler.yaml")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	t.Setenv("HOMEBUTLER_CONFIG", "")
	if _, problems := mcpProblems(t, ""); len(problems) != 1 || problems[0].Field != "mcp" || !strings.Contains(problems[0].Message, "./homebutler.yaml") {
		t.Errorf("a file that any folder can bring said who approves: %+v", problems)
	}
	// Somebody who names the file has chosen it.
	if _, problems := mcpProblems(t, "homebutler.yaml"); len(problems) != 0 {
		t.Errorf("--config homebutler.yaml: %+v", problems)
	}
	t.Setenv("HOMEBUTLER_CONFIG", "homebutler.yaml")
	if _, problems := mcpProblems(t, ""); len(problems) != 0 {
		t.Errorf("$HOMEBUTLER_CONFIG: %+v", problems)
	}
}

func TestMCPTokenIsASecretOfTheFile(t *testing.T) {
	if !hasSecrets(&Config{MCP: &MCPConfig{Approval: &ApprovalConfig{BotToken: mcpToken}}}) {
		t.Fatal("the approval bot's token does not count as a secret")
	}
	if runtime.GOOS == "windows" {
		t.Skip("permission bits are not enforced the same way on Windows")
	}
	path := writeMCP(t, goodMCP)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadResolved(path); err == nil || !strings.Contains(err.Error(), "chmod 600") || strings.Contains(err.Error(), mcpSecret) {
		t.Errorf("a config that others can read the token in: %v", err)
	}
	if cfg, err := LoadForDiagnosis(path); err != nil || cfg.Source != SourceFlag {
		t.Errorf("doctor cannot read it: %v", err)
	}
	if r := Validate(path); r.Valid {
		t.Error("config validate passes it")
	}
}

func TestValidateSaysWhatTheMCPBlockDoes(t *testing.T) {
	for content, want := range map[string]string{
		"servers: []\n":                       "not set",
		"mcp:\n":                              "has a problem · homebutler mcp refuses to change anything",
		goodMCP:                               "asks on Telegram before write and destructive tools",
		goodMCP + "    min_risk: destructive": "asks on Telegram before destructive tools",
	} {
		r := Validate(writeMCP(t, content))
		i := slices.IndexFunc(r.Sections, func(s Section) bool { return s.Name == "mcp" })
		if i < 0 || r.Sections[i].Summary != want {
			t.Errorf("%q: %+v, want %q", content, r.Sections, want)
		}
		if strings.Contains(FormatValidation(r), mcpSecret) {
			t.Error("config validate prints the token")
		}
	}
}

// init adds servers by writing the config it loaded back.
func TestMCPBlockSurvivesBeingWrittenBack(t *testing.T) {
	for _, content := range []string{goodMCP + "    min_risk: destructive\n", "mcp:\n", "mcp:\n  aproval: {}\n"} {
		cfg, before := mcpProblems(t, writeMCP(t, content))
		data, err := yaml.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		back, after := mcpProblems(t, writeMCP(t, string(data)))
		if back.MCP == nil || (len(before) == 0) != (len(after) == 0) {
			t.Errorf("%q came back as\n%s", content, data)
		}
		if len(before) == 0 && *back.MCP.Approval != *cfg.MCP.Approval {
			t.Errorf("%+v came back as %+v", cfg.MCP.Approval, back.MCP.Approval)
		}
	}
}

func TestSaveKeepsTheMCPBlock(t *testing.T) {
	const block = "mcp: # who approves\n  approval:\n    approver: 123456789 # me\n    bot_token: '" + mcpToken + "'\n"
	save := func(path string) error {
		rev, err := ReadRevision(path)
		if err != nil {
			t.Fatal(err)
		}
		cpu, enabled := 77.0, false
		return Save(path, rev, Patch{Alerts: &AlertsPatch{CPU: &cpu}, Chat: &ChatPatch{Enabled: &enabled}})
	}
	for _, content := range []string{block, "alerts:\n  cpu: 80\n" + block + "wake: []\n"} {
		path := writeMCP(t, content)
		if err := save(path); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(path)
		if !strings.Contains(string(data), block) {
			t.Errorf("saved as\n%s", data)
		}
		if cfg, problems := mcpProblems(t, path); len(problems) != 0 || cfg.Alerts.CPU != 77 {
			t.Errorf("read back as %+v with %+v", cfg, problems)
		}
	}

	// As with any other error in the file, the owner corrects it first.
	path := writeMCP(t, "mcp:\n")
	if err := save(path); err == nil || !strings.Contains(err.Error(), "refusing to save: mcp:") {
		t.Errorf("saved over a block with a problem: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "mcp:\n" {
		t.Errorf("the file is now\n%s", data)
	}
}
