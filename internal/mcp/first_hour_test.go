package mcp

import (
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/notify"
)

func TestNotifyTestWithNothingToSendThroughIsAnError(t *testing.T) {
	for want, n := range map[string]notify.ProviderConfig{
		"add one under notify: in /etc/hb.yaml": {},
		"ntfy in /etc/hb.yaml lacks a required": {Ntfy: &notify.NtfyConfig{URL: "https://ntfy.example"}},
	} {
		_, err := NewServer(&config.Config{Path: "/etc/hb.yaml", Notify: n}, "test").executeTool("notify_test", nil)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want it to say %q", err, want)
		}
	}
}
