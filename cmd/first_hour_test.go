package cmd

import (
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
