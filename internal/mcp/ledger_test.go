package mcp

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/Higangssh/homebutler/internal/notify"
	"github.com/Higangssh/homebutler/internal/testhome"
	"github.com/Higangssh/homebutler/internal/update"
)

// actionArgs is a call for every tool that changes something which gets as
// far as trying. A capability added later fails TestEveryWriteLeavesOneRecord
// until it has one.
var actionArgs = map[string]map[string]any{
	"docker_restart":         {"name": "web"},
	"docker_stop":            {"name": "web"},
	"wake":                   {"target": "aa:bb:cc:dd:ee:ff", "broadcast": "127.0.0.1"},
	"watch_add":              {"container": "web"},
	"watch_remove":           {"container": "web"},
	"notify_test":            {},
	"backup_create":          {"service": "web"},
	"backup_drill":           {"app": "uptime-kuma"},
	"backup_restore":         {"archive": "/nonexistent/backup.tar.gz"},
	"install_app":            {"app": "uptime-kuma"},
	"install_uninstall":      {"app": "uptime-kuma"},
	"install_purge":          {"app": "uptime-kuma"},
	"install_update":         {"app": "uptime-kuma"},
	"proxmox_guest_start":    {"endpoint": "pve", "node": "pve1", "type": "qemu", "vmid": float64(100), "confirm": true},
	"proxmox_guest_reboot":   {"endpoint": "pve", "node": "pve1", "type": "qemu", "vmid": float64(100), "confirm": true},
	"proxmox_guest_shutdown": {"endpoint": "pve", "node": "pve1", "type": "qemu", "vmid": float64(100), "confirm": true},
}

// harmless is a machine where nothing a tool does reaches anything real: a
// home of its own, a docker that says yes and does nothing, and stubs for
// what installs.
func harmless(t *testing.T) *Server {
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
	oldInstall, oldUninstall, oldPurge, oldPre, oldUpdate := installApp, uninstallApp, purgeApp, preCheckApp, updateApp
	t.Cleanup(func() {
		ledger.Dir = old
		installApp, uninstallApp, purgeApp, preCheckApp, updateApp = oldInstall, oldUninstall, oldPurge, oldPre, oldUpdate
	})
	installApp = func(install.App, install.InstallOptions) (install.Carryover, error) { return install.Carryover{}, nil }
	uninstallApp = func(string) (install.Carryover, error) { return install.Carryover{}, nil }
	purgeApp = func(string) (install.PurgeResult, error) { return install.PurgeResult{}, nil }
	preCheckApp = func(install.App, string) []string { return nil }
	updateApp = func(_ context.Context, app string, opts update.Options) update.Result {
		if opts.DryRun {
			return update.Result{App: app, Status: update.Available}
		}
		opts.Begin()
		return update.Result{App: app, Status: update.Updated}
	}

	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":"UPID:pve1:1:2:3:qmstart:100:power@pve:"}`))
	}))
	t.Cleanup(pve.Close)
	s := testProxmoxMCPServerWithAction(t, pve.URL)
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(hook.Close)
	s.cfg.Notify.Webhook = &notify.WebhookConfig{URL: hook.URL}
	return s
}

func recordedActions(t *testing.T) []ledger.Record {
	t.Helper()
	h, err := ledger.Read(0)
	if err != nil {
		t.Fatal(err)
	}
	return h.Actions
}

func TestEveryWriteLeavesOneRecord(t *testing.T) {
	for _, c := range capability.Registry {
		name := c.Tool.Name
		if c.Risk == capability.RiskRead || !ledger.Records(name) {
			continue
		}
		t.Run(name, func(t *testing.T) {
			args, ok := actionArgs[name]
			if !ok {
				t.Fatal("add a call that reaches this tool's effect to actionArgs")
			}
			s := harmless(t)
			_, err := s.executeTool(name, args)
			got := recordedActions(t)
			if len(got) != 1 {
				t.Fatalf("%d records, want 1 (the call said %v)", len(got), err)
			}
			a := got[0]
			if a.Tool != name || a.Via != ledger.ViaMCP || a.Result == ledger.ResultUnfinished {
				t.Errorf("%+v", a)
			}
			if (a.Result == ledger.ResultOK) != (err == nil) {
				t.Errorf("result %s, and the call said %v", a.Result, err)
			}
			for arg := range a.Args {
				if _, sent := args[arg]; !sent {
					t.Errorf("recorded %s, which was not sent", arg)
				}
			}
		})
	}
}

func TestDemoModeRecordsNothing(t *testing.T) {
	harmless(t)
	s := NewServer(&config.Config{}, "dev", true)
	for name, args := range actionArgs {
		_, _ = s.executeTool(name, args)
	}
	if got := recordedActions(t); len(got) != 0 {
		t.Errorf("demo mode recorded %+v", got)
	}
}

func rpc(t *testing.T, s *Server, lines ...string) {
	t.Helper()
	s.in, s.out = strings.NewReader(strings.Join(lines, "\n")+"\n"), io.Discard
	if err := s.Run(); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

// What was refused was not performed, and neither was a read or the one tool
// left out by name.
func TestARefusedCallIsNotAnAction(t *testing.T) {
	s := harmless(t)
	guest := map[string]any{"endpoint": "pve", "node": "pve1", "type": "qemu", "vmid": float64(100)}
	refused := map[string]map[string]any{
		"proxmox_guest_shutdown": guest,                   // no confirm
		"docker_restart":         {"name": "-rf; reboot"}, // not a container name
		"install_app":            {"app": "no-such-app"},  // not in the catalogue
		"backup_restore":         {},                      // no archive
		"report":                 {},                      // exempt
		"watch_check":            {},                      // exempt
		"wake":                   {"target": "SEKRET"},    // neither configured nor a MAC
		"backup_drill":           {"app": "SEKRET"},       // not one that can be drilled
		"install_uninstall":      {"app": "../SEKRET"},    // not an app name
		"install_purge":          {"app": "../SEKRET"},    // not an app name
		"install_update":         {"app": "web", "dry_run": true},
		"docker_list":            {}, // a read
	}
	for name, args := range refused {
		_, _ = s.executeTool(name, args)
	}
	_, _ = s.executeTool("install_app", map[string]any{"app": "uptime-kuma", "port": "SEKRET"})
	preCheckApp = func(install.App, string) []string { return []string{"port 3001 is in use"} }
	installApp = func(install.App, install.InstallOptions) (install.Carryover, error) {
		t.Error("installed past a failed pre-check")
		return install.Carryover{}, nil
	}
	_, _ = s.executeTool("install_app", map[string]any{"app": "uptime-kuma"})
	if err := s.SetMaxRisk(capability.RiskRead); err != nil {
		t.Fatal(err)
	}
	rpc(t, s, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"docker_restart","arguments":{"name":"web"}}}`)
	if got := recordedActions(t); len(got) != 0 {
		t.Errorf("recorded %+v", got)
	}
}

// Neither does an update that was undone, or refused, come back as an error.
func TestAnUpdateIsRecordedAsItEnded(t *testing.T) {
	s := harmless(t)
	for status, want := range map[update.Status]string{
		update.Updated: "ok", update.Unchanged: "ok", update.NotUpdated: "failed", update.RolledBack: "failed",
		update.RollbackFailed: "failed", update.Refused: "",
	} {
		updateApp = func(_ context.Context, app string, opts update.Options) update.Result {
			if status != update.Refused {
				opts.Begin()
			}
			return update.Result{App: app, Status: status}
		}
		before := len(recordedActions(t))
		result, err := s.executeTool("install_update", map[string]any{"app": "vaultwarden"})
		if r, ok := result.(update.Result); err != nil || !ok || r.Status != status {
			t.Fatalf("%s: %+v, %v", status, result, err)
		}
		all, got := recordedActions(t), ""
		if len(all) > before {
			got = string(all[0].Result)
		}
		if got != want {
			t.Errorf("%s is recorded as %q, want %q", status, got, want)
		}
	}
}

// A server that may not update may look, whatever the caller asks for.
func TestAServerBelowDestructiveOnlyLooksForAnUpdate(t *testing.T) {
	s := harmless(t)
	for _, ceiling := range []capability.Risk{capability.RiskRead, capability.RiskWrite} {
		if err := s.SetMaxRisk(ceiling); err != nil {
			t.Fatal(err)
		}
		for _, args := range []map[string]any{{"app": "web"}, {"app": "web", "dry_run": false}, {"app": "web", "dry_run": "no"}} {
			call, err := s.Prepare("install_update", args)
			if err != nil || call.Risk != capability.RiskRead {
				t.Fatalf("%+v, %v", call, err)
			}
			if r, _ := s.Execute(call); r.(update.Result).Status != update.Available {
				t.Errorf("under %s, %v updated the app: %+v", ceiling, args, r)
			}
		}
	}
	if got := recordedActions(t); len(got) != 0 {
		t.Errorf("recorded %+v", got)
	}
}

// A drill that ran and did not pass comes back without an error.
func TestADrillThatDidNotPassIsAFailedAction(t *testing.T) {
	s := harmless(t)
	// A broken archive is an answer and not an error, so the verdict is the
	// only thing that says it did not pass.
	archive := filepath.Join(t.TempDir(), "backup.tar.gz")
	if err := os.WriteFile(archive, []byte("not an archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := s.executeTool("backup_drill", map[string]any{"app": "uptime-kuma", "archive": archive})
	if drill, ok := result.(*backup.DrillResult); err != nil || !ok || drill.Passed {
		t.Fatalf("want a drill that ran and did not pass, got %+v, %v", result, err)
	}
	if got := recordedActions(t); len(got) != 1 || got[0].Result != ledger.ResultFailed {
		t.Errorf("%+v", got)
	}
}

// A restore that was refused everything also comes back without an error, with
// the refusals an agent has to read.
func TestARestoreThatRestoredNothingIsAFailedAction(t *testing.T) {
	s := harmless(t)
	archive := filepath.Join(t.TempDir(), "b.tar.gz")
	writeRefusedArchive(t, archive)
	result, err := s.executeTool("backup_restore", map[string]any{"archive": archive})
	if r, ok := result.(*backup.RestoreResult); err != nil || !ok || !r.NothingRestored() {
		t.Fatalf("want a restore with everything refused, got %+v, %v", result, err)
	}
	if got := recordedActions(t); len(got) != 1 || got[0].Result != ledger.ResultFailed {
		t.Errorf("%+v", got)
	}
}

// The answer over MCP has the same command as the output of the CLI, because it
// is the agent that has to pass it on, and the record says that it was a part.
func TestARestoreOverMCPGivesTheCommandThatFinishesIt(t *testing.T) {
	s := harmless(t)
	archive, refused := testhome.PartialArchive(t)
	result, err := s.executeTool("backup_restore", map[string]any{"archive": archive})
	r, ok := result.(*backup.RestoreResult)
	if err != nil || !ok || !r.Partial() {
		t.Fatalf("want a restore of a part, got %+v, %v", result, err)
	}
	if want := "homebutler restore " + archive + " --allow-bind " + refused; strings.TrimPrefix(r.FinishCommand, "sudo ") != want || !r.Refused[0].NeedsAllowBind {
		t.Errorf("%+v, want the command %q", r, want)
	}
	if got := recordedActions(t); len(got) != 1 || got[0].Result != ledger.ResultOK || !got[0].Partial {
		t.Errorf("%+v", got)
	}
}

// writeRefusedArchive makes an archive whose one mount is a host folder nobody
// permitted.
func writeRefusedArchive(t *testing.T, archive string) {
	t.Helper()
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, file := range [][2]string{
		{"backup_x/manifest.json", `{"services":[{"name":"s","mounts":[{"type":"bind","name":"/nonexistent/data","source":"/nonexistent/data","payload":"p.tar.gz"}]}]}`},
		{"backup_x/volumes/p.tar.gz", "never read"},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: file[0], Mode: 0o644, Size: int64(len(file[1]))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(file[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
}

func TestTheClientsNameComesFromInitialize(t *testing.T) {
	s := harmless(t)
	rpc(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"some-agent","version":"1.2"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"docker_restart","arguments":{"name":"web"}}}`)
	if got := recordedActions(t); len(got) != 1 || got[0].ClaimedClient != "some-agent 1.2" {
		t.Errorf("%+v", got)
	}
}

// Protocol 2026-07-28 has no initialize: each request names its client, or
// does not, and one is never given another's name.
func TestTheClientsNameComesFromEachModernRequest(t *testing.T) {
	s := harmless(t)
	call := func(info string) string {
		meta := `"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}`
		if info != "" {
			meta += `,"io.modelcontextprotocol/clientInfo":` + info
		}
		return `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"_meta":{` + meta + `},"name":"docker_restart","arguments":{"name":"web"}}}`
	}
	rpc(t, s,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"earlier"}}}`,
		call(`{"name":"first","version":"1"}`), call(""), call(`"not an object"`), call(`{"name":"second"}`))
	got := recordedActions(t)
	var names []string
	for _, a := range got {
		names = append(names, a.ClaimedClient)
	}
	if want := "second,,,first 1"; strings.Join(names, ",") != want {
		t.Errorf("newest first: %q, want %q", strings.Join(names, ","), want)
	}
}

// An action on another server is that server's to record. It is sent the
// origin the action had here, and nothing is written here. A read carries
// nothing.
func TestAnActionOnAServerIsSentWithItsOrigin(t *testing.T) {
	harmless(t)
	old := runRemote
	t.Cleanup(func() { runRemote = old })
	sent := map[string]string{}
	runRemote = func(srv *config.ServerConfig, args ...string) ([]byte, error) {
		sent[args[0]+" "+args[1]] = srv.Origin()
		return []byte(`{"action":"restart","container":"web","status":"ok"}`), nil
	}
	s := NewServer(&config.Config{Servers: []config.ServerConfig{{Name: "pi", Host: "192.0.2.4"}}}, "dev")
	s.SetOrigin(ledger.Origin{Via: ledger.ViaChat})
	if _, err := s.executeTool("docker_restart", map[string]any{"name": "web", "server": "pi"}); err != nil {
		t.Fatal(err)
	}
	_, _ = s.executeTool("docker_list", map[string]any{"server": "pi"})
	var o ledger.Origin
	if err := json.Unmarshal([]byte(sent["docker restart"]), &o); err != nil || o.Via != ledger.ViaChat {
		t.Errorf("sent %q (%v)", sent, err)
	}
	if got, asked := sent["docker list"]; !asked || got != "" {
		t.Errorf("a read was sent with %q (asked %v)", got, asked)
	}
	if s.cfg.Servers[0].Origin() != "" {
		t.Error("the origin stayed on the configured server")
	}
	if got := recordedActions(t); len(got) != 0 {
		t.Errorf("recorded here as well: %+v", got)
	}
}
