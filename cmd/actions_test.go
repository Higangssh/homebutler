package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/Higangssh/homebutler/internal/mcp"
	"github.com/Higangssh/homebutler/internal/testhome"
	"github.com/Higangssh/homebutler/internal/update"
)

// TestHelperCommand runs homebutler with the arguments after "--", in a home
// of its own, for the tests below.
func TestHelperCommand(t *testing.T) {
	if os.Getenv("HOMEBUTLER_TEST_COMMAND") == "" {
		t.Skip("a helper process")
	}
	for i, a := range os.Args {
		if a == "--" {
			os.Args = append([]string{"homebutler"}, os.Args[i+1:]...)
			break
		}
	}
	// An update asks too much of docker for one that only says yes.
	if status := os.Getenv("HOMEBUTLER_TEST_UPDATE"); status != "" {
		updateApp = func(_ context.Context, app string, opts update.Options) update.Result {
			opts.Begin()
			return update.Result{App: app, Status: update.Status(status)}
		}
	}
	rootCmd.SetArgs(os.Args[1:])
	if err := Execute("test", ""); err != nil {
		os.Stderr.WriteString(err.Error())
		os.Exit(3)
	}
	os.Exit(0)
}

// saysYes is a docker that does nothing, and has one app of one service up,
// or in the state APP_STATE names.
const saysYes = `#!/bin/sh
case "$*" in
  --version) echo Docker ;;
  *"config --services") echo app ;;
  *"ps -a --format json") echo '{"ID":"0123456789ab","Service":"app","State":"running"}' ;;
  "inspect --type container"*) echo "0123456789ab|/app|${APP_STATE:-running}|0|2026-01-01T00:00:00Z|7" ;;
  "logs --tail "*) echo "FATAL: no config" ;;
esac
`

// runHomebutler runs one command where docker says yes and does nothing, and
// returns what the ledger there holds afterwards.
func runHomebutler(t *testing.T, configFile string, env []string, args ...string) ([]ledger.Record, string, error) {
	t.Helper()
	home, bin := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(saysYes), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, ".homebutler", "watch", "targets.json"),
		`[{"container":"web","kind":"docker","added_at":"2026-01-01T00:00:00Z"}]`)
	if configFile == "" {
		configFile = filepath.Join(home, "config.yaml")
		writeFile(t, configFile, "")
	}
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestHelperCommand$", "--"}, args...)...)
	cmd.Env = append([]string{testhome.Marker, "HOMEBUTLER_TEST_COMMAND=1", "HOME=" + home, "PATH=" + bin, "HOMEBUTLER_CONFIG=" + configFile,
		// A test binary built for coverage, as in CI, prints a warning without it.
		"GOCOVERDIR=" + t.TempDir(),
		"DOCKER_HOST=unix:///nonexistent/docker.sock"}, env...)
	out, err := cmd.CombinedOutput()

	old := ledger.Dir
	defer func() { ledger.Dir = old }()
	ledger.Dir = func() (string, error) { return filepath.Join(home, ".homebutler", "actions"), nil }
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
	broken := filepath.Join(t.TempDir(), "backup.tar.gz")
	writeFile(t, broken, "not an archive")
	writeFile(t, notifyConfig, "notify:\n  webhook:\n    url: "+hook.URL+"\n")

	guest := func(action string) []string {
		return []string{"proxmox", "guest", action, "--endpoint", "pve", "--node", "pve1", "--type", "qemu", "--vmid", "100", "--confirm"}
	}
	commands := map[string]struct {
		config string
		args   []string
		want   ledger.Result
	}{
		"docker_restart":         {"", []string{"docker", "restart", "web"}, ledger.ResultOK},
		"docker_stop":            {"", []string{"docker", "stop", "web"}, ledger.ResultOK},
		"wake":                   {"", []string{"wake", "aa:bb:cc:dd:ee:ff", "127.0.0.1"}, ledger.ResultOK},
		"watch_add":              {"", []string{"watch", "add", "--kind", "systemd", "nginx"}, ledger.ResultOK},
		"watch_remove":           {"", []string{"watch", "remove", "web"}, ledger.ResultOK},
		"notify_test":            {notifyConfig, []string{"notify", "test"}, ledger.ResultOK},
		"backup_create":          {"", []string{"backup", "--service", "web"}, ledger.ResultFailed},
		"backup_drill":           {"", []string{"backup", "drill", "uptime-kuma", "--archive", broken}, ledger.ResultFailed},
		"backup_restore":         {"", []string{"restore", "/nonexistent/b.tar.gz"}, ledger.ResultFailed},
		"install_app":            {"", []string{"install", "uptime-kuma"}, ledger.ResultOK},
		"install_uninstall":      {"", []string{"install", "uninstall", "uptime-kuma"}, ledger.ResultFailed},
		"install_purge":          {"", []string{"install", "purge", "uptime-kuma"}, ledger.ResultFailed},
		"install_update":         {"", []string{"update", "uptime-kuma"}, ledger.ResultFailed},
		"proxmox_guest_start":    {proxmoxConfig, guest("start"), ledger.ResultOK},
		"proxmox_guest_reboot":   {proxmoxConfig, guest("reboot"), ledger.ResultOK},
		"proxmox_guest_shutdown": {proxmoxConfig, guest("shutdown"), ledger.ResultOK},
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
			got, out, err := runHomebutler(t, command.config, []string{"HOMEBUTLER_TEST_UPDATE=" + string(update.RolledBack)}, command.args...)
			if len(got) != 1 {
				t.Fatalf("%d records, want 1\n%s", len(got), out)
			}
			if a := got[0]; a.Tool != name || a.Via != ledger.ViaCLI || a.Remote || a.Result != command.want {
				t.Errorf("want %s, got %+v\n%s", command.want, a, out)
			}
			// What the command told the shell and what it recorded are one
			// answer.
			if (err == nil) != (command.want == ledger.ResultOK) {
				t.Errorf("the command returned %v and is expected to be recorded as %s\n%s", err, command.want, out)
			}
		})
	}
}

func TestWhatDidNotRunLeavesNoRecord(t *testing.T) {
	// Answers any call, so the one thing that stops the guest action is the
	// confirmation it does not carry.
	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":"UPID:pve1:1:2:3:qmstart:100:power@pve:"}`))
	}))
	defer pve.Close()
	guest := []string{"proxmox", "guest", "shutdown", "--endpoint", "pve", "--node", "pve1", "--type", "qemu"}
	withGuest := func(args ...string) []string { return append(append([]string{}, guest...), args...) }

	for _, c := range []struct {
		args []string
		says string // why it did not run, or "" when it is not an action
	}{
		{[]string{"install", "uptime-kuma", "--dry-run"}, ""},
		{[]string{"update", "uptime-kuma", "--dry-run"}, "not an app homebutler installed"},
		{[]string{"update", "uptime-kuma"}, "not an app homebutler installed"},
		{[]string{"update", "../SEKRET"}, "was not updated"},
		{withGuest("--vmid", "100"), "confirmation required"},
		{withGuest("--vmid", "0", "--confirm"), "VMID"},
		{[]string{"docker", "restart"}, "accepts 1 arg"},
		{[]string{"docker", "restart", "web;token=SEKRET"}, "invalid container name"},
		{[]string{"docker", "stop", "web;token=SEKRET"}, "invalid container name"},
		{[]string{"wake", "SEKRET not a mac"}, "invalid MAC address"},
		{[]string{"install", "uninstall", "../SEKRET"}, "invalid app name"},
		{[]string{"install", "purge", "../SEKRET"}, "invalid app name"},
		{[]string{"backup", "drill", "SEKRET"}, "no health check defined"},
		{[]string{"watch", "add", "--kind", "docker", "web;SEKRET"}, "invalid name"},
		{[]string{"watch", "check"}, ""},
		{[]string{"docker", "list"}, ""},
		{[]string{"report"}, ""},
		{[]string{"actions"}, ""},
	} {
		got, out, _ := runHomebutler(t, writeProxmoxActionTestConfig(t, pve.URL), nil, c.args...)
		if len(got) != 0 {
			t.Errorf("%v recorded %+v\n%s", c.args, got, out)
		}
		if !strings.Contains(out, c.says) {
			t.Errorf("%v was not refused with %q, so this proves nothing about it:\n%s", c.args, c.says, out)
		}
	}
}

// What another homebutler sent here is recorded with the origin it had there.
func TestACommandSentFromAnotherServerKeepsItsOrigin(t *testing.T) {
	env := ledger.OriginEnv + "=" + ledger.Origin{Via: ledger.ViaMCP, Client: "some-agent 1", ApprovedBy: "telegram"}.Encode()
	got, out, _ := runHomebutler(t, "", []string{env}, "docker", "restart", "web")
	if len(got) != 1 || got[0].Via != ledger.ViaMCP || got[0].ClaimedClient != "some-agent 1" || got[0].ApprovedBy != "telegram" || !got[0].Remote {
		t.Errorf("%+v\n%s", got, out)
	}
}

// An app that dies right after it started was "Installation complete!", with
// exit status 0.
func TestInstallFailsForAnAppThatDoesNotStayUp(t *testing.T) {
	got, out, err := runHomebutler(t, "", []string{"APP_STATE=exited"}, "install", "uptime-kuma")
	if err == nil || strings.Contains(out, "Installation complete") {
		t.Errorf("the command returned %v\n%s", err, out)
	}
	for _, want := range []string{"FATAL: no config", "homebutler docker logs app", "did not stay up: stopped, last exit code 7"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if len(got) != 1 || got[0].Result != ledger.ResultFailed {
		t.Errorf("recorded %+v", got)
	}
}

// What an uninstall or purge finds there is recorded before it goes, because
// report has nothing to ask afterwards, and is not in the answer.
func TestAnUninstallRecordsTheContainersItFound(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for _, verb := range []string{"uninstall", "purge"} {
		home, bin := t.TempDir(), t.TempDir()
		writeFile(t, filepath.Join(home, ".homebutler", "apps", "uptime-kuma", "docker-compose.yml"), "services: {}\n")
		if err := os.WriteFile(filepath.Join(bin, "docker"),
			[]byte("#!/bin/sh\ncase \"$*\" in *' ps '*) echo "+id+"; echo 'a warning' >&2;; esac\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperCommand$", "--", "install", verb, "uptime-kuma")
		cmd.Env = []string{testhome.Marker, "HOMEBUTLER_TEST_COMMAND=1", "HOME=" + home, "PATH=" + bin, "DOCKER_HOST=unix:///nonexistent/docker.sock"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		old := ledger.Dir
		ledger.Dir = func() (string, error) { return filepath.Join(home, ".homebutler", "actions"), nil }
		h, err := ledger.Read(0)
		ledger.Dir = old
		if err != nil || h.Total != 1 || !slices.Equal(h.Actions[0].Containers, []string{id[:12]}) {
			t.Errorf("%s: %+v %v", verb, h, err)
		}
		if b, _ := json.Marshal(h); strings.Contains(string(b), id[:12]) {
			t.Errorf("%s: the IDs are in the answer: %s", verb, b)
		}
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

// A target is whatever a caller sent. One with spaces in it lined up with the
// columns after it and read as a result and an origin of its own.
func TestATargetCannotPassForOtherColumns(t *testing.T) {
	for _, target := range []string{"plex  ok  dashboard", "-", `"web"`, "web\u3164ok"} {
		h := ledger.History{Total: 1, Actions: []ledger.Record{{Tool: "install_uninstall", Target: target, Via: ledger.ViaMCP, Result: ledger.ResultFailed}}}
		var out bytes.Buffer
		if err := printActions(&out, h); err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(h)
		summary, err := summarizeActions(data)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{out.String(), summary} {
			if !strings.Contains(s, strconv.Quote(target)) {
				t.Errorf("%q is not quoted in\n%s", target, s)
			}
		}
	}
}

// An approval can come from another server's answer. With a line break in it,
// it printed a second row, of an action nobody took.
func TestAnApprovalCannotPassForAnotherRow(t *testing.T) {
	forged := "telegram\n2026-12-22 10:00:02  install_purge  plex  ok  cli\x1b[31m\u202e"
	for _, remote := range []bool{true, false} {
		h := ledger.History{Total: 1, Actions: []ledger.Record{{Tool: "docker_stop", Target: "web", Via: ledger.ViaMCP, ApprovedBy: forged, Remote: remote, Result: ledger.ResultOK}}}
		var out bytes.Buffer
		if err := printActions(&out, h); err != nil {
			t.Fatal(err)
		}
		if rows := strings.Count(out.String(), "\n"); rows != 2 {
			t.Errorf("a heading and one action are %d rows:\n%s", rows, out.String())
		}
		data, _ := json.Marshal(h)
		summary, err := summarizeActions(data)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{out.String(), summary} {
			if strings.Contains(s, "install_purge") || strings.ContainsAny(s, "\x1b\u202e") {
				t.Errorf("the forged text is in\n%q", s)
			}
		}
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
