package cmd

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withConfig makes yaml the config file the next command reads.
func withConfig(t *testing.T, yaml string) string {
	t.Helper()
	savedPath, savedCfg := cfgPath, cfg
	t.Cleanup(func() { cfgPath, cfg = savedPath, savedCfg })
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfgPath = filepath.Join(home, "hb.yaml")
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

// A channel without all its keys sends nothing, and the test of it ended like
// one that had worked.
func TestNotifyTestWithNothingToSendThroughSaysWhereToGo(t *testing.T) {
	for name, tt := range map[string]struct{ yaml, want string }{
		"no channel":        {"alerts:\n  cpu: 90\n", "https://docs.homebutler.dev/monitoring/notifications"},
		"half a channel":    {"notify:\n  telegram:\n    chat_id: \"1\"\n", "homebutler config validate names it"},
		"rules, no channel": {"alerts:\n  rules:\n    - name: cpu\n      metric: cpu\n      threshold: 90\n      action: notify\n", "add one under notify:"},
	} {
		t.Run(name, func(t *testing.T) {
			path := withConfig(t, tt.yaml)
			cmd := newNotifyTestCmd()
			cmd.SetArgs(nil)
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v", err)
			}
		})
	}
}

// The name goes from the config file to every place that sends.
func TestNotificationsUseTheNameOfTheLocalServer(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Header.Get("Title") }))
	defer srv.Close()
	const servers = "servers:\n  - name: nas\n    host: 10.0.0.2\n  - name: homelab\n    local: true\n"
	channel := "notify:\n  ntfy:\n    url: " + srv.URL + "\n    topic: x\n"
	send := func(args ...string) string {
		got = ""
		cmd := newNotifyTestCmd()
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		return got
	}

	withConfig(t, servers+channel)
	if send(); got != "homebutler on homelab: test-notification triggered" {
		t.Errorf("title = %q", got)
	}

	// The channel in a legacy alerts file, which lists no servers.
	path := withConfig(t, servers)
	legacy := filepath.Join(filepath.Dir(path), "alerts.yaml")
	if err := os.WriteFile(legacy, []byte("rules: []\n"+channel), 0o600); err != nil {
		t.Fatal(err)
	}
	if send("--alerts-config", legacy); got != "homebutler on homelab: test-notification triggered" {
		t.Errorf("legacy title = %q", got)
	}
}
