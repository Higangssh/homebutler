package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/notify"
)

func TestNotifyTestWithNothingToSendThroughIsAnError(t *testing.T) {
	for want, n := range map[string]notify.ProviderConfig{
		"add one under notify: in /etc/hb.yaml": {},
		"ntfy in /etc/hb.yaml lacks a required": {Ntfy: &notify.NtfyConfig{URL: "https://ntfy.example"}},
	} {
		_, err := NewServer(&config.Config{Path: "/etc/hb.yaml", Notify: n}, "test").executeTool("notify_test", nil)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want it to say %q", err, want)
		}
	}
}

// numbered is a log of n lines, each naming its number.
func numbered(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %06d of the log é\n", i)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// 100000 lines were 1.6 MB in an agent's conversation, or cut by its client
// without a word.
func TestDockerLogsAnswersWithTheNewestWholeLines(t *testing.T) {
	check := func(t *testing.T, answer any, command string) {
		t.Helper()
		r, ok := answer.(*docker.LogsResult)
		if !ok {
			t.Fatalf("answered %T", answer)
		}
		if !r.Truncated || len(r.Logs) > maxLogBytes || len(r.Logs) < maxLogBytes-100 {
			t.Fatalf("truncated=%v, %d bytes", r.Truncated, len(r.Logs))
		}
		lines := strings.Split(r.Logs, "\n")
		if first := lines[0]; !strings.HasPrefix(first, "line ") || !strings.HasSuffix(first, " é") {
			t.Errorf("the first line is cut: %q", first)
		}
		if last := lines[len(lines)-1]; last != "line 020000 of the log é" {
			t.Errorf("the newest line is not last: %q", last)
		}
		if want := fmt.Sprintf("Only the newest %d of 20000 lines", len(lines)); !strings.HasPrefix(r.Note, want) || !strings.Contains(r.Note, command) {
			t.Errorf("note = %q, want %q and %q", r.Note, want, command)
		}
	}
	args := func(server string) map[string]any {
		return map[string]any{"name": "web", "lines": 20000, "server": server}
	}

	t.Run("here", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("uses a shell script as docker")
		}
		dir := t.TempDir()
		log := filepath.Join(dir, "log")
		if err := os.WriteFile(log, []byte(numbered(20000)), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\ncat '"+log+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		s, _ := newTestServer()
		answer, err := s.executeTool("docker_logs", args(""))
		if err != nil {
			t.Fatal(err)
		}
		check(t, answer, "run homebutler docker logs web 20000 for all")
	})
	t.Run("on a server", func(t *testing.T) {
		saved := runRemote
		t.Cleanup(func() { runRemote = saved })
		runRemote = func(*config.ServerConfig, ...string) ([]byte, error) {
			return json.Marshal(docker.LogsResult{Container: "web", Lines: "20000", Logs: numbered(20000)})
		}
		answer, err := remoteServer(t).executeTool("docker_logs", args("pi"))
		if err != nil {
			t.Fatal(err)
		}
		check(t, answer, "homebutler docker logs web 20000 --server pi for all")
	})
}

func TestLogsThatFitAreLeftAlone(t *testing.T) {
	fits := &docker.LogsResult{Container: "web", Lines: "50", Logs: strings.Repeat("x", maxLogBytes)}
	if got := capLogs(fits, ""); got.Truncated || got.Note != "" || got.Logs != fits.Logs {
		t.Errorf("%d bytes were cut: %q", maxLogBytes, got.Note)
	}
	// Lines that end exactly where the limit does: none of them is half.
	line := strings.Repeat("y", 1023) + "\n"
	got := capLogs(&docker.LogsResult{Logs: "old\n" + strings.Repeat(line, 64)[:maxLogBytes-1] + "z"}, "")
	if !strings.HasPrefix(got.Note, "Only the newest 64 of 65 lines") || !strings.HasPrefix(got.Logs, "yyy") {
		t.Errorf("note = %q", got.Note)
	}
	long := capLogs(&docker.LogsResult{Logs: strings.Repeat("é", maxLogBytes) + "z"}, "")
	if !utf8.ValidString(long.Logs) || !strings.HasSuffix(long.Logs, "éz") || !strings.Contains(long.Note, "the end of the newest line") {
		t.Errorf("one long line: valid=%v note=%q", utf8.ValidString(long.Logs), long.Note)
	}
}
