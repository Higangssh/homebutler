package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/Higangssh/homebutler/internal/notify"
)

// actionCalls is a request for every route that changes something which gets
// as far as trying: the path's own value, and the body.
var actionCalls = map[string]struct{ path, body string }{
	"docker_restart":         {"web", `{}`},
	"docker_stop":            {"web", `{"confirm":true}`},
	"wake":                   {"nas", `{}`},
	"watch_check":            {"", `{}`},
	"watch_add":              {"", `{"container":"web"}`},
	"watch_remove":           {"web", `{}`},
	"notify_test":            {"", `{}`},
	"backup_create":          {"", `{"service":"web"}`},
	"backup_drill":           {"", `{"app":"uptime-kuma"}`},
	"backup_restore":         {"", `{"archive":"/nonexistent/b.tar.gz","confirm_name":"/nonexistent/b.tar.gz"}`},
	"install_app":            {"uptime-kuma", `{}`},
	"install_uninstall":      {"uptime-kuma", `{}`},
	"install_purge":          {"uptime-kuma", `{"confirm_name":"uptime-kuma"}`},
	"proxmox_guest_start":    {"100", `{"node":"pve1","type":"qemu"}`},
	"proxmox_guest_reboot":   {"100", `{"node":"pve1","type":"qemu"}`},
	"proxmox_guest_shutdown": {"100", `{"node":"pve1","type":"qemu","confirm":true}`},
}

// harmlessConfig is a machine where nothing a route does reaches anything
// real; see the same helper in internal/mcp.
func harmlessConfig(t *testing.T) *config.Config {
	t.Helper()
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	dir := filepath.Join(home, "ledger")
	old := ledger.Dir
	ledger.Dir = func() (string, error) { return dir, nil }
	oldInstall, oldUninstall, oldPurge, oldPre := installApp, uninstallApp, purgeApp, preCheckApp
	t.Cleanup(func() {
		ledger.Dir = old
		installApp, uninstallApp, purgeApp, preCheckApp = oldInstall, oldUninstall, oldPurge, oldPre
	})
	installApp = func(install.App, install.InstallOptions) (install.Carryover, error) { return install.Carryover{}, nil }
	uninstallApp = func(string) (install.Carryover, error) { return install.Carryover{}, nil }
	purgeApp = func(string) (install.PurgeResult, error) { return install.PurgeResult{}, nil }
	preCheckApp = func(install.App, string) []string { return nil }

	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":"UPID:pve1:1:2:3:qmstart:100:power@pve:"}`))
	}))
	t.Cleanup(pve.Close)
	u, err := url.Parse(pve.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(hook.Close)
	return &config.Config{
		Wake:   []config.WakeTarget{{Name: "nas", MAC: "aa:bb:cc:dd:ee:ff", Broadcast: "127.0.0.1"}},
		Notify: notify.ProviderConfig{Webhook: &notify.WebhookConfig{URL: hook.URL}},
		Proxmox: []config.ProxmoxConfig{{
			Name: "pve", Host: u.Hostname(), Port: port, Insecure: true,
			TokenID: "monitoring@pve!readonly", Token: "t", ActionTokenID: "power@pve!actions", ActionToken: "t",
		}},
	}
}

func send(s *Server, c capability.Capability, value, body string) *httptest.ResponseRecorder {
	path := c.HTTP.Path
	if i := strings.Index(path, "{"); i >= 0 {
		j := strings.Index(path, "}")
		path = path[:i] + value + path[j+1:]
	}
	r := httptest.NewRequest(c.HTTP.Method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func recordedActions(t *testing.T) []ledger.Record {
	t.Helper()
	h, err := ledger.Read(0)
	if err != nil {
		t.Fatal(err)
	}
	return h.Actions
}

func TestEveryWriteRouteLeavesOneRecord(t *testing.T) {
	for _, c := range capability.Registry {
		name := c.Tool.Name
		if c.Risk == capability.RiskRead || !c.Exposed() || !ledger.Records(name) {
			continue
		}
		t.Run(name, func(t *testing.T) {
			call, ok := actionCalls[name]
			if !ok {
				t.Fatal("add a request that reaches this route's effect to actionCalls")
			}
			s := New(harmlessConfig(t), "127.0.0.1", 8080)
			s.SetToken("secret")
			w := send(s, c, call.path, call.body)
			got := recordedActions(t)
			if len(got) != 1 {
				t.Fatalf("%d records, want 1 (answered %d %s)", len(got), w.Code, w.Body)
			}
			if a := got[0]; a.Tool != name || a.Via != ledger.ViaDashboard || a.Result == ledger.ResultUnfinished {
				t.Errorf("%+v", a)
			}
			if call.path != "" && !strings.HasSuffix(got[0].Target, call.path) {
				t.Errorf("target %q does not name %s", got[0].Target, call.path)
			}
		})
	}
}

// A request without its token or its confirmation is not an action, and
// neither is anything a demo dashboard answers.
func TestARefusedOrDemoRequestLeavesNoRecord(t *testing.T) {
	cfg := harmlessConfig(t)
	s := New(cfg, "127.0.0.1", 8080)
	s.SetToken("secret")
	demo := New(cfg, "127.0.0.1", 8080, true)
	demo.SetToken("secret")
	for _, c := range capability.Registry {
		if c.Risk == capability.RiskRead || !c.Exposed() {
			continue
		}
		call := actionCalls[c.Tool.Name]
		send(demo, c, call.path, call.body)
		if c.HTTP.Protection != capability.ProtectionToken {
			if w := send(s, c, call.path, `{"archive":"x"}`); w.Code != http.StatusBadRequest {
				t.Errorf("%s without its confirmation answered %d", c.Tool.Name, w.Code)
			}
		}
	}
	if got := recordedActions(t); len(got) != 0 {
		t.Errorf("recorded %+v", got)
	}
}
