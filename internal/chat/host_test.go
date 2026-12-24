package chat

import (
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/mcp"
	"github.com/Higangssh/homebutler/internal/watch"
)

func TestWhatTheChatSendsUnaskedSaysWhichMachine(t *testing.T) {
	b := &Bot{host: "homelab", ttl: time.Minute}
	if got := string(b.alertHeadline(watch.Incident{Container: "web", Kind: "docker"}, alertFlapping)); !strings.HasPrefix(got, "🔁 <b>homelab: web is flapping</b>") {
		t.Errorf("alert: %q", got)
	}
	ask := func(args map[string]any) string {
		return string(b.proposalText(&approval{call: mcp.Call{Tool: "docker_restart", Risk: capability.RiskWrite, Args: args}, command: "/restart web"}))
	}
	if got := ask(map[string]any{"name": "web"}); !strings.Contains(got, "<b>Runs on:</b> homelab") {
		t.Errorf("proposal: %q", got)
	}
	// It runs on the server the arguments name.
	if got := ask(map[string]any{"name": "web", "server": "nas"}); strings.Contains(got, "homelab") {
		t.Errorf("proposal for another server: %q", got)
	}
}
