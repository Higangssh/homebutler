package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// screen is what a terminal showed so far.
type screen struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (s *screen) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.Write(b)
}

func (s *screen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.String()
}

// The wizard showed an SSH password while it was typed. What a terminal echoes
// is only seen on one, so this runs it on a pty and answers each question once
// it is there.
func TestInitDoesNotShowThePasswordThatIsTyped(t *testing.T) {
	homebutler, _ := built(t)
	if _, err := exec.LookPath("script"); err != nil {
		t.Skip("script(1) is not available to provide a pty")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "script", "-q", "/dev/null", homebutler, "init")
	case "linux":
		cmd = exec.CommandContext(ctx, "script", "-qec", "'"+homebutler+"' init", "/dev/null")
	default:
		t.Skipf("no script(1) invocation known for %s", runtime.GOOS)
	}
	home := t.TempDir()
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "TERM=dumb", "USER=robin", "SHELL=/bin/sh"}
	var out screen
	cmd.Stdout, cmd.Stderr = &out, &out
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	// Nothing listens on port 1. Trying again asks for the password again.
	for _, step := range [][2]string{
		{"Name for this machine", "here"}, {"Add a remote server?", "y"},
		{"Name (Enter", "nas"}, {"Host/IP", "127.0.0.1"}, {"SSH user", ""}, {"SSH port", "1"},
		{"Auth method", "password"}, {"Password:", "hunter2"},
		{"Choice", "2"}, {"Add a remote server?", ""}, {"Save config?", ""},
	} {
		seen := out.String()
		for !strings.Contains(seen, step[0]) || !strings.HasSuffix(strings.TrimRight(seen, " "), ":") {
			if ctx.Err() != nil {
				t.Fatalf("no %q:\n%s", step[0], out.String())
			}
			time.Sleep(20 * time.Millisecond)
			seen = out.String()
		}
		// The echo goes off just after the prompt is printed.
		time.Sleep(200 * time.Millisecond)
		if _, err := in.Write([]byte(step[1] + "\n")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "hunter2") {
		t.Errorf("the password is on the screen:\n%s", out.String())
	}
	config, err := os.ReadFile(filepath.Join(home, ".config", "homebutler", "config.yaml"))
	if err != nil || !strings.Contains(string(config), "password: hunter2") {
		t.Errorf("%v\n%s", err, config)
	}
}
