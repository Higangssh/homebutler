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
	"github.com/Higangssh/homebutler/internal/system"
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
	script := "#!/bin/sh\ncase \"$*\" in\n*label=homebutler.holds*) echo asked >>" + bin + "/asked; cat " + bin + "/shared 2>/dev/null; exit 0;;\nesac\n" +
		"case $1 in\nps) cat " + bin + "/list; if [ -e " + bin + "/next ]; then mv " + bin + "/next " + bin + "/list; fi;;\n" +
		"inspect) for name; do :; done; s=$(awk -F'\t' -v n=\"$name\" '$2 == n {print $5}' " + bin + "/list)\n" +
		"case $s in '') echo \"No such container: $name\" >&2; exit 1;; running | paused) end=0001-01-01T00:00:00Z;; *) end=2026-12-01T01:00:00Z;; esac\n" +
		"echo \"2026-12-01T00:00:00Z|$end\";;\nrestart) echo \"$2\" >> " + bin + "/restarts;;\nesac\n"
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

	// Paused by somebody else, it is reported, and theirs to resume.
	deliberate.Release("app")
	if out := evaluateOnce(rule); !strings.Contains(out, "app is paused") || !strings.Contains(out, "docker unpause app") || restarts() != "" {
		t.Errorf("paused by somebody else: restarted %q and said\n%s", restarts(), out)
	}
	// Nor is it when docker restarts the rule's others.
	rule.Watch = []string{"app", "web"}
	lastRun = func(string) (time.Time, time.Time, bool) { return run, run.Add(time.Minute), true }
	restarts = dockerWith(t, map[string]string{"app": "paused", "web": "exited"})
	if out := evaluateOnce(rule); restarts() != "web" {
		t.Errorf("paused by somebody else, and web is down: restarted %q and said\n%s", restarts(), out)
	}
}

// fakeDockerDir is where dockerWith has the docker it made last.
func fakeDockerDir() string {
	bin, _, _ := strings.Cut(os.Getenv("PATH"), string(os.PathListSeparator))
	return bin
}

// sharedHold has the docker of dockerWith list what a job of another user says it
// has. An empty by is no job.
func sharedHold(t *testing.T, by, containers string) {
	t.Helper()
	line := ""
	if by != "" {
		line = "homebutler-hold-1-0a1b2c3d|" + time.Now().UTC().Format("2006-01-02 15:04:05 -0700 MST") + "|" + by + "|" + containers + "\n"
	}
	if err := os.WriteFile(filepath.Join(fakeDockerDir(), "shared"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
}

func asked() int {
	data, _ := os.ReadFile(filepath.Join(fakeDockerDir(), "asked"))
	return strings.Count(string(data), "\n")
}

// A job of another user leaves no note where this watcher looks. It says so in
// Docker, for as long as it goes on.
func TestAContainerAJobOfAnotherUserHasIsNotDown(t *testing.T) {
	useRunner(t, &fakeRunner{})
	rule := Rule{Name: "heal", Metric: "container", Watch: []string{"app", "web"}, Action: "restart"}
	for _, c := range []struct{ by, state string }{{"backup", "paused"}, {"update", "exited"}, {"update", "not found"}, {"restore", "exited"}} {
		what := c.by + ", " + c.state
		list := func(app, web string) (restarts func() string) {
			states := map[string]string{"app": app, "web": web}
			if app == "not found" {
				delete(states, "app")
			}
			return dockerWith(t, states)
		}
		restarts := list(c.state, "running")
		sharedHold(t, c.by, "db,app")
		if out := evaluateOnce(rule); strings.Contains(out, "triggered") || !strings.Contains(out, "not checked: heal") || restarts() != "" {
			t.Errorf("%s: restarted %q and said\n%s", what, restarts(), out)
		}
		// Another target is down for real, and docker restarts all of a rule's.
		restarts = list(c.state, "exited")
		sharedHold(t, c.by, "db,app")
		if out := evaluateOnce(rule); !strings.Contains(out, "web is exited") || restarts() != "web" {
			t.Errorf("%s: restarted %q and said\n%s", what, restarts(), out)
		}
		// The job is over, or was killed, and left it so.
		restarts = list(c.state, "running")
		sharedHold(t, "", "")
		want := "app web"
		if c.state == "paused" {
			want = ""
		}
		if out := evaluateOnce(rule); !strings.Contains(out, "app is "+c.state) || restarts() != want {
			t.Errorf("%s, and it is over: restarted %q and said\n%s", what, restarts(), out)
		}
	}
}

// The backup says what it is about to pause, and the rule acts just then.
func TestARuleDoesNotRestartWhatABackupIsAboutToPause(t *testing.T) {
	useRunner(t, &fakeRunner{})
	restarts := dockerWith(t, map[string]string{"app": "running", "web": "exited"})
	sharedHold(t, "backup", "app")
	rule := Rule{Name: "heal", Metric: "container", Watch: []string{"app", "web"}, Action: "restart"}
	if out := evaluateOnce(rule); restarts() != "web" {
		t.Errorf("restarted %q and said\n%s", restarts(), out)
	}
}

// A backup can itself take cpu or a disk over the threshold of a rule.
func TestARuleOnCPURestartsNothingThatIsPausedOrHeld(t *testing.T) {
	useRunner(t, &fakeRunner{})
	run := time.Now().Add(-time.Hour)
	savedRun, savedResume, savedStatus := lastRun, resumeCutOff, ruleSystemStatus
	lastRun = func(string) (time.Time, time.Time, bool) { return run, time.Time{}, true }
	resumeCutOff = func() []string { return nil }
	ruleSystemStatus = func() (*system.StatusInfo, error) {
		return &system.StatusInfo{CPU: system.CPUInfo{UsagePercent: 99}}, nil
	}
	t.Cleanup(func() {
		lastRun, resumeCutOff, ruleSystemStatus = savedRun, savedResume, savedStatus
		deliberate.Release("app")
	})
	rule := Rule{Name: "busy", Metric: "cpu", Threshold: 90, Watch: []string{"app", "web"}, Action: "restart"}
	for _, c := range []struct {
		what, app, by string
		own           func()
		says          string
	}{
		{"paused by somebody", "paused", "", func() {}, "resume it with docker unpause app"},
		{"a backup of another user has it paused", "paused", "backup", func() {}, "docker unpause app"},
		{"a backup of another user is about to pause it", "running", "backup", func() {}, `a homebutler backup is at work on "app"`},
		{"a restore of another user has it down", "exited", "restore", func() {}, `a homebutler restore is at work on "app"`},
		{"a backup of this user has it paused", "paused", "", func() { deliberate.HoldPaused("app", "backup", run) }, `a homebutler backup is at work on "app"`},
		{"a backup of this user was killed", "paused", "", func() { deliberate.GiveUp("app") }, "paused by a homebutler backup that was cut off"},
	} {
		c.own()
		restarts := dockerWith(t, map[string]string{"app": c.app, "web": "running"})
		sharedHold(t, c.by, "db,app")
		out := evaluateOnce(rule)
		if restarts() != "web" || !strings.Contains(out, "cpu 99.0% >= 90%") || !strings.Contains(out, c.says) {
			t.Errorf("%s: restarted %q and said\n%s", c.what, restarts(), out)
		}
	}
	deliberate.Release("app")

	restarts := dockerWith(t, map[string]string{"app": "running", "web": "running"})
	if out := evaluateOnce(rule); restarts() != "app web" || strings.Contains(out, "Not acted on") {
		t.Errorf("nothing is held: restarted %q and said\n%s", restarts(), out)
	}
	// A restore that was killed before it stopped this one left a note.
	deliberate.Hold("app", "restore", run)
	deliberate.GiveUp("app")
	restarts = dockerWith(t, map[string]string{"app": "running", "web": "running"})
	if out := evaluateOnce(rule); restarts() != "app web" {
		t.Errorf("a stale note on one that runs: restarted %q and said\n%s", restarts(), out)
	}
	deliberate.Release("app")

	rule.Watch = []string{"app"}
	restarts = dockerWith(t, map[string]string{"app": "paused"})
	if out := evaluateOnce(rule); restarts() != "" || strings.Contains(out, "Executing") || !strings.Contains(out, "busy triggered") {
		t.Errorf("all are paused: restarted %q and said\n%s", restarts(), out)
	}
}

// docker answers less reliably just when a backup keeps it busy, and docker
// restart takes an ID where all else goes by name.
func TestARuleOnCPURestartsNothingItCannotTellAbout(t *testing.T) {
	useRunner(t, &fakeRunner{})
	saved := ruleSystemStatus
	ruleSystemStatus = func() (*system.StatusInfo, error) {
		return &system.StatusInfo{CPU: system.CPUInfo{UsagePercent: 99}}, nil
	}
	t.Cleanup(func() { ruleSystemStatus = saved })
	rule := Rule{Name: "busy", Metric: "cpu", Threshold: 90, Watch: []string{"app"}, Action: "restart"}
	// first runs before the docker of dockerWith.
	first := func(sh string) {
		p := filepath.Join(fakeDockerDir(), "docker")
		script, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(strings.Replace(string(script), "#!/bin/sh\n", "#!/bin/sh\n"+sh+"\n", 1)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for what, sh := range map[string]string{
		"the list fails":           `case "$*" in *holds*) ;; ps*) echo busy >&2; exit 1;; esac`,
		"the jobs cannot be asked": `case "$*" in *holds*) echo busy >&2; exit 1;; esac`,
	} {
		restarts := dockerWith(t, map[string]string{"app": "running"})
		first(sh)
		if out := evaluateOnce(rule); restarts() != "" || !strings.Contains(out, `docker did not say whether "app" is paused`) {
			t.Errorf("%s: restarted %q and said\n%s", what, restarts(), out)
		}
	}

	// The container is there, and what its hold is compared with is not.
	restarts := dockerWith(t, map[string]string{"app": "running"})
	first(`case $1 in inspect) echo busy >&2; exit 1;; esac`)
	if out := evaluateOnce(rule); restarts() != "" || !strings.Contains(out, `docker did not say whether "app" is paused`) {
		t.Errorf("no inspect: restarted %q and said\n%s", restarts(), out)
	}

	rule.Watch = []string{"3f2a9c1b7d4e"}
	restarts = dockerWith(t, map[string]string{"app": "paused"})
	first(`case $1 in inspect) echo busy >&2; exit 1;; esac`)
	if out := evaluateOnce(rule); restarts() != "" || !strings.Contains(out, `docker did not say whether "3f2a9c1b7d4e" is paused`) {
		t.Errorf("no name for its ID: restarted %q and said\n%s", restarts(), out)
	}
	for _, c := range []struct{ state, by, want string }{{"paused", "", ""}, {"running", "backup", ""}, {"running", "", "3f2a9c1b7d4e"}} {
		restarts := dockerWith(t, map[string]string{"app": c.state})
		first(`case "$*" in *"{{.Name}} 3f2a9c1b7d4e") echo /app; exit 0;; esac`)
		sharedHold(t, c.by, "app")
		if out := evaluateOnce(rule); restarts() != c.want {
			t.Errorf("by its ID, %s, %q: restarted %q and said\n%s", c.state, c.by, restarts(), out)
		}
	}
}

// A container can die while it is paused. The rule trips on every check then, and
// has to say why it does nothing about it.
func TestARuleSaysWhyItDoesNotRestartWhatDiedInABackup(t *testing.T) {
	useRunner(t, &fakeRunner{})
	restarts := dockerWith(t, map[string]string{"app": "exited", "web": "running"})
	sharedHold(t, "backup", "app,web")
	rule := Rule{Name: "heal", Metric: "container", Watch: []string{"app", "web"}, Action: "restart"}
	out := evaluateOnce(rule)
	if !strings.Contains(out, `Not acted on: a homebutler backup is at work on "app"`) || strings.Contains(out, `"web"`) || restarts() != "" {
		t.Errorf("during a backup: restarted %q and said\n%s", restarts(), out)
	}
	sharedHold(t, "", "")
	if out := evaluateOnce(rule); restarts() != "app web" || strings.Contains(out, "Not acted on") {
		t.Errorf("after it: restarted %q and said\n%s", restarts(), out)
	}

	// Paused between the look at its run and the restart, by somebody else.
	saved := lastRun
	lastRun = func(string) (time.Time, time.Time, bool) { return time.Now().Add(-time.Hour), time.Now(), true }
	t.Cleanup(func() { lastRun = saved })
	restarts = dockerWith(t, map[string]string{"app": "exited"})
	if err := os.WriteFile(filepath.Join(fakeDockerDir(), "next"), []byte("id\tapp\timage\tstatus\tpaused\t\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rule.Watch = []string{"app"}
	if out := evaluateOnce(rule); !strings.Contains(out, "docker unpause app") || restarts() != "" {
		t.Errorf("paused just now: restarted %q and said\n%s", restarts(), out)
	}
}

func TestWatchStartLeavesAJobOfAnotherUserAlone(t *testing.T) {
	useRunner(t, &fakeRunner{})
	check := func(prev *prevState, state string) string {
		ch := make(chan Event, 20)
		emitContainerChanges(WatchConfig{}, prev, []docker.Container{{Name: "app", State: state}, {Name: "homebutler-hold-1-0a1b2c3d", State: "created"}}, time.Now(), ch)
		close(ch)
		var out []string
		for e := range ch {
			out = append(out, e.Message)
		}
		return strings.Join(out, "\n")
	}
	for by, state := range map[string]string{"backup": "paused", "update": "exited", "restore": "exited"} {
		dockerWith(t, map[string]string{"app": state})
		prev := newPrevState()
		prev.containers["app"] = "running"
		sharedHold(t, by, "app")
		if out := check(prev, state) + check(prev, state) + check(prev, "running"); out != "" {
			t.Errorf("%s: said %q", by, out)
		}
		// Killed, or paused by somebody else.
		sharedHold(t, "", "")
		if out := check(prev, state); out != "Container 'app' is "+state {
			t.Errorf("%s, and it is over: said %q", by, out)
		}
		before := asked()
		if out := check(prev, state); out != "" || asked() != before {
			t.Errorf("%s: a container that stays %s: said %q and asked docker %d times", by, state, out, asked()-before)
		}
	}

	// The backup ended between the list and the look.
	dockerWith(t, map[string]string{"app": "running"})
	prev := newPrevState()
	prev.containers["app"] = "running"
	if out := check(prev, "paused"); out != "" {
		t.Errorf("resumed since it was listed: said %q", out)
	}
}

func TestDockerIsNotAskedForJobsWhileEverythingRuns(t *testing.T) {
	useRunner(t, &fakeRunner{})
	dockerWith(t, map[string]string{"app": "running"})
	evaluateOnce(Rule{Name: "heal", Metric: "container", Watch: []string{"app"}, Action: "restart"})
	ch := make(chan Event, 20)
	emitContainerChanges(WatchConfig{}, newPrevState(), []docker.Container{{Name: "app", State: "running"}}, time.Now(), ch)
	if n := asked(); n != 0 {
		t.Errorf("asked %d times", n)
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
	dockerWith(t, map[string]string{"app": "running"})
	if started, finished, ok := realLastRun("app"); !ok || started.Year() != 2026 || !started.After(finished) {
		t.Errorf("read %v, %v, %v", started, finished, ok)
	}
}
