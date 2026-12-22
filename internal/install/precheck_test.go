package install

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestATakenPortNamesWhoHasIt(t *testing.T) {
	const hint = ".\n    Use --port <number> to pick a different port"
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
