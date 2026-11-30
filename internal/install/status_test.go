package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// composePS answers `docker compose ps` the way compose 2.x and 5.x do for a
// set of containers: without -a only the ones that are up (running, paused,
// restarting), one line each, rendered from the --format template. Anything
// else docker is asked answers empty.
func composePS(containers [][2]string) func(args ...string) (string, error) {
	return func(args ...string) (string, error) {
		if len(args) < 4 || args[0] != "compose" || args[3] != "ps" {
			return "", nil
		}
		all, format := false, "{{.Name}}"
		for i, a := range args {
			switch a {
			case "-a", "--all":
				all = true
			case "--format":
				format = args[i+1]
			}
		}
		var lines []string
		for _, c := range containers {
			service, state := c[0], c[1]
			if !all && state != "running" && state != "paused" && state != "restarting" {
				continue
			}
			line := strings.ReplaceAll(format, "{{.Service}}", service)
			lines = append(lines, strings.ReplaceAll(line, "{{.State}}", state))
		}
		if len(lines) == 0 {
			return "", nil
		}
		return strings.Join(lines, "\n") + "\n", nil
	}
}

// withInstalledCompose points HOME at a temp dir, writes a compose file for
// app, and answers compose ps from containers.
func withInstalledCompose(t *testing.T, app string, containers [][2]string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := AppDir(app)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	orig := dockerCmd
	dockerCmd = composePS(containers)
	t.Cleanup(func() { dockerCmd = orig })
}

func TestStatusAcrossServices(t *testing.T) {
	tests := []struct {
		name       string
		containers [][2]string
		want       string
	}{
		// One service: byte-identical to what Status has always said.
		{"single running", [][2]string{{"app", "running"}}, "running"},
		{"single exited", [][2]string{{"app", "exited"}}, "stopped"},
		{"single created", [][2]string{{"app", "created"}}, "stopped"},
		{"single paused", [][2]string{{"app", "paused"}}, "paused"},
		{"single restarting", [][2]string{{"app", "restarting"}}, "restarting"},
		{"no containers", nil, "stopped"},

		// More than one service.
		{"both running", [][2]string{{"web", "running"}, {"worker", "running"}}, "running"},
		{"worker exited", [][2]string{{"web", "running"}, {"worker", "exited"}}, "worker exited"},
		{"worker never started", [][2]string{{"web", "running"}, {"worker", "created"}}, "worker created"},
		{"web paused", [][2]string{{"worker", "running"}, {"web", "paused"}}, "web paused"},
		{"two of three down", [][2]string{{"web", "running"}, {"worker", "exited"}, {"cache", "restarting"}}, "cache restarting, worker exited"},
		{"both exited", [][2]string{{"web", "exited"}, {"worker", "exited"}}, "stopped"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withInstalledCompose(t, "filebrowser", tt.containers)
			got, err := Status("filebrowser")
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("Status = %q, want %q", got, tt.want)
			}
		})
	}
}

// PreCheck refuses an app that is already up. It read compose's state lines
// as one string, so an app with two services running was never "running".
func TestPreCheckSeesAMultiServiceAppRunning(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("PreCheck asks the real docker binary for its version first")
	}
	withMockPortCheck(t, func(string) string { return "" })
	withMockInstalled(t, map[string]installedApp{})
	withInstalledCompose(t, "filebrowser", [][2]string{{"web", "running"}, {"worker", "running"}})

	app := Registry["filebrowser"]
	issues := PreCheck(app, app.DefaultPort)
	for _, issue := range issues {
		if strings.Contains(issue, "is already running") {
			return
		}
	}
	t.Errorf("PreCheck issues = %q, want one saying filebrowser is already running", issues)
}
