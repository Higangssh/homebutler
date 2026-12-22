package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/Higangssh/homebutler/internal/mcp"
)

// TestHelperCommand runs homebutler with the arguments after "--", in a home
// of its own, for the tests below.
func TestHelperCommand(t *testing.T) {
	if os.Getenv("HOMEBUTLER_TEST_COMMAND") == "" {
		t.Skip("a helper process")
	}
	ledger.Dir = func() (string, error) { return filepath.Join(os.Getenv("HOME"), "ledger"), nil }
	for i, a := range os.Args {
		if a == "--" {
			os.Args = append([]string{"homebutler"}, os.Args[i+1:]...)
			break
		}
	}
	rootCmd.SetArgs(os.Args[1:])
	if err := Execute("test", ""); err != nil {
		os.Stderr.WriteString(err.Error())
		os.Exit(3)
	}
	os.Exit(0)
}

// runHomebutler runs one command where docker says yes and does nothing, and
// returns what the ledger there holds afterwards.
func runHomebutler(t *testing.T, configFile string, env []string, args ...string) ([]ledger.Record, string, error) {
	t.Helper()
	home, bin := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\necho Docker\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, ".homebutler", "watch", "targets.json"),
		`[{"container":"web","kind":"docker","added_at":"2026-01-01T00:00:00Z"}]`)
	if configFile == "" {
		configFile = filepath.Join(home, "config.yaml")
		writeFile(t, configFile, "")
	}
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestHelperCommand$", "--"}, args...)...)
	cmd.Env = append([]string{"HOMEBUTLER_TEST_COMMAND=1", "HOME=" + home, "PATH=" + bin, "HOMEBUTLER_CONFIG=" + configFile,
		"DOCKER_HOST=unix:///nonexistent/docker.sock"}, env...)
	out, err := cmd.CombinedOutput()

	old := ledger.Dir
	defer func() { ledger.Dir = old }()
	ledger.Dir = func() (string, error) { return filepath.Join(home, "ledger"), nil }
	h, readErr := ledger.Read(0)
	if readErr != nil {
		t.Fatal(readErr)
	}
	return h.Actions, string(out), err
}

// Every tool that changes something and has a command leaves one record when
// that command runs. A capability added later has to say what its command is.
func TestEveryWriteCommandLeavesOneRecord(t *testing.T) {
	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":"UPID:pve1:1:2:3:qmstart:100:power@pve:"}`))
	}))
	defer pve.Close()
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer hook.Close()
	proxmoxConfig := writeProxmoxActionTestConfig(t, pve.URL)
	notifyConfig := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, notifyConfig, "notify:\n  webhook:\n    url: "+hook.URL+"\n")

	guest := func(action string) []string {
		return []string{"proxmox", "guest", action, "--endpoint", "pve", "--node", "pve1", "--type", "qemu", "--vmid", "100", "--confirm"}
	}
	commands := map[string]struct {
		config string
		args   []string
	}{
		"docker_restart":         {"", []string{"docker", "restart", "web"}},
		"docker_stop":            {"", []string{"docker", "stop", "web"}},
		"wake":                   {"", []string{"wake", "aa:bb:cc:dd:ee:ff", "127.0.0.1"}},
		"watch_check":            {"", []string{"watch", "check"}},
		"watch_add":              {"", []string{"watch", "add", "--kind", "systemd", "nginx"}},
		"watch_remove":           {"", []string{"watch", "remove", "web"}},
		"notify_test":            {notifyConfig, []string{"notify", "test"}},
		"backup_create":          {"", []string{"backup", "--service", "web"}},
		"backup_drill":           {"", []string{"backup", "drill", "uptime-kuma"}},
		"backup_restore":         {"", []string{"restore", "/nonexistent/b.tar.gz"}},
		"install_app":            {"", []string{"install", "uptime-kuma"}},
		"install_uninstall":      {"", []string{"install", "uninstall", "uptime-kuma"}},
		"install_purge":          {"", []string{"install", "purge", "uptime-kuma"}},
		"proxmox_guest_start":    {proxmoxConfig, guest("start")},
		"proxmox_guest_reboot":   {proxmoxConfig, guest("reboot")},
		"proxmox_guest_shutdown": {proxmoxConfig, guest("shutdown")},
	}
	for _, c := range capability.Registry {
		name := c.Tool.Name
		if c.Risk == capability.RiskRead || !ledger.Records(name) {
			continue
		}
		t.Run(name, func(t *testing.T) {
			command, ok := commands[name]
			if !ok {
				t.Fatal("add the command that does this to commands")
			}
			got, out, _ := runHomebutler(t, command.config, nil, command.args...)
			if len(got) != 1 {
				t.Fatalf("%d records, want 1\n%s", len(got), out)
			}
			if a := got[0]; a.Tool != name || a.Via != ledger.ViaCLI || a.Remote || a.Result == ledger.ResultUnfinished {
				t.Errorf("%+v\n%s", a, out)
			}
		})
	}
}

func TestWhatDidNotRunLeavesNoRecord(t *testing.T) {
	for _, args := range [][]string{
		{"install", "uptime-kuma", "--dry-run"},
		{"proxmox", "guest", "shutdown", "--endpoint", "pve", "--node", "pve1", "--type", "qemu", "--vmid", "100"},
		{"docker", "restart"},
		{"docker", "list"},
		{"report"},
		{"actions"},
	} {
		if got, out, _ := runHomebutler(t, "", nil, args...); len(got) != 0 {
			t.Errorf("%v recorded %+v\n%s", args, got, out)
		}
	}
}

// What another homebutler sent here is recorded with the origin it had there.
func TestACommandSentFromAnotherServerKeepsItsOrigin(t *testing.T) {
	env := ledger.OriginEnv + "=" + ledger.Origin{Via: ledger.ViaMCP, Client: "some-agent 1"}.Encode()
	got, out, _ := runHomebutler(t, "", []string{env}, "docker", "restart", "web")
	if len(got) != 1 || got[0].Via != ledger.ViaMCP || got[0].ClaimedClient != "some-agent 1" || !got[0].Remote {
		t.Errorf("%+v\n%s", got, out)
	}
}

// Exactly the commands that can be sent to a server and leave a record carry
// who asked.
func TestARecordedCommandIsSentWithItsOrigin(t *testing.T) {
	saved := remoteRunSplit
	t.Cleanup(func() { remoteRunSplit = saved })
	var origin string
	remoteRunSplit = func(srv *config.ServerConfig, _ ...string) ([]byte, []byte, error) {
		origin = srv.Origin()
		return []byte("{}"), nil, nil
	}
	oldCfg, oldServer, oldArgs := cfg, serverName, os.Args
	t.Cleanup(func() { cfg, serverName, os.Args = oldCfg, oldServer, oldArgs })
	cfg = &config.Config{Servers: []config.ServerConfig{{Name: "pi", Host: "192.0.2.4"}}}

	routed := 0
	for _, c := range runnableCommands() {
		path := commandPath(c)
		flags := remoteFlags[path]
		if len(flags) == 0 || flags[0] != "server" {
			continue
		}
		origin, serverName = "", "pi"
		os.Args = append([]string{"homebutler"}, append(strings.Fields(path), "--server", "pi")...)
		if handled, err := maybeRouteRemote(c); !handled || err != nil {
			continue
		}
		routed++
		if (origin != "") != recordedCommands[path] {
			t.Errorf("%s was sent with origin %q", path, origin)
		}
	}
	if routed == 0 {
		t.Fatal("no command was routed, so this proved nothing")
	}
	for path := range recordedCommands {
		if len(remoteFlags[path]) == 0 {
			t.Errorf("%s is in recordedCommands and does not take --server", path)
		}
	}
	// A command that can be sent and changes something has to be listed.
	for path := range remoteFlags {
		tool := map[string]string{"backup": "backup_create", "restore": "backup_restore"}[path]
		if tool == "" {
			tool = strings.ReplaceAll(path, " ", "_")
		}
		if ledger.Records(tool) && !recordedCommands[path] {
			t.Errorf("%s records %s and is sent without who asked", path, tool)
		}
	}
}

func TestTheChatIsNotRecordedAsAnMCPClient(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	dir := t.TempDir()
	old := ledger.Dir
	t.Cleanup(func() { ledger.Dir = old })
	ledger.Dir = func() (string, error) { return dir, nil }

	srv := chatToolServer(&config.Config{}, "", false)
	if _, err := srv.Execute(mcp.Call{Tool: "docker_restart", Args: map[string]any{"name": "web"}}); err != nil {
		t.Fatal(err)
	}
	h, err := ledger.Read(0)
	if err != nil || h.Total != 1 || h.Actions[0].Via != ledger.ViaChat {
		t.Errorf("%+v %v", h, err)
	}
}

func TestPrintActions(t *testing.T) {
	at := time.Date(2026, 12, 22, 1, 2, 3, 0, time.UTC)
	h := ledger.History{Total: 5, UnreadableLines: 1, Actions: []ledger.Record{
		{StartedAt: at, Tool: "docker_restart", Target: "web", Via: ledger.ViaMCP, ClaimedClient: "agent 1", Result: ledger.ResultOK},
		{StartedAt: at, Tool: "exec", Via: ledger.ViaRule, Rule: "disk full", Result: ledger.ResultUnfinished},
	}}
	var out bytes.Buffer
	if err := printActions(&out, h); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`mcp (client says it is "agent 1")`, `rule "disk full"`, "unfinished", "2 of 5 shown", "1 line in the ledger could not be read"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	data, _ := json.Marshal(h)
	if s, err := summarizeActions(data); err != nil || !strings.HasPrefix(s, "5 actions | last docker_restart web, ok, via mcp") {
		t.Errorf("summary %q %v", s, err)
	}
	if _, err := summarizeActions([]byte(`{}`)); err == nil {
		t.Error("an answer that is not a history was summarised")
	}
}
