package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/mcp"
)

// The bot token goes to this address, and whoever answers there says who
// pressed Approve.
func TestAPIURLIsLoopbackOnly(t *testing.T) {
	for _, raw := range []string{"", "http://127.0.0.1:8081", "http://127.0.0.1:8081/", "http://[::1]:8081"} {
		if err := checkTestAPI(raw); err != nil {
			t.Errorf("%q: %v", raw, err)
		}
	}
	for _, raw := range []string{
		"https://api.telegram.org", "http://192.168.0.4:8081", "http://10.0.0.1", "http://0.0.0.0:8081", "http://example.com",
		"http://localhost:8081", "http://localhost.example.com", "http://127.0.0.1.example.com", "http://127.0.0.1@example.com",
		"http://user@127.0.0.1:8081", "127.0.0.1:8081", "ftp://127.0.0.1", "http://", "::", " ",
	} {
		if checkTestAPI(raw) == nil {
			t.Errorf("%q is taken for an address on this computer", raw)
		}
	}
	cmd := newMCPCmd()
	cmd.SetArgs([]string{"--api-url", "http://10.0.0.1"})
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Errorf("homebutler mcp took it: %v", err)
	}
	if !cmd.Flags().Lookup("api-url").Hidden {
		t.Error("--api-url is offered in the help")
	}
}

// Only a build made for a test has another time to answer in.
func TestTheTimeToAnswerIsNotSet(t *testing.T) {
	if answerWithin != "" {
		t.Errorf("answerWithin = %q", answerWithin)
	}
}

func TestApprovalIsAnnouncedInOneLine(t *testing.T) {
	const token = "7654321:AAH-not-a-real-token"
	good := func(risk string) *config.Config {
		return &config.Config{Path: "c.yaml", MCP: &config.MCPConfig{Approval: &config.ApprovalConfig{BotToken: token, Approver: 5, MinRisk: risk}}}
	}
	for name, tt := range map[string]struct {
		cfg      *config.Config
		required bool
		want     string
	}{
		"off":         {&config.Config{}, false, ""},
		"write":       {good(""), false, "approval: write and destructive tools run only after the owner approves them on Telegram\n"},
		"destructive": {good("destructive"), true, "approval: destructive tools run only after the owner approves them on Telegram\n"},
		"a problem": {&config.Config{Path: "c.yaml", MCP: &config.MCPConfig{}}, false,
			"approval: every write and destructive tool is refused: its settings in c.yaml cannot be used (mcp.approval: It is not set)\n"},
		"missing": {&config.Config{Path: "c.yaml"}, true,
			"approval: every write and destructive tool is refused: this server was started with --require-approval but c.yaml has no mcp.approval block\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var log bytes.Buffer
			if err := setApproval(mcp.NewServer(tt.cfg, "test"), tt.cfg, tt.required, "", &log); err != nil {
				t.Fatal(err)
			}
			if log.String() != tt.want {
				t.Errorf("stderr: %q, want %q", log.String(), tt.want)
			}
		})
	}
}
