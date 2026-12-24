package ledger

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
)

// tempLedger points the ledger at a directory of this test's own and collects
// what it warns about.
func tempLedger(t *testing.T) (dir string, warnings *[]string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "actions")
	warnings = &[]string{}
	oldDir, oldWarn := Dir, Warn
	t.Cleanup(func() { Dir, Warn = oldDir, oldWarn })
	Dir = func() (string, error) { return dir, nil }
	Warn = func(m string) { *warnings = append(*warnings, m) }
	return dir, warnings
}

func read(t *testing.T) History {
	t.Helper()
	h, err := Read(0)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// Everything that can change something is recorded, or is left out by name
// with a reason. A write or destructive capability added later fails here
// until somebody decides.
func TestEveryActionIsRecorded(t *testing.T) {
	registered := map[string]bool{}
	for _, c := range capability.Registry {
		name := c.Tool.Name
		registered[name] = true
		_, isExempt := exempt[name]
		switch {
		case c.Risk == capability.RiskRead && Records(name):
			t.Errorf("%s is a read and would be recorded as an action", name)
		case c.Risk != capability.RiskRead && !Records(name) && !isExempt:
			t.Errorf("%s is %s and leaves no record: list its safe arguments in tools, or exempt it with a reason", name, c.Risk)
		case Records(name) && isExempt:
			t.Errorf("%s is both recorded and exempt", name)
		}
	}
	for name, why := range exempt {
		if !registered[name] || why == "" {
			t.Errorf("exempt %q is not a capability, or gives no reason", name)
		}
	}
	for name := range tools {
		if !registered[name] && !slices.Contains([]string{ToolSystemdRestart, ToolPM2Restart, ToolExec, ToolUpdateRevert}, name) {
			t.Errorf("%s is recorded and is neither a capability nor an action without a tool", name)
		}
	}
}

// Every argument a recorded tool declares is listed as safe to write or as
// left out. One in neither was added without anybody deciding.
func TestEveryArgumentIsDecided(t *testing.T) {
	for _, c := range capability.Registry {
		s, ok := tools[c.Tool.Name]
		if !ok {
			continue
		}
		for arg, p := range c.Tool.InputSchema.Properties {
			if arg == "server" {
				continue // the record is made on that server
			}
			safe, left := slices.Contains(s.args, arg), slices.Contains(s.omits, arg)
			if safe == left {
				t.Errorf("%s %s: safe=%v left out=%v, want exactly one", c.Tool.Name, arg, safe, left)
			}
			if safe && p.Type == "array" {
				t.Errorf("%s %s is a list, which the ledger does not write", c.Tool.Name, arg)
			}
		}
		for _, arg := range append(slices.Clone(s.args), s.omits...) {
			_, declared := c.Tool.InputSchema.Properties[arg]
			// The dashboard and the command line drill with these too.
			if !declared && arg != "confirm" && arg != "to" {
				t.Errorf("%s lists %s, which the tool does not take", c.Tool.Name, arg)
			}
		}
		for _, arg := range s.target {
			if !slices.Contains(s.args, arg) {
				t.Errorf("%s is targeted by %s, which is not listed as safe", c.Tool.Name, arg)
			}
		}
	}
}

func TestAnActionIsReadBackNewestFirst(t *testing.T) {
	tempLedger(t)
	Begin(Origin{Via: ViaMCP, Client: "some-agent 1.2"}, "docker_restart", map[string]any{"name": "web"}).End(true)
	Begin(Origin{Via: ViaRule, Rule: "cpu"}, ToolExec, nil).End(false)
	Begin(Origin{Via: ViaCLI}, "proxmox_guest_start", map[string]any{"endpoint": "pve", "node": "n1", "type": "qemu", "vmid": float64(100)})

	h := read(t)
	if h.Total != 3 || len(h.Actions) != 3 || h.UnreadableLines != 0 {
		t.Fatalf("history %+v", h)
	}
	guest, rule, restart := h.Actions[0], h.Actions[1], h.Actions[2]
	if guest.Target != "pve/n1/qemu/100" || guest.Result != ResultUnfinished || guest.EndedAt != nil {
		t.Errorf("an action never ended: %+v", guest)
	}
	if rule.Result != ResultFailed || rule.Rule != "cpu" || rule.Target != "" || len(rule.Args) != 0 {
		t.Errorf("rule: %+v", rule)
	}
	if restart.Result != ResultOK || restart.Target != "web" || restart.ClaimedClient != "some-agent 1.2" ||
		restart.EndedAt == nil || restart.EndedAt.Before(restart.StartedAt) {
		t.Errorf("restart: %+v", restart)
	}
	if limited, _ := Read(1); len(limited.Actions) != 1 || limited.Total != 3 || limited.Actions[0].ID != guest.ID {
		t.Errorf("limit 1: %+v", limited)
	}
}

// An argument nobody listed is not in the file, and neither is one listed
// that arrived as something other than a plain value.
func TestOnlyListedArgumentsReachTheFile(t *testing.T) {
	dir, _ := tempLedger(t)
	const secret = "hunter2-do-not-write"
	args := map[string]any{"password": secret, "command": secret, "exclude": []any{secret},
		"name": map[string]any{"x": secret}, "app": []any{secret}, "container": []string{secret}}
	for tool := range tools {
		Begin(Origin{Via: ViaMCP}, tool, args).End(false)
	}
	raw, err := os.ReadFile(filepath.Join(dir, fileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatalf("the secret was written:\n%s", raw)
	}
	if n := read(t).Total; n != len(tools) {
		t.Errorf("%d recorded, want %d", n, len(tools))
	}
}

func TestWhatACallerSuppliesIsMadeOneShortLine(t *testing.T) {
	tempLedger(t)
	Begin(Origin{Via: ViaMCP, Client: "evil\n\x1b[2J\u202e" + strings.Repeat("x", 500)}, "docker_stop",
		map[string]any{"name": "web\nfake " + strings.Repeat("y", 5000)}).End(true)
	a := read(t).Actions[0]
	for what, s := range map[string]string{"client": a.ClaimedClient, "target": a.Target} {
		if strings.ContainsAny(s, "\n\x1b\u202e") || len([]rune(s)) > maxValue {
			t.Errorf("%s: %q", what, s)
		}
	}
	if len([]rune(a.ClaimedClient)) > maxClient {
		t.Errorf("client is %d characters", len([]rune(a.ClaimedClient)))
	}
}

func TestClientName(t *testing.T) {
	for _, c := range [][3]string{{"agent", "1.0", "agent 1.0"}, {"agent", "", "agent"}, {"", "1.0", ""}} {
		if got := ClientName(c[0], c[1]); got != c[2] {
			t.Errorf("ClientName(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestTheReportSnapshotIsNotRecorded(t *testing.T) {
	dir, _ := tempLedger(t)
	Begin(Origin{Via: ViaMCP}, "report", nil).End(true)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("a ledger was made for a report: %v", err)
	}
}

func TestTheLedgerIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no permission bits")
	}
	dir, _ := tempLedger(t)
	Begin(Origin{Via: ViaCLI}, "notify_test", nil).End(true)
	for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Join(dir, fileName): 0o600, filepath.Join(dir, lockName): 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s is %o, want %o", path, info.Mode().Perm(), want)
		}
	}
}

// A ledger that cannot be written warns once and the action goes on: End on
// what Begin returned is safe and says nothing more.
func TestALedgerThatCannotBeWrittenOnlyWarns(t *testing.T) {
	dir, warnings := tempLedger(t)
	if err := os.WriteFile(dir, nil, 0o600); err != nil { // a file where the directory goes
		t.Fatal(err)
	}
	Begin(Origin{Via: ViaCLI}, "docker_restart", map[string]any{"name": "web"}).End(true)
	if len(*warnings) != 1 || !strings.Contains((*warnings)[0], "docker_restart runs without a record") {
		t.Errorf("warnings %q", *warnings)
	}
}

func TestAnEndThatCannotBeWrittenIsSaidToReadAsUnfinished(t *testing.T) {
	dir, warnings := tempLedger(t)
	a := Begin(Origin{Via: ViaCLI}, "docker_restart", map[string]any{"name": "web"})
	if err := os.Rename(dir, dir+".gone"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	a.End(true)
	if len(*warnings) != 1 || !strings.Contains((*warnings)[0], "unfinished") {
		t.Errorf("warnings %q", *warnings)
	}
}

func TestALedgerThatIsALinkIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege")
	}
	dir, warnings := tempLedger(t)
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, fileName)); err != nil {
		t.Fatal(err)
	}
	Begin(Origin{Via: ViaCLI}, "notify_test", nil).End(true)
	if b, _ := os.ReadFile(victim); string(b) != "mine\n" {
		t.Errorf("wrote through the link: %q", b)
	}
	if len(*warnings) != 1 {
		t.Errorf("warnings %q", *warnings)
	}
}

func TestNoLedgerYetIsAnEmptyList(t *testing.T) {
	dir, _ := tempLedger(t)
	b, err := json.Marshal(read(t))
	if err != nil || string(b) != `{"actions":[],"total":0}` {
		t.Errorf("%s %v", b, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("reading made the directory: %v", err)
	}
}

func TestALineThatCannotBeReadIsCounted(t *testing.T) {
	dir, _ := tempLedger(t)
	Begin(Origin{Via: ViaCLI}, "notify_test", nil).End(true)
	f, err := os.OpenFile(filepath.Join(dir, fileName), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(f, `{"id":"x","event":"beg`)
	fmt.Fprintln(f, `{"id":"y","event":"begin","time":"2026-01-01T00:00:00Z","tool":"wake","via":"somewhere"}`)
	_ = f.Close()
	if h := read(t); h.Total != 1 || h.UnreadableLines != 2 {
		t.Errorf("%+v", h)
	}
}

func TestAnActionSplitByARotationIsStillOne(t *testing.T) {
	dir, _ := tempLedger(t)
	a := Begin(Origin{Via: ViaCLI}, "docker_stop", map[string]any{"name": "web"})
	old := maxBytes
	t.Cleanup(func() { maxBytes = old })
	maxBytes = 1
	a.End(true)
	if _, err := os.Stat(filepath.Join(dir, fileName+".1")); err != nil {
		t.Fatalf("it did not rotate: %v", err)
	}
	if h := read(t); h.Total != 1 || h.Actions[0].Result != ResultOK {
		t.Errorf("%+v", h)
	}
}

func TestOriginSurvivesTheTripToAnotherServer(t *testing.T) {
	t.Setenv(OriginEnv, Origin{Via: ViaMCP, Client: "agent 1"}.Encode())
	if got := CLIOrigin(); got != (Origin{Via: ViaMCP, Client: "agent 1", Remote: true}) {
		t.Errorf("got %+v", got)
	}
	for _, raw := range []string{"", "nonsense", `{"via":"root"}`, `{"via":"mcp","client":"` + strings.Repeat("a", maxOrigin) + `"}`} {
		t.Setenv(OriginEnv, raw)
		if got := CLIOrigin(); got != (Origin{Via: ViaCLI}) {
			t.Errorf("%.40q gave %+v", raw, got)
		}
	}
}

const (
	writers   = 6
	perWriter = 60
)

// TestHelperWriter is one process of the test below.
func TestHelperWriter(t *testing.T) {
	dir := os.Getenv("LEDGER_TEST_DIR")
	if dir == "" {
		t.Skip("a helper process")
	}
	Dir = func() (string, error) { return dir, nil }
	Warn = func(m string) { t.Error(m) }
	maxBytes = 60_000 // about two thirds of what all of them write: one rotation
	for i := range perWriter {
		Begin(Origin{Via: ViaCLI}, "docker_restart", map[string]any{"name": fmt.Sprintf("%s-%d", os.Getenv("LEDGER_TEST_WHO"), i)}).End(true)
	}
}

// Several processes writing across a rotation lose nothing and mix nothing
// up. Without the lock two of them rotate together and the second renames the
// new file over the old one, which loses every line in it.
func TestProcessesWritingAtOnceLoseNothing(t *testing.T) {
	dir, _ := tempLedger(t)
	var cmds []*exec.Cmd
	for w := range writers {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperWriter$")
		cmd.Env = append(os.Environ(), "LEDGER_TEST_DIR="+dir, fmt.Sprintf("LEDGER_TEST_WHO=w%d", w))
		out := &strings.Builder{}
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		cmds = append(cmds, cmd)
	}
	for _, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Errorf("%v\n%s", err, cmd.Stdout)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, fileName+".1")); err != nil {
		t.Fatalf("nothing rotated, so this proved nothing: %v", err)
	}
	h := read(t)
	seen := map[string]bool{}
	for _, a := range h.Actions {
		if a.Result != ResultOK {
			t.Errorf("%s is %s", a.Target, a.Result)
		}
		seen[a.Target] = true
	}
	if len(seen) != writers*perWriter || h.UnreadableLines != 0 {
		t.Errorf("%d actions of %d, %d unreadable lines", len(seen), writers*perWriter, h.UnreadableLines)
	}
}

// A process that stops while it holds the lock delays an action by lockWait
// and does not stop it.
func TestAHeldLockDoesNotHoldUpAnActionForLong(t *testing.T) {
	dir, warnings := tempLedger(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	release, err := lock(dir, os.O_RDWR|os.O_CREATE)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	start := time.Now()
	Begin(Origin{Via: ViaCLI}, "notify_test", nil).End(true)
	if took := time.Since(start); took > lockWait+5*time.Second {
		t.Errorf("took %s", took)
	}
	if len(*warnings) != 1 {
		t.Errorf("warnings %q", *warnings)
	}
}

// A power cut can leave half a line, or a tail of zero bytes. The next action
// was appended to it, which made one unreadable line of the two and dropped an
// action that had reported nothing wrong.
func TestATornLastLineDoesNotTakeTheNextActionWithIt(t *testing.T) {
	for name, tail := range map[string]string{"half a line": `{"id":"aaaa","event":"beg`, "zero bytes": "\x00\x00\x00"} {
		t.Run(name, func(t *testing.T) {
			dir, warnings := tempLedger(t)
			Begin(Origin{Via: ViaCLI}, "docker_stop", map[string]any{"name": "before"}).End(true)
			f, err := os.OpenFile(filepath.Join(dir, fileName), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.WriteString(tail)
			_ = f.Close()
			Begin(Origin{Via: ViaCLI}, "docker_restart", map[string]any{"name": "after"}).End(true)
			h := read(t)
			if h.Total != 2 || h.Actions[0].Target != "after" || h.Actions[0].Result != ResultOK || h.UnreadableLines != 1 {
				t.Errorf("%+v", h)
			}
			if len(*warnings) != 0 {
				t.Errorf("warnings %q", *warnings)
			}
		})
	}
}

// Being locked out by a file that belongs to somebody else, as after one run
// with sudo that kept this HOME, says whose it is and what puts it right.
func TestALedgerThisUserCannotOpenSaysHowToFixIt(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs permission bits that apply")
	}
	dir, warnings := tempLedger(t)
	Begin(Origin{Via: ViaCLI}, "notify_test", nil).End(true)
	path := filepath.Join(dir, fileName)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	Begin(Origin{Via: ViaCLI}, "notify_test", nil)
	_, err := Read(0)
	if err == nil || len(*warnings) != 1 {
		t.Fatalf("error %v, warnings %q", err, *warnings)
	}
	me, _ := user.Current()
	for _, s := range []string{(*warnings)[0], err.Error()} {
		for _, want := range []string{path, "belongs to " + me.Username, "run: chmod"} {
			if !strings.Contains(s, want) {
				t.Errorf("no %q in %q", want, s)
			}
		}
	}
}

// Only another process having the lock is worth waiting for. A home on a
// filesystem that has no locks delayed every action by two seconds and blamed
// a process that did not exist.
func TestAFileThatCannotBeLockedIsNotWaitedFor(t *testing.T) {
	_, warnings := tempLedger(t)
	old := tryLock
	t.Cleanup(func() { tryLock = old })
	tries := 0
	tryLock = func(*os.File) error { tries++; return syscall.ENOLCK }
	Begin(Origin{Via: ViaCLI}, "notify_test", nil).End(true)
	if tries != 1 {
		t.Errorf("tried %d times", tries)
	}
	if len(*warnings) != 1 || !strings.Contains((*warnings)[0], "cannot be locked") || strings.Contains((*warnings)[0], "another process") {
		t.Errorf("warnings %q", *warnings)
	}
}

// Reading a long ledger must not keep an action waiting to be recorded, and
// what is written or rotated meanwhile does not change what is read.
func TestReadingDoesNotHoldTheLock(t *testing.T) {
	dir, warnings := tempLedger(t)
	Begin(Origin{Via: ViaCLI}, "docker_stop", map[string]any{"name": "first"}).End(true)
	files, err := openFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAll(files)

	release, err := lock(dir, os.O_RDWR)
	if err != nil {
		t.Fatalf("the lock is still held: %v", err)
	}
	release()
	Begin(Origin{Via: ViaCLI}, "docker_stop", map[string]any{"name": "written since"}).End(true)
	old := maxBytes
	t.Cleanup(func() { maxBytes = old })
	maxBytes = 1
	Begin(Origin{Via: ViaCLI}, "docker_stop", map[string]any{"name": "second"}).End(true)
	if len(*warnings) != 0 {
		t.Errorf("warnings %q", *warnings)
	}

	var seen []string
	for _, f := range files {
		if bad, err := readLines(f, func(e event) { seen = append(seen, e.Event+" "+e.Target) }); bad != 0 || err != nil {
			t.Errorf("%d unreadable, %v", bad, err)
		}
	}
	if want := []string{"begin first", "end "}; !slices.Equal(seen, want) {
		t.Errorf("read %q, want %q", seen, want)
	}
}

// A full file that cannot be renamed, as on Windows while somebody reads it,
// grows a little rather than losing the action.
func TestAFileThatCannotBeRotatedStillTakesTheAction(t *testing.T) {
	dir, warnings := tempLedger(t)
	Begin(Origin{Via: ViaCLI}, "docker_stop", map[string]any{"name": "before"}).End(true)
	if err := os.MkdirAll(filepath.Join(dir, fileName+".1", "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := maxBytes
	t.Cleanup(func() { maxBytes = old })
	maxBytes = 1
	Begin(Origin{Via: ViaCLI}, "docker_restart", map[string]any{"name": "after"}).End(true)
	if len(*warnings) != 0 {
		t.Errorf("warnings %q", *warnings)
	}
	if err := os.RemoveAll(filepath.Join(dir, fileName+".1")); err != nil {
		t.Fatal(err)
	}
	if h := read(t); h.Total != 2 || h.Actions[0].Target != "after" || h.Actions[0].Result != ResultOK {
		t.Errorf("%+v", h)
	}
}

// A restore that was refused some mounts keeps the result its exit code says,
// and is told from a whole one.
func TestAPartOfAnActionIsRecordedAsThat(t *testing.T) {
	tempLedger(t)
	for _, end := range [][2]bool{{true, true}, {true, false}, {false, true}} {
		Begin(Origin{Via: ViaCLI}, "backup_restore", map[string]any{"archive": "a"}).EndAs(end[0], end[1])
	}
	h, err := Read(0)
	if err != nil || len(h.Actions) != 3 {
		t.Fatalf("%+v, %v", h, err)
	}
	slices.Reverse(h.Actions)
	var got []string
	for _, a := range h.Actions {
		got = append(got, a.Outcome())
	}
	if want := []string{"ok (partial)", "ok", "failed"}; !slices.Equal(got, want) || h.Actions[0].Result != ResultOK {
		t.Errorf("outcomes = %q, want %q", got, want)
	}
}
