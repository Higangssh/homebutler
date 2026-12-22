package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/config"
)

// The dashboard has no screen for the mcp block. A save about something else
// leaves it as it is, and no answer holds its token.
func TestTheDashboardKeepsTheMCPBlockToItself(t *testing.T) {
	const secret = "AAH-not-a-real-token"
	const block = "mcp:\n  # who approves\n  approval:\n    bot_token: \"7654321:" + secret + "\"\n    approver: 123456789\n"
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(testConfigFile+block), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadResolved(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(cfg, "127.0.0.1", 8080)
	srv.SetToken("test-token")

	var answers strings.Builder
	put := func(route, fields string, code int) string {
		t.Helper()
		w := do(t, srv, "PUT", route, fmt.Sprintf(`{"revision":%q,%s}`, currentRevision(t, srv), fields))
		answers.WriteString(w.Body.String())
		if w.Code != code {
			t.Fatalf("%s: %d %s", route, w.Code, w.Body)
		}
		return w.Body.String()
	}
	put("/api/config/alerts", `"cpu":77`, http.StatusOK)
	put("/api/config/chat", `"enabled":false`, http.StatusOK)
	// The one save that would break it: the chat's bot cannot also be this one.
	if got := put("/api/config/notify", `"channels":{"telegram":{"values":{"chat_id":"1"},"secrets":{"bot_token":{"value":"7654321:`+secret+`"}}}}`,
		http.StatusBadRequest); !strings.Contains(got, "mcp.approval.bot_token") {
		t.Errorf("refused without saying why: %s", got)
	}
	answers.WriteString(do(t, srv, "GET", "/api/config", "").Body.String())

	if data, _ := os.ReadFile(path); !strings.Contains(string(data), block) || !strings.Contains(string(data), "cpu: 77") {
		t.Errorf("saved as\n%s", data)
	}
	if strings.Contains(answers.String(), secret) {
		t.Errorf("the dashboard was sent the token:\n%s", answers.String())
	}
	// Edited on the disk, it is read again.
	data, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), "cpu: 77", "cpu: 66", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if do(t, srv, "GET", "/api/config", ""); srv.config().Alerts.CPU != 66 || srv.config().Source != config.SourceFlag {
		t.Errorf("read again: cpu %v, from %q", srv.config().Alerts.CPU, srv.config().Source)
	}
	if got := srv.config(); got.MCP == nil || got.Source != config.SourceFlag || len(got.MCPProblems()) != 0 {
		t.Errorf("after a save the server holds %+v, from %q", got.MCP, got.Source)
	}
}
