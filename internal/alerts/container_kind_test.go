package alerts

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/system"
	"github.com/Higangssh/homebutler/internal/watch"
)

// fakeRunner answers systemctl and pm2 the way the real commands do, and
// records every command it was asked to run.
type fakeRunner struct {
	systemd map[string]string // unit -> ActiveState; a unit not here is unknown to systemd
	unitErr map[string]error  // systemctl show fails for these units
	pm2     string            // pm2 jlist output
	err     error             // returned for every command when set
	calls   []string
}

func (f *fakeRunner) run(name string, args ...string) (string, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	if f.err != nil {
		return "", f.err
	}
	switch name {
	case "systemctl":
		if len(args) >= 2 && args[0] == "show" {
			if err := f.unitErr[args[1]]; err != nil {
				return "", err
			}
			state, ok := f.systemd[args[1]]
			if !ok {
				// systemctl show answers for a unit it does not know.
				return "LoadState=not-found\nActiveState=inactive\nSubState=dead\n", nil
			}
			return "LoadState=loaded\nActiveState=" + state + "\nSubState=x\n", nil
		}
		if len(args) == 2 && args[0] == "restart" {
			return "", nil
		}
	case "pm2":
		if len(args) == 1 && args[0] == "jlist" {
			return f.pm2, nil
		}
		if len(args) == 2 && args[0] == "restart" {
			return "", nil
		}
	}
	return "", errors.New("unexpected command " + name)
}

func (f *fakeRunner) ran(cmd string) bool {
	for _, c := range f.calls {
		if c == cmd {
			return true
		}
	}
	return false
}

func (f *fakeRunner) restarts() []string {
	var out []string
	for _, c := range f.calls {
		if strings.Contains(c, "restart") {
			out = append(out, c)
		}
	}
	return out
}

func useRunner(t *testing.T, f *fakeRunner) {
	t.Helper()
	prev := statusRunner
	statusRunner = f.run
	prevStatus := ruleSystemStatus
	ruleSystemStatus = func() (*system.StatusInfo, error) { return &system.StatusInfo{}, nil }
	t.Cleanup(func() { statusRunner, ruleSystemStatus = prev, prevStatus })
	// RecordHistory writes under the home directory.
	t.Setenv("HOME", t.TempDir())
}

// checks runs evaluateRules repeatedly with the memory a running watch keeps.
type checks struct {
	cfg       *AlertsConfig
	cooldowns *cooldownTracker
	mem       *ruleMemory
}

func newChecks(rules ...Rule) *checks {
	return &checks{cfg: &AlertsConfig{Rules: rules}, cooldowns: newCooldownTracker(), mem: newRuleMemory()}
}

func (c *checks) once() string {
	ch := make(chan string, 64)
	evaluateRules(c.cfg, c.cooldowns, c.mem, ch, nil)
	close(ch)
	var lines []string
	for l := range ch {
		lines = append(lines, l)
	}
	return strings.Join(lines, "\n")
}

func evaluateOnce(rule Rule) string { return newChecks(rule).once() }

const pm2List = `[
	{"name":"api","pm2_env":{"status":"online"}},
	{"name":"worker","pm2_env":{"status":"stopped"}},
	{"name":"crashy","pm2_env":{"status":"errored"}},
	{"name":"boot","pm2_env":{"status":"launching"}},
	{"name":"backoff","pm2_env":{"status":"waiting restart"}},
	{"name":"web","pm2_env":{"status":"errored"}},
	{"name":"web","pm2_env":{"status":"online"}}
]`

// pm2 lists no apps at all when it lost them, as after a reboot without pm2
// save, and when the app runs under another user or PM2_HOME, whose daemon
// homebutler does not read. An empty list names both; a list with other apps
// in it does not.
func TestPM2RuleSaysWhenPM2ListsNoAppsAtAll(t *testing.T) {
	t.Setenv("PM2_HOME", "")
	u, err := user.Current()
	if err != nil {
		t.Skipf("no current user: %v", err)
	}
	for _, out := range []string{"[]", "[PM2] Spawning PM2 daemon with pm2_home=/root/.pm2\n[PM2] PM2 Successfully daemonized\n[]"} {
		useRunner(t, &fakeRunner{pm2: out})
		got := evaluateOnce(Rule{Name: "svc", Metric: "container", Kind: watch.KindPM2, Watch: []string{"api"}, Action: "notify"})
		want := "svc triggered (api is not found, and pm2 lists no apps at all for user " + u.Username + ": pm2 lost its apps, as after a reboot without pm2 startup and pm2 save, or the app runs under another user or PM2_HOME)"
		if !strings.Contains(got, want) {
			t.Fatalf("empty list did not say what is likely wrong, for %q:\n%s", out, got)
		}
	}

	t.Setenv("PM2_HOME", "/srv/pm2")
	useRunner(t, &fakeRunner{pm2: "[]"})
	if got := evaluateOnce(Rule{Name: "svc", Metric: "container", Kind: watch.KindPM2, Watch: []string{"api"}, Action: "notify"}); !strings.Contains(got, "for user "+u.Username+" with PM2_HOME=/srv/pm2:") {
		t.Fatalf("PM2_HOME homebutler passes to pm2 was not named:\n%s", got)
	}

	useRunner(t, &fakeRunner{pm2: pm2List})
	if got := evaluateOnce(Rule{Name: "svc", Metric: "container", Kind: watch.KindPM2, Watch: []string{"ghost"}, Action: "notify"}); !strings.Contains(got, "svc triggered (ghost is not found)") {
		t.Fatalf("an app missing from a list of others got the empty-list hint:\n%s", got)
	}
}

func TestContainerRuleChecksTheRulesKind(t *testing.T) {
	tests := []struct {
		name    string
		kind    string
		watch   []string
		systemd map[string]string
		pm2     string
		want    string // "" means the rule must not trip
	}{
		{name: "systemd unit active", kind: watch.KindSystemd, watch: []string{"nginx"}, systemd: map[string]string{"nginx": "active"}},
		{name: "systemd unit reloading", kind: watch.KindSystemd, watch: []string{"nginx"}, systemd: map[string]string{"nginx": "reloading"}},
		{name: "systemd unit failed", kind: watch.KindSystemd, watch: []string{"nginx", "sshd"}, systemd: map[string]string{"nginx": "active", "sshd": "failed"}, want: "sshd is failed"},
		{name: "systemd unit stopped", kind: watch.KindSystemd, watch: []string{"nginx"}, systemd: map[string]string{"nginx": "inactive"}, want: "nginx is inactive"},
		{name: "systemd unit unknown", kind: watch.KindSystemd, watch: []string{"nope"}, want: "nope is not found"},
		{name: "systemd unit starting, first check", kind: watch.KindSystemd, watch: []string{"nginx"}, systemd: map[string]string{"nginx": "activating"}},
		{name: "systemd template unit", kind: watch.KindSystemd, watch: []string{"getty@tty1"}, systemd: map[string]string{"getty@tty1": "active"}},
		{name: "pm2 app online", kind: watch.KindPM2, watch: []string{"api"}},
		{name: "pm2 app online in one cluster instance", kind: watch.KindPM2, watch: []string{"web"}},
		{name: "pm2 app stopped", kind: watch.KindPM2, watch: []string{"api", "worker"}, want: "worker is stopped"},
		{name: "pm2 app errored", kind: watch.KindPM2, watch: []string{"crashy"}, want: "crashy is errored"},
		{name: "pm2 app not listed", kind: watch.KindPM2, watch: []string{"ghost"}, want: "ghost is not found"},
		{name: "pm2 app launching, first check", kind: watch.KindPM2, watch: []string{"boot"}},
		{name: "pm2 list behind a daemon banner", kind: watch.KindPM2, watch: []string{"api"}, pm2: "[PM2] Spawning PM2 daemon with pm2_home=/root/.pm2\n[PM2] PM2 Successfully daemonized\n" + pm2List},
		{name: "pm2 list behind a banner holding []", kind: watch.KindPM2, watch: []string{"worker"}, pm2: "[PM2][WARN] Applications [] not running\n[]\n" + pm2List, want: "worker is stopped"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list := tt.pm2
			if list == "" {
				list = pm2List
			}
			f := &fakeRunner{systemd: tt.systemd, pm2: list}
			useRunner(t, f)

			out := evaluateOnce(Rule{Name: "svc", Metric: "container", Kind: tt.kind, Watch: tt.watch, Action: "notify"})

			if tt.want == "" {
				if strings.Contains(out, "triggered") || strings.Contains(out, "not checked") {
					t.Fatalf("rule tripped on a target that is up or on its way:\n%s", out)
				}
			} else if !strings.Contains(out, "svc triggered ("+tt.want+")") {
				t.Fatalf("want trigger %q, got:\n%s", tt.want, out)
			}
			if len(f.calls) == 0 {
				t.Fatalf("the %s checker was never asked", tt.kind)
			}
		})
	}
}

// A unit waiting out RestartSec, a Type=notify unit still starting, or a pm2
// app in its restart delay has a supervisor bringing it up. Restarting it
// kills that start and resets the supervisor's backoff.
func TestRestartRuleLeavesTargetsBetweenStatesToTheirSupervisor(t *testing.T) {
	for _, tc := range []struct {
		kind, target string
		systemd      map[string]string
	}{
		{watch.KindSystemd, "nginx", map[string]string{"nginx": "activating"}},
		{watch.KindSystemd, "nginx", map[string]string{"nginx": "deactivating"}},
		{watch.KindPM2, "boot", nil},
		{watch.KindPM2, "backoff", nil},
	} {
		t.Run(tc.kind+"/"+tc.target, func(t *testing.T) {
			f := &fakeRunner{systemd: tc.systemd, pm2: pm2List}
			useRunner(t, f)
			c := newChecks(Rule{Name: "svc", Metric: "container", Kind: tc.kind, Watch: []string{tc.target}, Action: "restart"})
			if out := c.once(); strings.Contains(out, "triggered") {
				t.Fatalf("first check tripped:\n%s", out)
			}
			// Still that way on the next check: a unit stuck activating
			// is said, but its restart is left to the supervisor.
			for i := 2; i <= 4; i++ {
				out := c.once()
				if !strings.Contains(out, "svc triggered (") {
					t.Fatalf("check %d did not say the target is stuck:\n%s", i, out)
				}
				if !strings.Contains(out, "Not acted on: "+strconv.Quote(tc.target)+" is ") || !strings.Contains(out, "left to "+tc.kind) {
					t.Fatalf("check %d did not say the restart was left to %s:\n%s", i, tc.kind, out)
				}
				if strings.Contains(out, "Executing") {
					t.Fatalf("check %d ran the action:\n%s", i, out)
				}
			}
			if r := f.restarts(); len(r) > 0 {
				t.Fatalf("restarted a target its supervisor was starting: %v", r)
			}
		})
	}
}

// An exec rule is a remediation too, and is not run for a target its
// supervisor is bringing up.
func TestExecRuleIsNotRunForATargetBetweenStates(t *testing.T) {
	f := &fakeRunner{systemd: map[string]string{"nginx": "activating"}}
	useRunner(t, f)
	marker := filepath.Join(t.TempDir(), "ran")
	c := newChecks(Rule{Name: "svc", Metric: "container", Kind: watch.KindSystemd, Watch: []string{"nginx"}, Action: "exec", Exec: "touch " + marker})
	c.once()
	out := c.once()
	if !strings.Contains(out, "svc triggered (nginx is activating)") {
		t.Fatalf("stuck target not said:\n%s", out)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("exec ran for a target between states:\n%s", out)
	}
}

// Checks a rule skipped in cooldown break a run between states. Counting
// across them would trip on one check after the cooldown.
func TestRunBetweenStatesDoesNotCarryAcrossACooldown(t *testing.T) {
	f := &fakeRunner{systemd: map[string]string{"nginx": "activating"}}
	useRunner(t, f)
	c := newChecks(Rule{Name: "svc", Metric: "container", Kind: watch.KindSystemd, Watch: []string{"nginx"}, Action: "notify", Cooldown: "1h"})
	if out := c.once(); strings.Contains(out, "triggered") {
		t.Fatalf("first check tripped:\n%s", out)
	}
	c.cooldowns.MarkFired("svc")
	c.once() // in cooldown, not checked
	c.cooldowns = newCooldownTracker()
	if out := c.once(); strings.Contains(out, "triggered") {
		t.Fatalf("the first check after a cooldown tripped on a count from before it:\n%s", out)
	}
	if out := c.once(); !strings.Contains(out, "svc triggered (nginx is activating)") {
		t.Fatalf("two adjacent checks did not trip:\n%s", out)
	}
}

// A unit systemd does not know cannot be restarted; handing it to systemctl
// only adds a failure to the report.
func TestRestartRuleDoesNotRestartATargetThatIsNotFound(t *testing.T) {
	for _, kind := range []string{watch.KindSystemd, watch.KindPM2} {
		t.Run(kind, func(t *testing.T) {
			f := &fakeRunner{pm2: pm2List}
			useRunner(t, f)
			out := evaluateOnce(Rule{Name: "svc", Metric: "container", Kind: kind, Watch: []string{"ghost"}, Action: "restart"})
			if !strings.Contains(out, "svc triggered (ghost is not found)") {
				t.Fatalf("unknown target not said:\n%s", out)
			}
			if r := f.restarts(); len(r) > 0 {
				t.Fatalf("restarted a target that is not found: %v", r)
			}
			if !strings.Contains(out, `Not acted on: "ghost" is not found, `+kind+" does not know it") {
				t.Fatalf("not-found target not said as left alone:\n%s", out)
			}
		})
	}
}

// A pm2 list read as empty reads every app as not found, and a restart rule
// would restart apps that are running. Output that is not a whole list is not
// read as one.
func TestPM2OutputThatIsNotAWholeListIsNotChecked(t *testing.T) {
	var apps []string
	for i := 0; i < 40; i++ {
		apps = append(apps, `{"name":"app`+strconv.Itoa(i)+`","pm2_env":{"status":"online","args":[],"node_args":[],"env":{"PATH":"/usr/bin"}}}`)
	}
	full := "[" + strings.Join(apps, ",") + "]"
	for name, out := range map[string]string{
		"truncated list":    full[:len(full)/2],
		"banner holding []": "[PM2][WARN] Applications [] not running, starting...\n" + full[:len(full)/2],
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeRunner{pm2: out}
			useRunner(t, f)
			got := evaluateOnce(Rule{Name: "svc", Metric: "container", Kind: watch.KindPM2, Watch: []string{"app0"}, Action: "restart"})
			if strings.Contains(got, "triggered") || len(f.restarts()) > 0 {
				t.Fatalf("acted on output that is not a whole list:\n%s", got)
			}
			if !strings.Contains(got, `svc: "app0" not checked (pm2 jlist: no process list`) {
				t.Fatalf("not said as not checked:\n%s", got)
			}
		})
	}
}

// A notify rule says a target is between states only when it still is on the
// next check, so a restart someone made, which passes within a check, is not
// reported.
func TestNotifyRuleReportsATargetStuckBetweenStatesOnTheSecondCheck(t *testing.T) {
	f := &fakeRunner{systemd: map[string]string{"nginx": "activating"}}
	useRunner(t, f)
	c := newChecks(Rule{Name: "svc", Metric: "container", Kind: watch.KindSystemd, Watch: []string{"nginx"}, Action: "notify"})

	if out := c.once(); strings.Contains(out, "triggered") {
		t.Fatalf("first check tripped:\n%s", out)
	}
	if out := c.once(); !strings.Contains(out, "svc triggered (nginx is activating)") {
		t.Fatalf("second check did not trip:\n%s", out)
	}

	// Running in between starts the count again.
	f.systemd["nginx"] = "active"
	c.once()
	f.systemd["nginx"] = "activating"
	if out := c.once(); strings.Contains(out, "triggered") {
		t.Fatalf("tripped on the first check after running:\n%s", out)
	}
}

func TestRestartRuleRestartsOnlyTheTargetsThatAreDown(t *testing.T) {
	f := &fakeRunner{systemd: map[string]string{"a": "failed", "b": "activating", "c": "active"}}
	useRunner(t, f)
	out := evaluateOnce(Rule{Name: "svc", Metric: "container", Kind: watch.KindSystemd, Watch: []string{"a", "b", "c"}, Action: "restart"})
	if !strings.Contains(out, "svc triggered (a is failed)") {
		t.Fatalf("rule did not trip:\n%s", out)
	}
	if r := f.restarts(); len(r) != 1 || r[0] != "systemctl restart a" {
		t.Fatalf("restarted %v, want only systemctl restart a\n%s", r, out)
	}
	if !strings.Contains(out, "Executing: systemctl restart a\n") {
		t.Fatalf("executing line does not name what was restarted:\n%s", out)
	}
}

// A state nobody could read is not a target that is down. Tripping on it
// would run the rule's action on every cooldown on a host without systemctl,
// and calling the check all clear would claim targets nobody looked at.
func TestUnreadableStateIsSaidAndNotJudged(t *testing.T) {
	for _, tc := range []struct {
		name, kind, reason string
		f                  *fakeRunner
	}{
		{name: "systemctl missing", kind: watch.KindSystemd, reason: "systemctl show: exec", f: &fakeRunner{err: errors.New(`exec: "systemctl": executable file not found in $PATH`)}},
		{name: "pm2 missing", kind: watch.KindPM2, reason: "pm2 jlist: exec", f: &fakeRunner{err: errors.New(`exec: "pm2": executable file not found in $PATH`)}},
		{name: "pm2 answers no list", kind: watch.KindPM2, reason: "pm2 jlist: no process list", f: &fakeRunner{pm2: "[PM2] Spawning PM2 daemon"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useRunner(t, tc.f)
			c := newChecks(Rule{Name: "svc", Metric: "container", Kind: tc.kind, Watch: []string{"nginx"}, Action: "restart"})

			out := c.once()
			if strings.Contains(out, "triggered") {
				t.Fatalf("rule acted on a state it could not read:\n%s", out)
			}
			if !strings.Contains(out, `svc: "nginx" not checked (`+tc.reason) {
				t.Fatalf("first check did not say the target was not checked:\n%s", out)
			}
			if !strings.Contains(out, "All clear") || !strings.Contains(out, "not checked: svc") {
				t.Fatalf("all clear line does not leave the rule out:\n%s", out)
			}

			out = c.once()
			if strings.Contains(out, `svc: "nginx" not checked`) {
				t.Fatalf("the same reason was said again on the next check:\n%s", out)
			}
			if !strings.Contains(out, "not checked: svc") {
				t.Fatalf("second check called the rule clear:\n%s", out)
			}

			*tc.f = fakeRunner{systemd: map[string]string{"nginx": "active"}, pm2: `[{"name":"nginx","pm2_env":{"status":"online"}}]`}
			out = c.once()
			if !strings.Contains(out, `svc: "nginx" checked again`) || strings.Contains(out, "not checked") {
				t.Fatalf("readable again was not said:\n%s", out)
			}
		})
	}
}

// One target that cannot be read leaves the rule's other targets judged.
func TestOneUnreadableTargetDoesNotBlindTheRule(t *testing.T) {
	f := &fakeRunner{
		systemd: map[string]string{"nginx": "failed"},
		unitErr: map[string]error{"flaky": errors.New("exit status 1")},
	}
	useRunner(t, f)
	out := evaluateOnce(Rule{Name: "svc", Metric: "container", Kind: watch.KindSystemd, Watch: []string{"flaky", "nginx"}, Action: "notify"})
	if !strings.Contains(out, `svc: "flaky" not checked (systemctl show: exit status 1)`) {
		t.Fatalf("unreadable unit not said:\n%s", out)
	}
	if !strings.Contains(out, "svc triggered (nginx is failed)") {
		t.Fatalf("readable failed unit was not judged:\n%s", out)
	}
}

// systemctl reads a name starting with - as an option and one with a glob
// character as a pattern, and would answer about something else.
func TestNamesSystemctlWouldMisreadAreRefused(t *testing.T) {
	for _, kind := range []string{watch.KindSystemd, watch.KindPM2} {
		for _, name := range []string{"--all", "-h", "nginx*", "ngin?", "web[12]", ""} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				f := &fakeRunner{systemd: map[string]string{"ok": "failed"}, pm2: `[{"name":"ok","pm2_env":{"status":"stopped"}}]`}
				useRunner(t, f)
				out := evaluateOnce(Rule{Name: "svc", Metric: "container", Kind: kind, Watch: []string{name, "ok"}, Action: "notify"})
				if !strings.Contains(out, "svc: "+strconv.Quote(name)+" not checked (") {
					t.Fatalf("name %q was not refused:\n%s", name, out)
				}
				if !strings.Contains(out, "svc triggered (ok is ") {
					t.Fatalf("the rule's other target was not judged:\n%s", out)
				}
				if f.ran("systemctl show "+name+" --timestamp=unix --property=LoadState,ActiveState,SubState,ExecMainStartTimestamp,ExecMainExitTimestamp,ExecMainStatus") || (name != "" && strings.Contains(strings.Join(f.calls, "\n"), " "+name+" ")) {
					t.Fatalf("name %q was passed to a command: %v", name, f.calls)
				}
			})
		}
	}
}

func TestRestartDescriptionNamesTheRulesKind(t *testing.T) {
	for kind, want := range map[string]string{
		"":                "docker restart a, b",
		watch.KindDocker:  "docker restart a, b",
		watch.KindSystemd: "systemctl restart a, b",
		watch.KindPM2:     "pm2 restart a, b",
	} {
		if got := actionDescription(Rule{Action: "restart", Kind: kind, Watch: []string{"a", "b"}}); got != want {
			t.Errorf("kind %q: got %q, want %q", kind, got, want)
		}
	}
}
