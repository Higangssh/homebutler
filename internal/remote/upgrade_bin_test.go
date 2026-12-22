package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/config"
)

// binServer is a server whose commands run in a real shell with a home of its
// own, and a GitHub that has release 9.9.9 for it.
type binServer struct {
	home string
	cfg  *config.ServerConfig
}

// printsVersion stands in for a homebutler binary. It has no #! line, as a
// binary has none; the shell runs it all the same.
func printsVersion(v string) string { return "echo 'homebutler " + v + " (built test)'\n" }

func newBinServer(t *testing.T, bin string) binServer {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the server side is a POSIX shell")
	}
	if _, err := exec.LookPath("scp"); err != nil {
		t.Skip("no scp to receive the upload")
	}
	home := t.TempDir()
	server := startTestSSHServerIO(t, func(cmd string, stdin io.Reader, stdout, stderr io.Writer) uint32 {
		c := exec.Command("/bin/sh", "-c", cmd)
		c.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		c.Dir = home
		c.Stdin, c.Stdout, c.Stderr = stdin, stdout, stderr
		c.WaitDelay = 2 * time.Second
		if err := c.Run(); err != nil {
			return 1
		}
		return 0
	})
	t.Cleanup(server.cleanup)
	writeKnownHostsForTest(t, server)

	archive := createTarGz(t, "homebutler", []byte(printsVersion("9.9.9")))
	sum := sha256.Sum256(archive)
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "checksums.txt") {
			_, _ = w.Write(archive)
			return
		}
		for _, goos := range []string{"linux", "darwin"} {
			for _, arch := range []string{"amd64", "arm64"} {
				_, _ = fmt.Fprintf(w, "%s  homebutler_9.9.9_%s_%s.tar.gz\n", hex.EncodeToString(sum[:]), goos, arch)
			}
		}
	}))
	t.Cleanup(github.Close)
	saved := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = saved })
	http.DefaultTransport = &testTransport{wrapped: saved, override: func(req *http.Request) *http.Request {
		moved, _ := http.NewRequest(req.Method, github.URL+req.URL.Path, nil)
		return moved
	}}

	host, portStr, err := net.SplitHostPort(server.addr)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	return binServer{home: home, cfg: &config.ServerConfig{
		Name: "pi", Host: host, Port: port, User: "tester", AuthMode: "password", Password: "secret", BinPath: bin,
	}}
}

func (s binServer) write(t *testing.T, path, content string) {
	t.Helper()
	path = filepath.Join(s.home, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (s binServer) read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(s.home, path))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The version read, the file replaced and the file checked are the one bin
// names. There is another homebutler on the PATH that is up to date, which is
// what upgrade used to read and call the server's.
func TestUpgradeGoesByTheBinTheConfigNames(t *testing.T) {
	for _, c := range []struct{ name, bin, file string }{
		{"spaces", "~/my apps/home butler", "my apps/home butler"},
		{"a quote", "$HOME/it's here/homebutler", "it's here/homebutler"},
		{"a name, found as Run finds it", "homebutler-beta", "bin/homebutler-beta"},
		{"no bin", "", ".local/bin/homebutler"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newBinServer(t, c.bin)
			if c.bin != "" {
				s.write(t, ".local/bin/homebutler", printsVersion("9.9.9"))
			}
			s.write(t, c.file, printsVersion("1.0.0"))

			got := RemoteUpgrade(s.cfg, "9.9.9")
			if got.Status != "upgraded" || got.PrevVersion != "1.0.0" || got.NewVersion != "9.9.9" {
				t.Fatalf("%+v", got)
			}
			if s.read(t, c.file) != printsVersion("9.9.9") {
				t.Errorf("%s was not replaced", c.file)
			}
		})
	}
}

func TestUpgradeSaysWhenItCannotUpgradeTheBin(t *testing.T) {
	t.Run("nothing there", func(t *testing.T) {
		s := newBinServer(t, "/nowhere/homebutler")
		s.write(t, ".local/bin/homebutler", printsVersion("9.9.9"))
		got := RemoteUpgrade(s.cfg, "9.9.9")
		if got.Status != "error" || !strings.Contains(got.Message, "/nowhere/homebutler") || strings.Contains(got.Message, "deploy") {
			t.Errorf("%+v", got)
		}
	})
	// A wrapper answers `version` with the version of what it runs. Written
	// over, it no longer wraps anything.
	t.Run("a script", func(t *testing.T) {
		s := newBinServer(t, "~/wrapper")
		script := "#!/bin/sh\n" + printsVersion("1.0.0")
		s.write(t, "wrapper", script)
		got := RemoteUpgrade(s.cfg, "9.9.9")
		if got.Status != "error" || got.PrevVersion != "1.0.0" || !strings.Contains(got.Message, "is a script") {
			t.Errorf("%+v", got)
		}
		if s.read(t, "wrapper") != script {
			t.Error("the script was written over")
		}
	})
	t.Run("another program", func(t *testing.T) {
		s := newBinServer(t, "~/other")
		s.write(t, "other", "echo 'Docker version 29.0.0'\n")
		if got := RemoteUpgrade(s.cfg, "9.9.9"); got.Status != "error" || !strings.Contains(got.Message, "Docker version 29.0.0") {
			t.Errorf("%+v", got)
		}
		if s.read(t, "other") != "echo 'Docker version 29.0.0'\n" {
			t.Error("another program was written over")
		}
	})
	t.Run("not writable", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can write anything")
		}
		s := newBinServer(t, "~/homebutler")
		s.write(t, "homebutler", printsVersion("1.0.0"))
		if err := os.Chmod(filepath.Join(s.home, "homebutler"), 0o555); err != nil {
			t.Fatal(err)
		}
		got := RemoteUpgrade(s.cfg, "9.9.9")
		if got.Status != "error" || !strings.Contains(got.Message, "homebutler upgrade --local") || strings.Contains(got.Message, "deploy") {
			t.Errorf("%+v", got)
		}
	})
	t.Run("a command in the path", func(t *testing.T) {
		s := newBinServer(t, "~/x'; touch pwned; echo '")
		if got := RemoteUpgrade(s.cfg, "9.9.9"); got.Status != "error" {
			t.Errorf("%+v", got)
		}
		if _, err := os.Stat(filepath.Join(s.home, "pwned")); err == nil {
			t.Error("bin was run as shell code")
		}
	})
}

// A failure that names the version of the server's homebutler names the one
// that refused the command.
func TestAVersionMismatchNamesTheBinTheConfigNames(t *testing.T) {
	s := newBinServer(t, "~/hb")
	s.write(t, ".local/bin/homebutler", printsVersion("9.9.9"))
	s.write(t, "hb", "[ \"$1\" = version ] && { "+strings.TrimSpace(printsVersion("1.0.0"))+"; exit; }\necho 'error: unknown command' >&2; exit 1\n")
	_, err := Run(s.cfg, "actions")
	if err == nil || !strings.Contains(err.Error(), "is 1.0.0") {
		t.Errorf("%v", err)
	}
}
