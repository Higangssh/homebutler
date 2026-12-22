package doctor

import (
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/notify"
)

func TestApprovalThatCannotAskIsAWarning(t *testing.T) {
	const token = "7654321:AAH-not-a-real-token"
	diagnose := func(cfg *config.Config) *Result {
		t.Helper()
		r, err := Run(cfg, doctorFuncs(healthyStatus(), nil, nil, nil, nil), Options{Now: fixedNow})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	approval := func(token string) *config.MCPConfig {
		return &config.MCPConfig{Approval: &config.ApprovalConfig{BotToken: token, Approver: 5}}
	}
	for name, cfg := range map[string]*config.Config{
		"nil": nil, "no block": {}, "a block that can be used": {MCP: approval(token)},
	} {
		if got := findingsFor(diagnose(cfg), "config"); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	for name, cfg := range map[string]*config.Config{
		"an empty block":    {MCP: &config.MCPConfig{}},
		"the bot of notify": {MCP: approval(token), Notify: notify.ProviderConfig{Telegram: &notify.TelegramConfig{BotToken: token}}},
	} {
		got := findingsFor(diagnose(cfg), "config")
		if len(got) != 1 || got[0].Severity != SeverityWarn || got[0].Command != "homebutler config validate" || got[0].Tool != "config_validate" {
			t.Fatalf("%s: %+v", name, got)
		}
		if strings.Contains(got[0].Detail, "not-a-real-token") {
			t.Errorf("%s: the finding holds the token: %+v", name, got[0])
		}
	}
}
