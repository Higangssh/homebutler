package cmd

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/remote"
	"github.com/spf13/cobra"
)

// Every command the wizard offers has to exist. `homebutler tui` was offered
// here for six months without ever being one (#159): the TUI was `homebutler
// watch` when the wizard was written and is `homebutler watch tui` now, and the
// suggestion matched neither.
func TestNextStepsResolve(t *testing.T) {
	for _, step := range nextSteps {
		for _, command := range step.commands {
			if _, ok := resolveCommand(rootCmd, strings.Fields(command)); !ok {
				t.Errorf("init offers %q, which is not a command", "homebutler "+command)
			}
		}
	}
}

// The check is only worth having if it fails on the thing it was written for.
func TestResolveCommandRejectsUnknownCommand(t *testing.T) {
	if _, ok := resolveCommand(rootCmd, []string{"tui"}); ok {
		t.Fatal("bare tui resolved; it has never been a command")
	}
}

// resolveCommand walks the command tree, stopping at the first placeholder
// argument such as <container>, which is an argument rather than a subcommand.
func resolveCommand(root *cobra.Command, path []string) (*cobra.Command, bool) {
	current := root
	for _, name := range path {
		if strings.HasPrefix(name, "<") || strings.HasPrefix(name, "[") {
			return current, true
		}
		child, ok := childNamed(current, name)
		if !ok {
			return nil, false
		}
		current = child
	}
	return current, true
}

func childNamed(parent *cobra.Command, name string) (*cobra.Command, bool) {
	for _, child := range parent.Commands() {
		if child.Name() == name {
			return child, true
		}
		for _, alias := range child.Aliases {
			if alias == name {
				return child, true
			}
		}
	}
	return nil, false
}

// wizard runs init in a home of its own with answers on stdin and returns what
// it printed. login answers for the servers that are added.
type wizard struct {
	home     string
	terminal bool
	login    func(*config.ServerConfig) (string, error)
}

func newWizard(t *testing.T) *wizard {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("USER", "robin")
	t.Setenv("HOMEBUTLER_CONFIG", "")
	oldPath := cfgPath
	t.Cleanup(func() { cfgPath = oldPath })
	cfgPath = ""
	return &wizard{home: home, login: func(*config.ServerConfig) (string, error) { return "1.19.0", nil }}
}

func (w *wizard) path() string { return filepath.Join(w.home, ".config", "homebutler", "config.yaml") }

func (w *wizard) write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func (w *wizard) read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (w *wizard) run(t *testing.T, answers string) (string, error) {
	t.Helper()
	answersFile := filepath.Join(t.TempDir(), "answers")
	w.write(t, answersFile, answers, 0o600)
	in, err := os.Open(answersFile)
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	oldIn, oldOut, oldLogin, oldTerminal := os.Stdin, os.Stdout, checkLogin, stdinIsTerminal
	defer func() {
		os.Stdin, os.Stdout, checkLogin, stdinIsTerminal = oldIn, oldOut, oldLogin, oldTerminal
		_ = in.Close()
		_ = out.Close()
	}()
	os.Stdin, os.Stdout = in, out
	checkLogin, stdinIsTerminal = w.login, func() bool { return w.terminal }

	runErr := runInit()
	if _, err := out.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	said, err := io.ReadAll(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(said), runErr
}

// The wizard says to press Enter for the defaults. Doing so led to an empty
// "Name:" that came back for ever.
func TestPressingEnterThroughInitFinishes(t *testing.T) {
	w := newWizard(t)
	out, err := w.run(t, "\n\n\n")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cfg, err := config.Load(w.path())
	if err != nil || len(cfg.Servers) != 1 || !cfg.Servers[0].Local {
		t.Errorf("%+v, %v", cfg, err)
	}
	if !strings.Contains(out, "Add a remote server? [y/N]") || strings.Contains(out, "Name (Enter") {
		t.Errorf("the default is not no:\n%s", out)
	}

	// Somebody who chose to add servers gets yes once, and an empty name is
	// the way back.
	out, err = w.run(t, "\n\n\n\n\n")
	if err != nil || strings.Count(out, "Add a remote server? [Y/n]") != 1 || strings.Count(out, "Add a remote server? [y/N]") != 1 || strings.Count(out, "Name (Enter to go back)") != 1 {
		t.Errorf("%v\n%s", err, out)
	}
	if cfg, err := config.Load(w.path()); err != nil || len(cfg.Servers) != 1 {
		t.Errorf("%+v, %v", cfg, err)
	}
}

// At the end of the input it printed "Name:" until something killed it.
func TestInitStopsAtTheEndOfTheInput(t *testing.T) {
	w := newWizard(t)
	for _, answers := range []string{"\ny\n", "\ny\nnas\n", "\ny\nnas\n10.0.0.2\n\n\npassword\n"} {
		if out, err := w.run(t, answers); !errors.Is(err, errInputEnded) || len(out) > 2000 {
			t.Errorf("%q: %v, and %d bytes of output", answers, err, len(out))
		}
	}
	// Ctrl+D is somebody leaving, also where an answer has a default.
	w.terminal = true
	for _, answers := range []string{"", "\n", "\nn\n"} {
		if out, err := w.run(t, answers); !errors.Is(err, errInputEnded) {
			t.Errorf("%q at a terminal: %v\n%s", answers, err, out)
		}
	}
	if _, err := os.Stat(w.path()); err == nil {
		t.Error("a config was saved")
	}
}

// A new server was "connected!" when anything answered at its port, whatever
// the user and password were.
func TestInitSaysWhetherTheLoginWorks(t *testing.T) {
	const add = "\ny\nnas\n10.0.0.2\n\n\npassword\nhunter2\n"
	refused := &remote.Error{Class: remote.ClassAuthentication, Err: errors.New("[nas] SSH connection failed (10.0.0.2:22): unable to authenticate\n  → Config: /nowhere")}
	unknown := &remote.Error{Class: remote.ClassHostKey, Err: errors.New("[nas] this host is not in ~/.ssh/known_hosts\n  → homebutler trust nas")}
	changed := &remote.Error{Class: remote.ClassHostKey, Mismatch: true, Err: errors.New("[nas] KEY CHANGED")}
	for _, c := range []struct {
		name, version string
		err           error
		want          []string
		not           string
	}{
		{"ready", "1.19.0", nil, []string{"homebutler 1.19.0 is there"}, "First, for"},
		{"no homebutler", "", nil, []string{"not on that server yet", "    homebutler deploy --server nas\n"}, "Could not"},
		{"refused", "", refused, []string{"Could not sign in: [nas] SSH connection failed (10.0.0.2:22): unable to authenticate\n"}, "/nowhere"},
		{"not trusted", "", unknown, []string{"was not checked", "    homebutler trust nas\n", "    homebutler status --server nas\n"}, "Could not"},
		{"key changed", "", changed, []string{"was not checked", "KEY CHANGED", "nas: its host key could not be matched", "Find out why before you run `homebutler trust nas --reset`"}, "First, for"},
	} {
		w := newWizard(t)
		var asked config.ServerConfig
		w.login = func(s *config.ServerConfig) (string, error) { asked = *s; return c.version, c.err }
		out, err := w.run(t, add+"n\ny\n")
		if err != nil {
			t.Errorf("%s: %v\n%s", c.name, err, out)
		}
		if asked.Host != "10.0.0.2" || asked.User != "robin" || asked.Password != "hunter2" || asked.UseKeyAuth() {
			t.Errorf("%s: signed in as %+v", c.name, asked)
		}
		for _, want := range c.want {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q in\n%s", c.name, want, out)
			}
		}
		if strings.Contains(out, c.not) || strings.Contains(out, "hunter2") || strings.Contains(out, "connected!") {
			t.Errorf("%s:\n%s", c.name, out)
		}
		// A script that pipes its answers is not asked anything new.
		if cfg, err := config.Load(w.path()); err != nil || cfg.FindServer("nas") == nil {
			t.Errorf("%s: %+v, %v", c.name, cfg, err)
		}
	}
	for _, command := range [][]string{{"deploy", "--server"}, {"trust", "--reset"}, {"status", "--server"}} {
		cmd, _, err := rootCmd.Find(command[:1])
		if err != nil || cmd.Name() != command[0] || cmd.Flags().Lookup(command[1][2:]) == nil && cmd.InheritedFlags().Lookup(command[1][2:]) == nil {
			t.Errorf("init offers homebutler %s, which does not exist: %v", strings.Join(command, " "), err)
		}
	}
}

// An entry that failed was kept with "check settings later", and there was no
// way to correct it but starting over.
func TestInitLetsAFailedEntryBeCorrected(t *testing.T) {
	for _, c := range []struct {
		name, choice string
		port         int // 0 when the server is not in the config
	}{
		{"again", "\n" + "\n\n\n2222\n\n\n", 2222},
		{"keep", "2\n", 22},
		{"leave out", "3\n", 0},
	} {
		w := newWizard(t)
		w.terminal = true
		w.login = func(s *config.ServerConfig) (string, error) {
			if s.SSHPort() == 2222 {
				return "1.19.0", nil
			}
			return "", errors.New("[nas] connection refused")
		}
		out, err := w.run(t, "\ny\nnas\n10.0.0.2\npi\n\nkey\n~/k\n"+c.choice+"n\ny\n")
		if err != nil {
			t.Errorf("%s: %v\n%s", c.name, err, out)
			continue
		}
		cfg, err := config.Load(w.path())
		if err != nil {
			t.Fatal(err)
		}
		switch nas := cfg.FindServer("nas"); {
		case c.port == 0:
			if nas != nil {
				t.Errorf("%s: %+v", c.name, nas)
			}
		case nas == nil || nas.SSHPort() != c.port || nas.User != "pi" || nas.KeyFile != "~/k" || nas.Host != "10.0.0.2":
			t.Errorf("%s: %+v", c.name, nas)
		}
	}
}

// A host key that is not the recorded one may be somebody in the middle. The
// entry passed as fine, and the closing list had the command that accepts it.
func TestInitDoesNotPassAChangedHostKeyOn(t *testing.T) {
	for _, c := range []struct {
		choice string
		kept   bool
	}{{"2\n", true}, {"3\n", false}} {
		w := newWizard(t)
		w.terminal = true
		w.login = func(*config.ServerConfig) (string, error) {
			return "", &remote.Error{Class: remote.ClassHostKey, Mismatch: true, Err: errors.New("[my nas] KEY CHANGED\n  → homebutler trust my nas --reset")}
		}
		out, err := w.run(t, "\ny\nmy nas\n10.0.0.2\n\n\nkey\n~/k\n"+c.choice+"n\ny\n")
		if err != nil || !strings.Contains(out, "[3] Leave it out") {
			t.Errorf("%q: %v\n%s", c.choice, err, out)
			continue
		}
		cfg, err := config.Load(w.path())
		if err != nil || (cfg.FindServer("my nas") != nil) != c.kept {
			t.Errorf("%q: %+v, %v", c.choice, cfg, err)
		}
		_, closing, _ := strings.Cut(out, "Config saved")
		if strings.Contains(closing, "Find out why") != c.kept || strings.Contains(closing, "First, for") {
			t.Errorf("%q ends with:\n%s", c.choice, closing)
		}
	}
}

func TestInitDoesNotMakeAMistypedPort22(t *testing.T) {
	w := newWizard(t)
	out, err := w.run(t, "\ny\nnas\n10.0.0.2\n\n22O2\n70000\n2202\nkey\n\nn\ny\n")
	if err != nil || strings.Count(out, "from 1 to 65535") != 2 {
		t.Errorf("%v\n%s", err, out)
	}
	if cfg, err := config.Load(w.path()); err != nil || cfg.FindServer("nas").SSHPort() != 2202 {
		t.Errorf("%+v, %v", cfg, err)
	}
}

// It was added, and the config that init saved was not valid.
func TestInitDoesNotTakeANameTwice(t *testing.T) {
	w := newWizard(t)
	w.write(t, w.path(), "servers:\n  - name: here\n    host: 127.0.0.1\n    local: true\n  - name: nas\n    host: 10.0.0.2\n", 0o600)
	out, err := w.run(t, "1\ny\nnas\nnas2\n10.0.0.3\n\n\nkey\n\nn\ny\n")
	if err != nil || strings.Count(out, "a server called nas already") != 1 {
		t.Errorf("%v\n%s", err, out)
	}
	cfg, err := config.Load(w.path())
	if err != nil || len(cfg.Servers) != 3 || cfg.FindServer("nas").Host != "10.0.0.2" || cfg.FindServer("nas2") == nil {
		t.Errorf("%+v, %v", cfg, err)
	}
}

// --config was in init's help and ignored: a try with a second file changed the
// real one.
func TestInitUsesTheConfigItIsGiven(t *testing.T) {
	const live = "servers:\n  - name: here\n    host: 127.0.0.1\n    local: true\n"
	for _, by := range []string{"flag", "env"} {
		w := newWizard(t)
		w.write(t, w.path(), live, 0o600)
		other := filepath.Join(w.home, "try", "c2.yaml")
		if by == "flag" {
			cfgPath = other
		} else {
			t.Setenv("HOMEBUTLER_CONFIG", other)
		}
		out, err := w.run(t, "lab\nn\ny\n")
		if err != nil || strings.Contains(out, "--config "+other) != (by == "flag") {
			t.Errorf("%s: %v\n%s", by, err, out)
		}
		if cfg, err := config.Load(other); err != nil || cfg.FindServer("lab") == nil {
			t.Errorf("%s: %+v, %v", by, cfg, err)
		}
		if w.read(t, w.path()) != live {
			t.Errorf("%s: the default config was written to", by)
		}
	}
}

// A config with no servers was written over with a fresh one, and one with
// servers lost its comments and the keys that Config does not hold, the alert
// rules among them.
func TestInitKeepsWhatIsInTheConfig(t *testing.T) {
	const rest = `# mine
watch:
  retention:
    max_incidents: 40 # the Pi is small
alerts:
  cpu: 70
  rules:
    - name: web-down
      metric: container
      watch: [web]
      action: restart
later_key: 1
`
	const servers = `servers:
  # the box in the hall
  - name: here
    host: 127.0.0.1
    local: true
`
	add := "y\nnas\n10.0.0.2\n\n\nkey\n~/k\nn\ny\n"
	for _, c := range []struct{ name, config, answers string }{
		{"no servers", rest, "here\n" + add},
		{"an empty list", "servers: [] # none yet\n" + rest, "here\n" + add},
		{"servers", servers + rest, "1\n" + add},
		{"two documents", servers + rest + "---\nold: 1\n", "1\n" + add},
	} {
		w := newWizard(t)
		w.write(t, w.path(), c.config, 0o644)
		if out, err := w.run(t, c.answers); err != nil {
			t.Errorf("%s: %v\n%s", c.name, err, out)
			continue
		}
		after := w.read(t, w.path())
		for _, line := range strings.Split(strings.TrimSpace(c.config), "\n") {
			if line = strings.Replace(line, "servers: []", "servers:", 1); !strings.Contains(after, line) {
				t.Errorf("%s: %q is gone from\n%s", c.name, line, after)
			}
		}
		cfg, err := config.Load(w.path())
		if err != nil || len(cfg.Servers) != 2 || cfg.FindServer("nas") == nil || !cfg.FindServer("here").Local || cfg.Alerts.CPU != 70 {
			t.Errorf("%s: %+v, %v", c.name, cfg, err)
		}
		if info, err := os.Stat(w.path()); err != nil || info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
			t.Errorf("%s: %v, %v", c.name, info.Mode(), err)
		}
	}

	// Only comments, or nothing at all.
	for _, content := range []string{"", "# mine\n"} {
		w := newWizard(t)
		w.write(t, w.path(), content, 0o600)
		out, err := w.run(t, "here\nn\ny\n")
		after := w.read(t, w.path())
		if cfg, loadErr := config.Load(w.path()); err != nil || loadErr != nil || cfg.FindServer("here") == nil || !strings.HasPrefix(after, content) {
			t.Errorf("%q: %v, %v\n%s\n%s", content, err, loadErr, out, after)
		}
	}
}

// Servers written on one line, or shared through an alias, cannot be added to
// without writing the file anew, which loses comments. A copy says what was
// there, and there is none where nothing was lost.
func TestInitKeepsACopyWhereItCannotAddInPlace(t *testing.T) {
	const add = "1\nhere\ny\nnas\n10.0.0.2\n\n\nkey\n~/k\nn\ny\n"
	for _, c := range []struct {
		config string
		copies int
	}{
		{"servers: [{name: old, host: 10.0.0.9}] # one\nlater_key: 1\n", 1},
		{"all: &all # shared\n  - name: old\n    host: 10.0.0.9\nservers: *all # these\nlater_key: 1\n", 1},
		{"servers:\n  - name: old\n    host: 10.0.0.9\nlater_key: 1\n", 0},
	} {
		w := newWizard(t)
		w.write(t, w.path(), c.config, 0o600)
		out, err := w.run(t, add)
		copies, _ := filepath.Glob(w.path() + ".bak-*")
		if err != nil || len(copies) != c.copies {
			t.Errorf("%q: %v, copies %v\n%s", c.config, err, copies, out)
			continue
		}
		if c.copies == 1 && (w.read(t, copies[0]) != c.config || !strings.Contains(out, copies[0])) {
			t.Errorf("%q: the copy is %q\n%s", c.config, w.read(t, copies[0]), out)
		}
		cfg, err := config.Load(w.path())
		if err != nil || len(cfg.Servers) != 3 || cfg.FindServer("old") == nil || cfg.FindServer("nas") == nil || !strings.Contains(w.read(t, w.path()), "later_key: 1") {
			t.Errorf("%q: %+v, %v", c.config, cfg, err)
		}
	}
}

func TestInitKeepsACopyOfAConfigItReplaces(t *testing.T) {
	const live = "servers:\n  - name: old\n    host: 10.0.0.9\n"
	const broken = "notify:\n\tntfy: hunter2\n"
	for _, c := range []struct{ name, config, answers string }{
		{"start fresh", live, "2\ny\nhere\nn\ny\n"},
		{"does not load", broken, "here\nn\ny\n"},
	} {
		w := newWizard(t)
		w.write(t, w.path(), c.config, 0o600)
		out, err := w.run(t, c.answers)
		copies, _ := filepath.Glob(w.path() + ".bak-*")
		if err != nil || len(copies) != 1 || !strings.Contains(out, copies[0]) || w.read(t, copies[0]) != c.config {
			t.Errorf("%s: %v, copies %v\n%s", c.name, err, copies, out)
		}
		if strings.Contains(out, "hunter2") {
			t.Errorf("%s: a value of the file was printed:\n%s", c.name, out)
		}
		if cfg, err := config.Load(w.path()); err != nil || cfg.FindServer("old") != nil || cfg.FindServer("here") == nil {
			t.Errorf("%s: %+v, %v", c.name, cfg, err)
		}
	}

	if os.PathSeparator == '/' {
		// It would load after one chmod, so nothing takes its place.
		const open = "servers:\n  - name: nas\n    host: 10.0.0.2\n    auth: password\n    password: hunter2\n"
		w := newWizard(t)
		w.write(t, w.path(), open, 0o644)
		out, err := w.run(t, "here\nn\ny\n")
		if err == nil || !strings.Contains(err.Error(), "chmod 600") || w.read(t, w.path()) != open {
			t.Errorf("%v\n%s", err, out)
		}
	}
}
