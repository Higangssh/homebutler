package mcp

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/install"
)

// An update takes the signal for itself, so that it can undo what it did. It was
// still meant for the server. In a process of its own, since that one ends.
func TestASignalDuringAnUpdateEndsTheServer(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("there is no update there")
	}
	const inChild = "HOMEBUTLER_TEST_SIGNAL"
	if os.Getenv(inChild) == "" {
		child := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
		child.Env = append(os.Environ(), inChild+"=1")
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	dir := install.AppDir("vaultwarden")
	if err := errors.Join(os.MkdirAll(dir, 0o755), os.WriteFile(filepath.Join(dir, "docker-compose.yml"), nil, 0o644),
		os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nkill -INT $PPID\nexec /bin/sleep 5\n"), 0o755)); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	s := NewServer(&config.Config{}, "test")
	s.in = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"install_update","arguments":{"app":"vaultwarden"}}}
{"jsonrpc":"2.0","id":2,"method":"ping"}
`)
	s.out = &out
	if err := s.Run(); !errors.Is(err, backup.ErrInterrupted) || !strings.Contains(out.String(), "it was interrupted") || strings.Contains(out.String(), `"id":2`) {
		t.Errorf("%v\n%s", err, out.String())
	}
}
