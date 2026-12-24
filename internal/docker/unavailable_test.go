package docker

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// failingDocker puts a docker on PATH that prints said and exits 1.
func failingDocker(t *testing.T, said string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as docker")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "said"), []byte(said), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncat '" + filepath.Join(dir, "said") + "' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestWhyDockerDidNotAnswer(t *testing.T) {
	const denied = "permission denied while trying to connect to the docker API at unix:///var/run/docker.sock"
	for _, tt := range []struct {
		name, said string
		is         error
		starts     string
	}{
		{"no right to the socket", denied, ErrNoAccess, "this user may not use Docker: " + denied},
		{"the same before docker 28", "Got permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock: dial unix /var/run/docker.sock: connect: permission denied",
			ErrNoAccess, "this user may not use Docker: Got permission denied"},
		{"the same from docker info", "Client:\n Version: 29\n\nServer:\nERROR: " + denied + "\nerrors pretty printing info", ErrNoAccess, "this user may not use Docker: " + denied},
		{"daemon down", "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?",
			ErrNotRunning, "docker daemon is not running: Cannot connect to the Docker daemon"},
		{"daemon down, docker 28 on", "failed to connect to the docker API at unix:///var/run/docker.sock; check if the path is correct and if the daemon is running: dial unix /var/run/docker.sock: connect: no such file or directory",
			ErrNotRunning, "docker daemon is not running: failed to connect"},
		// The warning is about a file of docker's, not about the daemon.
		{"something else, after a warning", "WARNING: Error loading config file: open /home/sam/.docker/config.json: permission denied\ncontext \"nas\": context not found",
			nil, `docker did not answer: context "nas": context not found`},
		{"nothing said", "", nil, "docker did not answer: exit status 1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			failingDocker(t, tt.said)
			_, listErr := List()
			_, statsErr := Stats()
			for what, err := range map[string]error{"List": listErr, "Stats": statsErr} {
				if err == nil || !strings.HasPrefix(err.Error(), tt.starts) {
					t.Errorf("%s: got %v, want it to start with %q", what, err, tt.starts)
				}
				for _, is := range []error{ErrNoAccess, ErrNotRunning} {
					if errors.Is(err, is) != (is == tt.is) {
						t.Errorf("%s: errors.Is(%v, %v) = %v", what, err, is, errors.Is(err, is))
					}
				}
			}
		})
	}
}

func TestNoAccessSaysHowToGetIt(t *testing.T) {
	err := Unavailable("dial unix /var/run/docker.sock: connect: permission denied", errors.New("exit status 1"))
	if has := strings.Contains(err.Error(), "usermod -aG docker "); has != (runtime.GOOS == "linux") {
		t.Errorf("on %s: %v", runtime.GOOS, err)
	}
}

// The output of a failed docker logs can hold lines of the log itself.
func TestLogsSaysWhyItFailed(t *testing.T) {
	failingDocker(t, "a line of the log\nError response from daemon: No such container: web\n")
	_, err := Logs("web", "50")
	if want := "failed to get logs for web: Error response from daemon: No such container: web"; err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}
