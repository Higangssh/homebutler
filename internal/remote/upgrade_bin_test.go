package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

// binServer is a server whose commands run for real with a home of its own,
// and a GitHub that has release 9.9.9 for it. The login shell there is not a
// POSIX one: see loginWords.
type binServer struct {
	home string
	cfg  *config.ServerConfig
}

// printsVersion stands in for a homebutler binary. It has no #! line, as a
// binary has none; the shell runs it all the same.
func printsVersion(v string) string { return "echo 'homebutler " + v + " (built test)'\n" }

func newBinServer(t *testing.T, bin string) binServer {
	t.Helper()
	return newBinServerReleasing(t, bin, printsVersion("9.9.9"))
}

// newBinServerReleasing has release as the binary in release 9.9.9. The
// server's PATH starts with a folder "path" in its home.
func newBinServerReleasing(t *testing.T, bin, release string) binServer {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the server side is a POSIX shell")
	}
	if _, err := exec.LookPath("scp"); err != nil {
		t.Skip("no scp to receive the upload")
	}
	home := t.TempDir()
	server := startTestSSHServerIO(t, func(cmd string, stdin io.Reader, stdout, stderr io.Writer) uint32 {
		if strings.Contains(cmd, "test -w /usr/local/bin") {
			return 1 // deploy would go on to install into the one of this machine
		}
		words, err := loginWords(cmd, home)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 127
		}
		c := exec.CommandContext(t.Context(), words[0], words[1:]...)
		c.Path = words[0]
		for _, dir := range []string{home + "/path", "/usr/bin", "/bin"} {
			if _, err := os.Stat(dir + "/" + words[0]); err == nil {
				c.Path, c.Err = dir+"/"+words[0], nil
				break
			}
		}
		c.Env = []string{"HOME=" + home, "PATH=" + home + "/path:/usr/bin:/bin"}
		c.Dir = home
		c.Stdout, c.Stderr = stdout, stderr
		c.WaitDelay = 2 * time.Second
		// Copied here and not by Run, which would wait for the client to
		// close its end after the command is gone. sshd does not.
		in, err := c.StdinPipe()
		if err != nil {
			return 1
		}
		go func() { _, _ = io.Copy(in, stdin); _ = in.Close() }()
		if err := c.Run(); err != nil {
			return 1
		}
		return 0
	})
	t.Cleanup(server.cleanup)
	writeKnownHostsForTest(t, server)

	archive := createTarGz(t, "homebutler", []byte(release))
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

// loginWords is cmd as the login shell on the server reads it. It takes what
// sh, fish and tcsh read alike, which is one command of quoted words, and
// refuses the rest: fish has no `p=x` and no `while …; do`, tcsh no
// `2>/dev/null` and no `export`, and between single quotes fish reads \\ and \'
// as one character where the others read two.
func loginWords(cmd, home string) ([]string, error) {
	refuse := func(what string) ([]string, error) {
		return nil, fmt.Errorf("login shell: unsupported use of %s in: %s", what, cmd)
	}
	words, word, in := []string{}, "", false
	for i := 0; i < len(cmd); i++ {
		switch c := cmd[i]; c {
		case ' ':
			if in {
				words, word, in = append(words, word), "", false
			}
		case '\'':
			end := strings.IndexByte(cmd[i+1:], '\'')
			if end < 0 {
				return refuse("a quote")
			}
			quoted := cmd[i+1 : i+1+end]
			if strings.Contains(quoted, `\\`) || strings.HasSuffix(quoted, `\`) {
				return refuse("a backslash between quotes")
			}
			word, in, i = word+quoted, true, i+1+end
		case '\\':
			i++
			if i == len(cmd) {
				return refuse("a backslash")
			}
			word, in = word+cmd[i:i+1], true
		case '"':
			rest, ok := strings.CutPrefix(cmd[i:], `"$HOME"`)
			if !ok {
				return refuse("double quotes")
			}
			word, in, i = word+home, true, len(cmd)-len(rest)-1
		case '=', ';', '&', '|', '<', '>', '(', ')', '{', '}', '$', '`', '*', '?', '~', '#', '!', '\n':
			return refuse(string(c))
		default:
			word, in = word+string(c), true
		}
	}
	if in {
		words = append(words, word)
	}
	if len(words) == 0 {
		return refuse("nothing")
	}
	return words, nil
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

// Where deploy could not write to /usr/local/bin it left a second homebutler in
// ~/.local/bin, which is the one commands run there.
func TestUpgradeLooksAtTheHomebutlerThatCommandsRun(t *testing.T) {
	s := newBinServer(t, "")
	s.write(t, "path/homebutler", printsVersion("9.9.9"))
	s.write(t, ".local/bin/homebutler", printsVersion("1.0.0"))
	if got := RemoteUpgrade(s.cfg, "9.9.9"); got.Status != "upgraded" || got.PrevVersion != "1.0.0" {
		t.Errorf("%+v", got)
	}
	if s.read(t, ".local/bin/homebutler") != printsVersion("9.9.9") {
		t.Error("the one in use was not replaced")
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
		// The folder too: whoever may write there may replace the file.
		for _, path := range []string{s.home + "/homebutler", s.home} {
			if err := os.Chmod(path, 0o555); err != nil {
				t.Fatal(err)
			}
		}
		t.Cleanup(func() { _ = os.Chmod(s.home, 0o755) })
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

// Linux refuses to open a program for writing while it runs, so upgrade and
// deploy failed with "Text file busy" on every server with a watch service. The
// scp here refuses to write to the file as that kernel does.
func busyServer(t *testing.T, path string) binServer {
	t.Helper()
	s := newBinServer(t, "~/"+path)
	scp, err := exec.LookPath("scp")
	if err != nil {
		t.Skip("no scp to receive the upload")
	}
	s.write(t, "path/scp", `#!/bin/sh
for file; do :; done
if [ "$file" -ef "$HOME/`+path+`" ]; then
  printf '\001scp: %s: Text file busy\n' "$file"
  exit 1
fi
exec `+scp+` "$@"
`)
	s.write(t, path, printsVersion("1.0.0"))
	return s
}

// names is what is in a folder of the server.
func (s binServer) names(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(s.home, dir))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, " ")
}

func TestUpgradeReplacesABinaryThatIsRunning(t *testing.T) {
	s := busyServer(t, "bin/homebutler")
	file := filepath.Join(s.home, "bin/homebutler")
	if err := os.Chmod(file, 0o750); err != nil {
		t.Fatal(err)
	}
	running, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = running.Close() }()

	if got := RemoteUpgrade(s.cfg, "9.9.9"); got.Status != "upgraded" || got.NewVersion != "9.9.9" {
		t.Fatalf("%+v", got)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o750 {
		t.Errorf("mode %v, %v; want the 0750 it had", info.Mode(), err)
	}
	if old, _ := io.ReadAll(running); string(old) != printsVersion("1.0.0") {
		t.Errorf("the file that was running was written to: %q", old)
	}
	if names := s.names(t, "bin"); names != "homebutler" {
		t.Errorf("left behind: %s", names)
	}
}

// Homebrew and people with a build of their own put a link on the PATH. The
// file it leads to is the one to replace, and the link stays one.
func TestUpgradeReplacesWhatALinkPointsAt(t *testing.T) {
	s := busyServer(t, "Cellar/1.0 x/homebutler")
	s.cfg.BinPath = "~/bin/homebutler"
	if err := os.MkdirAll(filepath.Join(s.home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for link, to := range map[string]string{"bin/homebutler": "../current", "current": s.home + "/Cellar/1.0 x/homebutler"} {
		if err := os.Symlink(to, filepath.Join(s.home, link)); err != nil {
			t.Fatal(err)
		}
	}
	if got := RemoteUpgrade(s.cfg, "9.9.9"); got.Status != "upgraded" {
		t.Fatalf("%+v", got)
	}
	if to, err := os.Readlink(filepath.Join(s.home, "bin/homebutler")); err != nil || to != "../current" {
		t.Errorf("the link is %q, %v", to, err)
	}
	if s.read(t, "Cellar/1.0 x/homebutler") != printsVersion("9.9.9") {
		t.Error("the file behind the links was not replaced")
	}
	if names := s.names(t, "Cellar/1.0 x"); names != "homebutler" {
		t.Errorf("left behind: %s", names)
	}
}

// ~/bin is a link to ~/data/bin, and the link in it says ../opt. That is
// ~/data/opt on the server and ~/opt when the name alone is read, so the new
// binary went to a folder that need not be on the same disk, or was not there.
func TestUpgradeFollowsARelativeLinkInALinkedFolder(t *testing.T) {
	for _, decoy := range []bool{false, true} {
		s := busyServer(t, "data/opt/homebutler")
		s.cfg.BinPath = "~/bin/homebutler"
		if err := os.MkdirAll(filepath.Join(s.home, "data/bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if decoy {
			if err := os.Mkdir(filepath.Join(s.home, "opt"), 0o555); err != nil {
				t.Fatal(err)
			}
		}
		for link, to := range map[string]string{"bin": "data/bin", "data/bin/homebutler": "../opt/homebutler"} {
			if err := os.Symlink(to, filepath.Join(s.home, link)); err != nil {
				t.Fatal(err)
			}
		}
		if got := RemoteUpgrade(s.cfg, "9.9.9"); got.Status != "upgraded" {
			t.Errorf("a folder at the wrong place %v: %+v", decoy, got)
		}
		if s.read(t, "data/opt/homebutler") != printsVersion("9.9.9") || s.names(t, "data/opt") != "homebutler" || s.names(t, "data/bin") != "homebutler" {
			t.Errorf("a folder at the wrong place %v: %s", decoy, s.names(t, "data/opt"))
		}
	}
}

// An answer that is not one was reported as "is on the server: <nil>".
func TestAnAnswerThatIsNoneIsShown(t *testing.T) {
	server := startTestSSHServer(t, func(cmd string) (string, uint32) {
		if strings.HasPrefix(cmd, "p=") || strings.Contains(cmd, "mktemp") || strings.HasPrefix(cmd, "printf") {
			return "Welcome!\n", 0
		}
		return "", 1
	})
	defer server.cleanup()
	client := dialTestSSHClient(t, server.addr)
	defer func() { _ = client.Close() }()
	_, _, home := detectInstallDir(client)
	for what, err := range map[string]error{
		"beside it": install(client, nil, "/x/homebutler", false),
		"sudo":      install(client, nil, "/x/homebutler", true),
		"home":      home,
	} {
		if err == nil || !strings.Contains(err.Error(), `answered "Welcome!"`) || strings.Contains(err.Error(), "nil") {
			t.Errorf("%s: %v", what, err)
		}
	}
}

func TestAFailedUpgradeLeavesTheOldBinaryAndNothingElse(t *testing.T) {
	for name, stub := range map[string][2]string{
		"the upload": {"path/scp", "#!/bin/sh\nprintf '\\001scp: No space left on device\\n'\nexit 1\n"},
		"the rename": {"path/mv", "#!/bin/sh\necho 'mv: Operation not permitted' >&2\nexit 1\n"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newBinServer(t, "~/bin/homebutler")
			s.write(t, "bin/homebutler", printsVersion("1.0.0"))
			s.write(t, stub[0], stub[1])
			got := RemoteUpgrade(s.cfg, "9.9.9")
			if got.Status != "error" || !strings.Contains(got.Message, "No space left") && !strings.Contains(got.Message, "not permitted") {
				t.Errorf("%+v", got)
			}
			if s.read(t, "bin/homebutler") != printsVersion("1.0.0") || s.names(t, "bin") != "homebutler" {
				t.Errorf("the folder holds %s", s.names(t, "bin"))
			}
		})
	}
}

// A folder that cannot be written to while the file in it can was upgraded
// before, by writing over the file, and still is while nothing runs it.
func TestUpgradeWritesOverABinaryInAFolderItCannotWriteTo(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anything")
	}
	readOnly := func(s binServer) {
		dir := filepath.Join(s.home, "bin")
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	}
	idle := newBinServer(t, "~/bin/homebutler")
	idle.write(t, "bin/homebutler", printsVersion("1.0.0"))
	readOnly(idle)
	if got := RemoteUpgrade(idle.cfg, "9.9.9"); got.Status != "upgraded" {
		t.Errorf("%+v", got)
	}
	busy := busyServer(t, "bin/homebutler")
	readOnly(busy)
	if got := RemoteUpgrade(busy.cfg, "9.9.9"); got.Status != "error" || !strings.Contains(got.Message, "stop it on the server") {
		t.Errorf("%+v", got)
	}
}

// deploy goes the same way where it does not need sudo, over a binary that
// runs and into a folder that has none. Through sudo, install(1) replaces it.
func TestDeployReplacesABinaryThatIsRunning(t *testing.T) {
	s := busyServer(t, "bin/homebutler")
	client := dialTestSSHClient(t, net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port)))
	defer func() { _ = client.Close() }()
	for _, file := range []string{"bin/homebutler", "path/homebutler"} {
		if err := install(client, []byte(printsVersion("9.9.9")), filepath.Join(s.home, file), false); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		info, err := os.Stat(filepath.Join(s.home, file))
		if err != nil || info.Mode().Perm() != 0o755 || s.read(t, file) != printsVersion("9.9.9") {
			t.Errorf("%s: %v, %v", file, info, err)
		}
	}

	s.write(t, "path/sudo", "#!/bin/sh\n[ \"$1\" = -n ] && shift\nexec \"$@\"\n")
	s.write(t, "bin/homebutler", printsVersion("1.0.0"))
	if err := install(client, []byte(printsVersion("9.9.9")), filepath.Join(s.home, "bin/homebutler"), true); err != nil {
		t.Fatal(err)
	}
	if s.read(t, "bin/homebutler") != printsVersion("9.9.9") || s.names(t, "bin") != "homebutler" {
		t.Errorf("through sudo: %s", s.names(t, "bin"))
	}
}

// deploy replaces a homebutler that is running and said nothing about the old
// version going on, which it can only do where there was one.
func TestDeployKnowsWhetherItReplacedAHomebutler(t *testing.T) {
	s := busyServer(t, ".local/bin/homebutler")
	s.cfg.BinPath = ""
	local := filepath.Join(t.TempDir(), "homebutler")
	if err := os.WriteFile(local, []byte(printsVersion("9.9.9")), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, replaced := range []bool{true, false} {
		got, err := Deploy(s.cfg, local, "")
		if err != nil || got.Status != "ok" || got.Replaced != replaced {
			t.Fatalf("replaced %v: %+v, %v", replaced, got, err)
		}
		if s.read(t, ".local/bin/homebutler") != printsVersion("9.9.9") {
			t.Error("not deployed")
		}
		if out, _ := json.Marshal(got); strings.Contains(strings.ToLower(string(out)), `replaced":`) {
			t.Errorf("the JSON has a new field: %s", out)
		}
		if err := os.Remove(filepath.Join(s.home, ".local/bin/homebutler")); err != nil {
			t.Fatal(err)
		}
	}
}

// What is checked afterwards is the file that was written. Asked by name, a
// server has another homebutler that answers, and a new binary that does not run
// passed as that one.
func TestUpgradeChecksTheFileItWrote(t *testing.T) {
	s := newBinServerReleasing(t, "", "exit 1\n")
	s.write(t, ".local/bin/homebutler", printsVersion("1.0.0"))
	s.write(t, "path/homebutler", printsVersion("9.9.9"))
	got := RemoteUpgrade(s.cfg, "9.9.9")
	if got.Status != "error" || got.PrevVersion != "1.0.0" || !strings.Contains(got.Message, "verification failed") {
		t.Errorf("%+v", got)
	}
	if s.read(t, ".local/bin/homebutler") != "exit 1\n" {
		t.Error("the one that commands run was not the one replaced")
	}
}

// A line break ends the header that names the file to scp, which wrote the
// rest of the name into the file and could wait for ever for more. Space at
// the end is lost from what the shell answers, which then names another file.
func TestUpgradeRefusesABinItCannotNameToTheServer(t *testing.T) {
	for _, bin := range []string{"~/a\nb", "~/homebutler ", "~/homebutler\n"} {
		t.Run(strconv.Quote(bin), func(t *testing.T) {
			s := newBinServer(t, bin)
			file := strings.TrimPrefix(bin, "~/")
			s.write(t, "homebutler", printsVersion("2.0.0"))
			s.write(t, file, printsVersion("1.0.0"))
			done := make(chan *UpgradeResult, 1)
			go func() { done <- RemoteUpgrade(s.cfg, "9.9.9") }()
			select {
			case got := <-done:
				if got.Status != "error" || got.PrevVersion != "1.0.0" || !strings.Contains(got.Message, "line break") {
					t.Errorf("%+v", got)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("upgrade did not return")
			}
			if s.read(t, file) != printsVersion("1.0.0") || s.read(t, "homebutler") != printsVersion("2.0.0") {
				t.Error("a file was written over")
			}
		})
	}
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
