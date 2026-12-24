package install

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestATakenPortNamesWhoHasIt(t *testing.T) {
	const hint = ".\n    Pick a different port: --port <number> on the command line, or the port argument of install_app"
	for _, tt := range []struct{ name, process, ps, want string }{
		{"free", "", "web\t0.0.0.0:8080->80/tcp", ""},
		{"nobody can say", unknownProcess, "", "port 18441 is already in use by another process" + hint},
		{"a process", "nginx (PID 456)", "", "port 18441 is already in use by nginx (PID 456)" + hint},
		{"a container on loopback", unknownProcess, "db\t5432/tcp\nweb\t127.0.0.1:18441->80/tcp", `port 18441 is already in use by container "web"` + hint},
		// What holds the port for it is Docker's own process.
		{"a container, asked by root", "docker-pr (PID 9)", "web\t0.0.0.0:18441->80/tcp, [::]:18441->80/tcp", `port 18441 is already in use by container "web"` + hint},
		{"a container in a VM", "", "web\t0.0.0.0:18441->80/tcp", `port 18441 is already in use by container "web"` + hint},
		{"in a range", unknownProcess, "web\t0.0.0.0:18440-18442->80-82/tcp", `port 18441 is already in use by container "web"` + hint},
		{"the same number for UDP", "", "web\t0.0.0.0:18441->53/udp", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			withFakeDocker(t)
			withMockInstalled(t, map[string]installedApp{})
			withMockPortCheck(t, func(string) string { return tt.process })
			real := dockerStdout
			t.Cleanup(func() { dockerStdout = real })
			dockerStdout = func(args ...string) (string, error) {
				if args[0] == "ps" {
					return tt.ps, nil
				}
				return "", nil
			}
			if got := strings.Join(PreCheck(Registry["uptime-kuma"], "18441"), "\n"); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// The API reference and the MCP page show this answer.
func TestTheDocsShowTheTakenPortHintThatIsSent(t *testing.T) {
	withFakeDocker(t)
	withMockInstalled(t, map[string]installedApp{})
	withMockPortCheck(t, func(string) string { return "nginx (PID 456)" })
	_, hint, _ := strings.Cut(PreCheck(Registry["uptime-kuma"], "18441")[0], "\n")
	hint = strings.TrimSpace(hint)
	for _, page := range []string{"../../docs/openapi/homebutler.yaml", "../../docs/docs/mcp/install.mdx"} {
		data, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		if hint == "" || !strings.Contains(string(data), hint) {
			t.Errorf("%s does not have %q", page, hint)
		}
	}
}

// ss shows an ordinary user that a port is taken and not by whom.
func TestAPortWithoutAProcessIsTaken(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts as lsof and ss")
	}
	dir := t.TempDir()
	for name, script := range map[string]string{
		"lsof": "#!/bin/sh\nexit 1\n",
		"ss":   "#!/bin/sh\necho 'LISTEN 0 4096 127.0.0.1:18441 0.0.0.0:*'\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if got := portInUseBy("18441"); got != unknownProcess {
		t.Errorf("got %q", got)
	}
	if got := portInUseBy("18442"); got != "" {
		t.Errorf("a free port: %q", got)
	}
}

// Starting a daemon that runs is not what a user without the docker group needs.
func TestAUserWithoutDockerIsNotToldToStartIt(t *testing.T) {
	for _, tt := range []struct{ name, said, want, not string }{
		{"no right to it", "Server:\nERROR: permission denied while trying to connect to the docker API at unix:///var/run/docker.sock", "this user may not use Docker", "systemctl start"},
		{"not running", "ERROR: Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?", "docker daemon is not running.\n    Try: sudo systemctl start docker", "may not use"},
		{"neither", "context \"nas\": context not found", "docker did not answer: context \"nas\"", "systemctl start"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			withFakeDocker(t)
			real := dockerCmd
			t.Cleanup(func() { dockerCmd = real })
			dockerCmd = func(...string) (string, error) { return tt.said, errors.New("exit status 1") }
			got := strings.Join(PreCheck(Registry["uptime-kuma"], "18441"), "\n")
			if !strings.Contains(got, tt.want) || strings.Contains(got, tt.not) {
				t.Errorf("got %q", got)
			}
		})
	}
}
