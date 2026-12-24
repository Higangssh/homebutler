package cmd

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/remote"
	"github.com/Higangssh/homebutler/internal/service"
	"github.com/spf13/cobra"
)

const deployTestConfig = `servers:
  - name: local
    host: 127.0.0.1
    local: true
  - name: nas
    host: 192.0.2.10
  - name: rpi5
    host: 192.0.2.11
`

// runFleetCmd runs a deploy or upgrade command against a config with two
// remote servers, returning what it wrote to stdout and the error main would
// turn into the exit code.
func runFleetCmd(t *testing.T, cmd *cobra.Command, all bool, server string, json bool) (string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "homebutler.yaml")
	if err := os.WriteFile(path, []byte(deployTestConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	oldPath, oldJSON, oldCfg, oldAll, oldServer := cfgPath, jsonOutput, cfg, allServers, serverName
	oldFetch := fetchLatestVersion
	t.Cleanup(func() {
		cfgPath, jsonOutput, cfg, allServers, serverName = oldPath, oldJSON, oldCfg, oldAll, oldServer
		fetchLatestVersion = oldFetch
	})
	cfgPath, jsonOutput, cfg, allServers, serverName = path, json, nil, all, server
	fetchLatestVersion = func() (string, error) { return "9.9.9", nil }

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdout
	os.Stdout = w
	cmd.SetArgs([]string{})
	runErr := cmd.Execute()
	os.Stdout = saved
	_ = w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out), runErr
}

func fakeDeploy(t *testing.T, fn func(*config.ServerConfig, string, string) (*remote.DeployResult, error)) {
	t.Helper()
	old := deployToServer
	t.Cleanup(func() { deployToServer = old })
	deployToServer = fn
}

// deploy printed a ✗ for a server it could not reach and then exited 0, so a
// script that deployed and went on to use the server never noticed.
func TestDeployExitsNonZeroWhenAServerFails(t *testing.T) {
	var asked []string
	fakeDeploy(t, func(s *config.ServerConfig, _, _ string) (*remote.DeployResult, error) {
		asked = append(asked, s.Name)
		if s.Name == "rpi5" {
			return nil, errors.New("ssh connect to rpi5: connection refused")
		}
		return &remote.DeployResult{Server: s.Name, Arch: "linux/arm64", Source: "github", Status: "ok", Message: "installed"}, nil
	})

	out, err := runFleetCmd(t, newDeployCmd(), true, "", false)
	if err == nil {
		t.Fatal("rpi5 failed and deploy --all exited 0")
	}
	if got, want := err.Error(), "deploy failed on 1 of 2 servers: rpi5"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
	if len(asked) != 2 {
		t.Errorf("a failure must not stop the others: asked %v", asked)
	}

	// The JSON on stdout is still every server's result, in the same shape.
	var results []map[string]any
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		t.Fatalf("stdout is not the results array: %v\n%s", err, out)
	}
	if len(results) != 2 {
		t.Fatalf("want both servers in the output, got %d", len(results))
	}
	if results[0]["server"] != "nas" || results[0]["status"] != "ok" {
		t.Errorf("nas result = %v", results[0])
	}
	if results[1]["server"] != "rpi5" || results[1]["status"] != "error" || results[1]["message"] != "ssh connect to rpi5: connection refused" {
		t.Errorf("rpi5 result = %v", results[1])
	}
}

// Deploy reports a binary that was uploaded but would not run as a result
// with status "error" rather than as an error, and that was printed with a ✓.
func TestDeployCountsAFailedVerificationAsAFailure(t *testing.T) {
	fakeDeploy(t, func(s *config.ServerConfig, _, _ string) (*remote.DeployResult, error) {
		return &remote.DeployResult{Server: s.Name, Status: "error", Message: "uploaded but verification failed: exit 126"}, nil
	})

	_, err := runFleetCmd(t, newDeployCmd(), false, "rpi5", false)
	if err == nil {
		t.Fatal("the binary on rpi5 did not run and deploy exited 0")
	}
	if got, want := err.Error(), "deploy failed on 1 of 1 server: rpi5"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}
}

func TestDeployExitsCleanWhenEveryServerTakesIt(t *testing.T) {
	fakeDeploy(t, func(s *config.ServerConfig, _, _ string) (*remote.DeployResult, error) {
		return &remote.DeployResult{Server: s.Name, Status: "ok", Message: "installed"}, nil
	})
	if _, err := runFleetCmd(t, newDeployCmd(), true, "", false); err != nil {
		t.Fatalf("every server took the binary, got %v", err)
	}
}

func fakeUpgrade(t *testing.T, local *remote.UpgradeResult, remotes map[string]*remote.UpgradeResult) {
	t.Helper()
	oldSelf, oldRemote := selfUpgrade, remoteUpgrade
	t.Cleanup(func() { selfUpgrade, remoteUpgrade = oldSelf, oldRemote })
	selfUpgrade = func(_, _ string) *remote.UpgradeResult { return local }
	remoteUpgrade = func(s *config.ServerConfig, _ string) *remote.UpgradeResult { return remotes[s.Name] }
}

// upgrade counted "1 failed" in its summary and still exited 0.
func TestUpgradeExitsNonZeroWhenATargetFails(t *testing.T) {
	fakeUpgrade(t,
		&remote.UpgradeResult{Target: "local", Status: "up-to-date", Message: "already v9.9.9"},
		map[string]*remote.UpgradeResult{
			"nas":  {Target: "nas", Status: "upgraded", Message: "v9.9.8 → v9.9.9"},
			"rpi5": {Target: "rpi5", Status: "error", Message: "ssh connect: connection refused"},
		})

	out, err := runFleetCmd(t, newUpgradeCmd(), false, "", true)
	if err == nil {
		t.Fatal("rpi5 failed and upgrade exited 0")
	}
	if got, want := err.Error(), "upgrade failed on 1 of 3 targets: rpi5"; got != want {
		t.Errorf("error = %q, want %q", got, want)
	}

	var report remote.UpgradeReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("--json must still print the report: %v\n%s", err, out)
	}
	if len(report.Results) != 3 || report.LatestVersion != "9.9.9" {
		t.Errorf("report = %+v", report)
	}
}

func TestUpgradeExitsCleanWhenNothingFailed(t *testing.T) {
	fakeUpgrade(t,
		&remote.UpgradeResult{Target: "local", Status: "up-to-date"},
		map[string]*remote.UpgradeResult{
			"nas":  {Target: "nas", Status: "upgraded"},
			"rpi5": {Target: "rpi5", Status: "up-to-date"},
		})
	if _, err := runFleetCmd(t, newUpgradeCmd(), false, "", false); err != nil {
		t.Fatalf("up to date is not a failure, got %v", err)
	}
}

// upgrade from a go install binary refused to replace it, rightly, and then
// called that a failure, so it exited 1 on every run even when every remote
// server was upgraded.
func TestUpgradeFromADevBuildIsNotAFailure(t *testing.T) {
	oldVersion, oldRemote := Version, remoteUpgrade
	t.Cleanup(func() { Version, remoteUpgrade = oldVersion, oldRemote })
	Version = "dev"
	remoteUpgrade = func(s *config.ServerConfig, _ string) *remote.UpgradeResult {
		return &remote.UpgradeResult{Target: s.Name, Status: "upgraded"}
	}

	out, err := runFleetCmd(t, newUpgradeCmd(), false, "", true)
	if err != nil {
		t.Fatalf("a dev build left alone is not a failure, got %v", err)
	}
	var report remote.UpgradeReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("--json must still print the report: %v\n%s", err, out)
	}
	if len(report.Results) != 3 || report.Results[0].Target != "local" || report.Results[0].Status != "skipped" {
		t.Errorf("report = %+v", report)
	}
}

// After an upgrade the dashboard and watch went on as the old version, and
// nothing said so.
func TestUpgradeSaysWhatStillRunsTheOldVersion(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SUDO_USER", "")
	upgraded := func(name string) remote.UpgradeResult { return remote.UpgradeResult{Target: name, Status: "upgraded"} }
	current := remote.UpgradeResult{Target: "nas", Status: "up-to-date"}

	if got := restartReminder([]remote.UpgradeResult{{Target: "local", Status: "up-to-date"}, current}); got != "" {
		t.Errorf("nothing was upgraded: %q", got)
	}
	got := restartReminder([]remote.UpgradeResult{upgraded("local"), current, upgraded("rpi5")})
	if !strings.Contains(got, "the way you started it") || !strings.Contains(got, "on rpi5,") || strings.Contains(got, "nas") {
		t.Errorf("%s", got)
	}

	kind, err := service.Detect()
	if err != nil {
		t.Skip(err)
	}
	if err := service.Write(service.UnitPath(kind, home, service.Serve("", 0)), "unit"); err != nil {
		t.Fatal(err)
	}
	got = restartReminder([]remote.UpgradeResult{upgraded("local")})
	if !strings.Contains(got, strings.Join(service.RestartCommand(kind, service.Serve("", 0)), " ")) || strings.Contains(got, "watch.service") || strings.Contains(got, "homebutler.watch") {
		t.Errorf("%s", got)
	}
	if got := restartReminder([]remote.UpgradeResult{{Target: "local", Status: "up-to-date"}, upgraded("rpi5")}); strings.Contains(got, "dev.homebutler.serve") {
		t.Errorf("this machine was not upgraded:\n%s", got)
	}

	// On standard error, so --json stays one document.
	fakeUpgrade(t, &remote.UpgradeResult{Target: "local", Status: "upgraded"}, map[string]*remote.UpgradeResult{"nas": &current, "rpi5": &current})
	var out string
	var runErr error
	said := onStderr(t, func() { out, runErr = runFleetCmd(t, newUpgradeCmd(), false, "", true) })
	if runErr != nil || !json.Valid([]byte(out)) || !strings.Contains(said, "still the old version") {
		t.Errorf("%v\n%s\n%s", runErr, out, said)
	}
}

// onStderr is what run prints on standard error.
func onStderr(t *testing.T, run func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = w
	run()
	os.Stderr = saved
	_ = w.Close()
	said, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(said)
}

// sudo is how upgrade itself says to replace a binary root owns, and then the
// reminder said to restart "the way you started it" to somebody who had run
// `watch install` and never started anything.
func TestUpgradeUnderSudoFindsTheServicesOfTheUserBehindIt(t *testing.T) {
	kind, err := service.Detect()
	if err != nil {
		t.Skip(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", t.TempDir()) // root's
	oldSudo, oldLookup := sudoUser, lookupUser
	t.Cleanup(func() { sudoUser, lookupUser = oldSudo, oldLookup })
	sudoUser = func() string { return "robin" }
	lookupUser = func(name string) (*user.User, error) {
		if name != "robin" {
			t.Errorf("looked up %q", name)
		}
		return &user.User{Uid: "4711", HomeDir: home}, nil
	}
	results := []remote.UpgradeResult{{Target: "local", Status: "upgraded"}}

	if got := restartReminder(results); !strings.Contains(got, "the way you started it") || strings.Contains(got, "robin") {
		t.Errorf("no service: %s", got)
	}
	if err := service.Write(service.UnitPath(kind, home, service.Watch), "unit"); err != nil {
		t.Fatal(err)
	}
	want := "  as robin, without sudo: " + strings.Join(service.RestartCommandFor(kind, service.Watch, "4711"), " ") + "\n"
	if got := restartReminder(results); !strings.Contains(got, want) || strings.Contains(got, "the way you started it") || strings.Contains(got, "homebutler.serve") {
		t.Errorf("no %q in\n%s", want, got)
	}
	lookupUser = func(string) (*user.User, error) { return nil, errors.New("no such user") }
	if got := restartReminder(results); !strings.Contains(got, "as robin, without sudo: the services that `homebutler watch install`") {
		t.Errorf("home unknown: %s", got)
	}
}

// deploy reported success over a watch that went on as the old version.
func TestDeploySaysWhatStillRunsTheOldVersion(t *testing.T) {
	status, replaced := "ok", true
	fakeDeploy(t, func(s *config.ServerConfig, _, _ string) (*remote.DeployResult, error) {
		return &remote.DeployResult{Server: s.Name, Status: status, Replaced: replaced && s.Name == "rpi5"}, nil
	})
	var out string
	deploy := func() string {
		return onStderr(t, func() { out, _ = runFleetCmd(t, newDeployCmd(), true, "", false) })
	}
	if said := deploy(); !strings.Contains(said, "still the old version. Restart it:\n  on rpi5, on the server itself\n") || !json.Valid([]byte(out)) {
		t.Errorf("%s\n%s", said, out)
	}
	replaced = false
	if said := deploy(); strings.Contains(said, "old version") {
		t.Errorf("a first install: %s", said)
	}
	// What does not run there is not something to restart into.
	status, replaced = "error", true
	if said := deploy(); strings.Contains(said, "old version") {
		t.Errorf("a failed one: %s", said)
	}
}
