//go:build !windows

package alerts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/docker"
)

// Taken before TestMain replaces it.
var realLastRun = lastRun

// dockerWith puts a docker on PATH that lists these containers by state and
// writes down what it is told to restart.
func dockerWith(t *testing.T, states map[string]string) (restarts func() string) {
	t.Helper()
	bin := t.TempDir()
	var list strings.Builder
	for name, state := range states {
		list.WriteString("id\t" + name + "\timage\tstatus\t" + state + "\t\n")
	}
	if err := os.WriteFile(filepath.Join(bin, "list"), []byte(list.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncase $1 in\nps) cat " + bin + "/list; if [ -e " + bin + "/next ]; then mv " + bin + "/next " + bin + "/list; fi;;\n" +
		"inspect) echo '2026-12-01T00:00:00Z|0001-01-01T00:00:00Z';;\nrestart) echo \"$2\" >> " + bin + "/restarts;;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() string {
		data, _ := os.ReadFile(filepath.Join(bin, "restarts"))
		return strings.Join(strings.Fields(string(data)), " ")
	}
}

// A self-heal rule must not start a container that a restore has down: it would
// run on data that is half replaced, or go on using a folder that was moved
// aside.
func TestARuleLeavesAContainerARestoreHasDownAlone(t *testing.T) {
	useRunner(t, &fakeRunner{}) // for the home directory and numbers of its own
	run := time.Now().Add(-time.Hour)
	saved := lastRun
	ended := time.Now()
	lastRun = func(string) (time.Time, time.Time, bool) { return run, ended, true }
	t.Cleanup(func() { lastRun = saved; deliberate.Release("app") })
	rule := Rule{Name: "heal", Metric: "container", Watch: []string{"app", "web"}, Action: "restart"}

	restarts := dockerWith(t, map[string]string{"app": "exited", "web": "running"})
	deliberate.Hold("app", "restore", run)
	if out := evaluateOnce(rule); strings.Contains(out, "triggered") || !strings.Contains(out, "not checked: heal") || restarts() != "" {
		t.Errorf("during a restore: restarted %q and said\n%s", restarts(), out)
	}

	// Another target of the rule is down for real. Docker restarts all of a
	// rule's targets, but not the held one.
	restarts = dockerWith(t, map[string]string{"app": "exited", "web": "exited"})
	if out := evaluateOnce(rule); !strings.Contains(out, "web is exited") || restarts() != "web" {
		t.Errorf("restarted %q and said\n%s", restarts(), out)
	}

	// The restore was killed. That is news, but a restart is still wrong.
	dir, _ := deliberate.Dir()
	hold, err := json.Marshal(map[string]any{"by": "restore", "pid": 1 << 30, "run": run, "at": time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hold-app.json"), hold, 0o600); err != nil {
		t.Fatal(err)
	}
	restarts = dockerWith(t, map[string]string{"app": "exited", "web": "running"})
	if out := evaluateOnce(rule); !strings.Contains(out, "app is exited") || !strings.Contains(out, "run that restore again") || restarts() != "" {
		t.Errorf("after a killed restore: restarted %q and said\n%s", restarts(), out)
	}

	// It was started since, and is down again: a crash like any other.
	run = time.Now().Add(-time.Minute)
	if out := evaluateOnce(rule); !strings.Contains(out, "triggered") || restarts() != "app web" {
		t.Errorf("after a new run: restarted %q and said\n%s", restarts(), out)
	}

	// The restore started it a moment after the containers were listed.
	run = time.Now().Add(time.Second)
	restarts = dockerWith(t, map[string]string{"app": "exited", "web": "running"})
	if out := evaluateOnce(rule); strings.Contains(out, "triggered") || restarts() != "" {
		t.Errorf("started since: restarted %q and said\n%s", restarts(), out)
	}
}

// An update has the container gone for a moment before the new one is there.
func TestAContainerThatIsGoneIsHeldByAnUpdateOnly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, _, held, _ := heldDown("app"); held {
		t.Error("held although nothing has it")
	}
	deliberate.Hold("app", "update", time.Time{})
	t.Cleanup(func() { deliberate.Release("app") })
	if job, going, held, up := heldDown("app"); job != "update" || !going || !held || up {
		t.Errorf("heldDown = %q %v %v %v", job, going, held, up)
	}
}

// A backup pauses what it copies for a moment. That is no crash, and a restart
// would change the data in the middle of it.
func TestAContainerABackupHasPausedIsNotDown(t *testing.T) {
	useRunner(t, &fakeRunner{})
	run := time.Now().Add(-time.Hour)
	savedRun, savedResume := lastRun, resumeCutOff
	// Docker gives a container in its first run this for its end.
	lastRun = func(string) (time.Time, time.Time, bool) { return run, time.Time{}, true }
	resumeCutOff = func() []string { return nil }
	t.Cleanup(func() { lastRun, resumeCutOff = savedRun, savedResume; deliberate.Release("app") })
	rule := Rule{Name: "heal", Metric: "container", Watch: []string{"app"}, Action: "restart"}
	events := func(prev *prevState) string {
		ch := make(chan Event, 20)
		prev.pausedNow = deliberate.PausedDuring(func() {})
		for _, state := range []string{"paused", "running"} {
			emitContainerChanges(WatchConfig{}, prev, []docker.Container{{Name: "app", State: state}}, time.Now(), ch)
		}
		close(ch)
		var out strings.Builder
		for e := range ch {
			out.WriteString(e.Message + "\n")
		}
		return out.String()
	}

	restarts := dockerWith(t, map[string]string{"app": "paused"})
	deliberate.HoldPaused("app", "backup", run)
	if out := evaluateOnce(rule); strings.Contains(out, "triggered") || !strings.Contains(out, "not checked: heal") || restarts() != "" {
		t.Errorf("during a backup: restarted %q and said\n%s", restarts(), out)
	}
	prev := newPrevState()
	prev.containers["app"] = "running"
	if out := events(prev); out != "" {
		t.Errorf("a pause by a backup was reported:\n%s", out)
	}

	// Nobody ends this one any more, and homebutler could not either. A restart
	// is not what it needs.
	deliberate.GiveUp("app")
	if out := evaluateOnce(rule); !strings.Contains(out, "docker unpause app") || restarts() != "" {
		t.Errorf("after a killed backup: restarted %q and said\n%s", restarts(), out)
	}
	if out := events(prev); !strings.Contains(out, "'app' is paused") {
		t.Errorf("said %q about a container that stays paused", out)
	}

	// Paused by somebody else, it is what it has always been.
	deliberate.Release("app")
	if out := evaluateOnce(rule); !strings.Contains(out, "app is paused") || restarts() != "app" {
		t.Errorf("paused by somebody else: restarted %q and said\n%s", restarts(), out)
	}
}

func TestTheRulesResumeWhatAKilledBackupLeftPaused(t *testing.T) {
	useRunner(t, &fakeRunner{})
	saved := resumeCutOff
	resumeCutOff = func() []string { return []string{"container app had been left paused, and was resumed"} }
	t.Cleanup(func() { resumeCutOff = saved })
	dockerWith(t, map[string]string{"app": "running"})
	if out := evaluateOnce(Rule{Name: "heal", Metric: "container", Watch: []string{"app"}, Action: "notify"}); !strings.Contains(out, "had been left paused") {
		t.Errorf("said nothing of it:\n%s", out)
	}
	ch := make(chan Event, 20)
	checkAndEmit(WatchConfig{}, newPrevState(), ch)
	close(ch)
	var said bool
	for e := range ch {
		said = said || strings.Contains(e.Message, "had been left paused")
	}
	if !said {
		t.Error("watch start said nothing of it")
	}
}

// The backup ends between the list and the look at who holds the container.
func TestAContainerResumedSinceItWasListedIsNotDown(t *testing.T) {
	useRunner(t, &fakeRunner{})
	restarts := dockerWith(t, map[string]string{"app": "paused"})
	bin, _, _ := strings.Cut(os.Getenv("PATH"), string(os.PathListSeparator))
	if err := os.WriteFile(filepath.Join(bin, "next"), []byte("id\tapp\timage\tstatus\trunning\t\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out := evaluateOnce(Rule{Name: "heal", Metric: "container", Watch: []string{"app"}, Action: "restart"}); strings.Contains(out, "triggered") || restarts() != "" {
		t.Errorf("restarted %q and said\n%s", restarts(), out)
	}
}

func TestAContainerInItsFirstRunHasARun(t *testing.T) {
	dockerWith(t, nil)
	if started, finished, ok := realLastRun("app"); !ok || started.Year() != 2026 || !started.After(finished) {
		t.Errorf("read %v, %v, %v", started, finished, ok)
	}
}
