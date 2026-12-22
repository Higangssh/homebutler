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
)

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
	script := "#!/bin/sh\ncase $1 in\nps) cat " + bin + "/list;;\nrestart) echo \"$2\" >> " + bin + "/restarts;;\nesac\n"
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
