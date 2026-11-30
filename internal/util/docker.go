package util

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

var (
	dockerHostOnce sync.Once
)

// EnsureDockerHost detects the docker socket and sets DOCKER_HOST if needed.
// Call this once before any docker command. Safe to call multiple times.
func EnsureDockerHost() {
	dockerHostOnce.Do(func() {
		// Already set by user — respect it
		if os.Getenv("DOCKER_HOST") != "" {
			return
		}

		// Default socket works
		if _, err := os.Stat("/var/run/docker.sock"); err == nil {
			return
		}

		// Try colima (macOS)
		home, err := os.UserHomeDir()
		if err != nil {
			return
		}
		colimaSock := home + "/.colima/default/docker.sock"
		if _, err := os.Stat(colimaSock); err == nil {
			os.Setenv("DOCKER_HOST", "unix://"+colimaSock)
			return
		}

		// Try podman
		uid := os.Getuid()
		podmanSock := "/run/user/" + strconv.Itoa(uid) + "/podman/podman.sock"
		if _, err := os.Stat(podmanSock); err == nil {
			os.Setenv("DOCKER_HOST", "unix://"+podmanSock)
			return
		}
	})
}

// DockerSocket returns the path to the docker socket.
// Priority: /var/run/docker.sock → ~/.colima/default/docker.sock →
// ~/Library/Containers/com.docker.docker/Data/docker.sock
func DockerSocket() string {
	// Default Linux socket
	if _, err := os.Stat("/var/run/docker.sock"); err == nil {
		return "/var/run/docker.sock"
	}

	home, _ := os.UserHomeDir()

	// macOS colima
	colimaSock := home + "/.colima/default/docker.sock"
	if _, err := os.Stat(colimaSock); err == nil {
		return colimaSock
	}

	// macOS Docker Desktop
	desktopSock := home + "/Library/Containers/com.docker.docker/Data/docker.sock"
	if _, err := os.Stat(desktopSock); err == nil {
		return desktopSock
	}

	// Fallback to default
	return "/var/run/docker.sock"
}

// DockerCmd runs a docker command with proper socket detection.
func DockerCmd(args ...string) (string, error) {
	EnsureDockerHost()
	return RunCmd("docker", args...)
}

// DockerOutput runs a docker command like DockerCmd but returns stdout alone,
// for output that is parsed: compose writes its warnings (an unset variable,
// an obsolete version key) to stderr, and DockerCmd would hand them over as
// if they were part of the answer. On failure the error carries stderr.
func DockerOutput(args ...string) (string, error) {
	EnsureDockerHost()
	var stderr bytes.Buffer
	cmd := exec.Command("docker", args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			err = fmt.Errorf("%w: %s", err, msg)
		}
	}
	return strings.TrimSpace(string(out)), err
}
