package alerts

import (
	"errors"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/watch"
)

// fakeRunner answers systemctl show and pm2 jlist the way the real commands
// do, and records every command it was asked to run.
type fakeRunner struct {
	systemd map[string]string // unit -> ActiveState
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
			state, ok := f.systemd[args[1]]
			if !ok {
				// systemctl show answers for a unit that does not exist.
				state = "inactive"
			}
			return "ActiveState=" + state + "\nSubState=dead\n", nil
		}
	case "pm2":
		return f.pm2, nil
	}
	return "", errors.New("unexpected command " + name)
}

func useRunner(t *testing.T, f *fakeRunner) {
	t.Helper()
	prev := statusRunner
	statusRunner = f.run
	t.Cleanup(func() { statusRunner = prev })
	// RecordHistory writes under the home directory.
	t.Setenv("HOME", t.TempDir())
}

func evaluateOnce(rule Rule) string {
	ch := make(chan string, 64)
	evaluateRules(&AlertsConfig{Rules: []Rule{rule}}, newCooldownTracker(), ch, nil)
	close(ch)
	var lines []string
	for l := range ch {
		lines = append(lines, l)
	}
	return strings.Join(lines, "\n")
}

func TestContainerRuleChecksTheRulesKind(t *testing.T) {
	const pm2List = `[
		{"name":"api","pm2_env":{"status":"online"}},
		{"name":"worker","pm2_env":{"status":"stopped"}},
		{"name":"web","pm2_env":{"status":"errored"}},
		{"name":"web","pm2_env":{"status":"online"}}
	]`
	tests := []struct {
		name    string
		kind    string
		watch   []string
		systemd map[string]string
		want    string // "" means the rule must not trip
	}{
		{name: "systemd unit active", kind: watch.KindSystemd, watch: []string{"nginx"}, systemd: map[string]string{"nginx": "active"}},
		{name: "systemd unit reloading", kind: watch.KindSystemd, watch: []string{"nginx"}, systemd: map[string]string{"nginx": "reloading"}},
		{name: "systemd unit failed", kind: watch.KindSystemd, watch: []string{"nginx", "sshd"}, systemd: map[string]string{"nginx": "active", "sshd": "failed"}, want: "sshd is failed"},
		{name: "systemd unit waiting to restart", kind: watch.KindSystemd, watch: []string{"nginx"}, systemd: map[string]string{"nginx": "activating"}, want: "nginx is activating"},
		{name: "systemd unit unknown", kind: watch.KindSystemd, watch: []string{"nope"}, want: "nope is inactive"},
		{name: "pm2 app online", kind: watch.KindPM2, watch: []string{"api"}},
		{name: "pm2 app online in one cluster instance", kind: watch.KindPM2, watch: []string{"web"}},
		{name: "pm2 app stopped", kind: watch.KindPM2, watch: []string{"api", "worker"}, want: "worker is stopped"},
		{name: "pm2 app not listed", kind: watch.KindPM2, watch: []string{"ghost"}, want: "ghost is not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeRunner{systemd: tt.systemd, pm2: pm2List}
			useRunner(t, f)

			out := evaluateOnce(Rule{Name: "svc", Metric: "container", Kind: tt.kind, Watch: tt.watch, Action: "notify"})

			if tt.want == "" {
				if strings.Contains(out, "triggered") {
					t.Fatalf("rule tripped on a running target:\n%s", out)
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

// A state nobody could read is not a target that is down. Tripping on it
// would run the rule's action on every cooldown on a host without systemctl.
func TestContainerRuleDoesNotTripWhenTheStateCannotBeRead(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind string
		f    *fakeRunner
	}{
		{name: "systemctl missing", kind: watch.KindSystemd, f: &fakeRunner{err: errors.New(`exec: "systemctl": executable file not found in $PATH`)}},
		{name: "pm2 missing", kind: watch.KindPM2, f: &fakeRunner{err: errors.New(`exec: "pm2": executable file not found in $PATH`)}},
		{name: "pm2 answers garbage", kind: watch.KindPM2, f: &fakeRunner{pm2: "[PM2] Spawning PM2 daemon"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useRunner(t, tc.f)
			out := evaluateOnce(Rule{Name: "svc", Metric: "container", Kind: tc.kind, Watch: []string{"nginx"}, Action: "notify"})
			if strings.Contains(out, "triggered") {
				t.Fatalf("rule acted on a state it could not read:\n%s", out)
			}
		})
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
