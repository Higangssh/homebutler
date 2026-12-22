package deliberate

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// act is an action that begins at from and ends at to, in seconds after t0. run
// is when the run it found going had started, was when the last one of a
// container that is down had.
type act struct {
	action   string
	run, was float64
	from, to float64
	failed   bool
}

const none = -1e9 // no such time

func sec(s float64) time.Time {
	if s == none {
		return time.Time{}
	}
	return t0.Add(time.Duration(s * float64(time.Second)))
}

func (a act) do(c *time.Time, container string) {
	*c = sec(a.from)
	done := begin(container, record{Action: a.action, Run: sec(a.run), Was: sec(a.was)})
	*c = sec(a.to)
	done(!a.failed)
}

// watch check looks now and then, and there may have been any number of actions
// since. A crash between two of them started a run that neither knows.
func TestSeveralActionsInARow(t *testing.T) {
	restart := func(run, from float64) act {
		return act{action: "restart", run: run, was: none, from: from, to: from + 1}
	}
	for name, c := range map[string]struct {
		acts    []act
		at      float64 // when the run there is now started
		excused bool
	}{
		"one restart":             {[]act{restart(-60, 10)}, 10.9, true},
		"two":                     {[]act{restart(-60, 10), restart(10.9, 20)}, 20.9, true},
		"three":                   {[]act{restart(-60, 10), restart(10.9, 20), restart(20.9, 30)}, 30.9, true},
		"a crash before them":     {[]act{restart(-30, 10), restart(10.9, 20)}, 20.9, false},
		"a crash between them":    {[]act{restart(-60, 10), restart(15, 20)}, 20.9, false},
		"one right after the 1st": {[]act{restart(-60, 10), restart(11.1, 20)}, 20.9, false},
		"a crash after them":      {[]act{restart(-60, 10), restart(10.9, 20)}, 25, false},
		"down between them":       {[]act{restart(-60, 10), {"restart", none, 10.9, 20, 21, false}}, 20.9, false},
		"the first failed":        {[]act{{"restart", -60, none, 10, 11, true}, {"restart", none, -60, 20, 21, false}}, 20.9, false},
		"the first failed early":  {[]act{{"restart", -60, none, 10, 11, true}, restart(-60, 20)}, 20.9, true},
		"the last failed":         {[]act{restart(-60, 10), {"restart", 10.9, none, 20, 21, true}}, 20.9, false},

		"stop and restart":             {[]act{{"stop", -60, none, 10, 11, false}, {"restart", none, -60, 20, 21, false}}, 20.9, true},
		"stop, started, down, restart": {[]act{{"stop", -60, none, 10, 11, false}, {"restart", none, 15, 20, 21, false}}, 20.9, false},
		"stop, started, restart":       {[]act{{"stop", -60, none, 10, 11, false}, restart(15, 20)}, 20.9, false},
		"stop and started by hand":     {[]act{{"stop", -60, none, 10, 11, false}}, 15, false},
		"two restores": {[]act{
			{"stop", -60, none, 10, 11, false}, restart(-60, 12),
			{"stop", 12.9, none, 20, 21, false}, restart(12.9, 22)}, 22.9, true},
		"uninstall and install":       {[]act{{"uninstall", -60, none, 10, 11, false}, {"install", none, none, 20, 21, false}}, 20.9, true},
		"stop, uninstall and install": {[]act{{"stop", -60, none, 10, 11, false}, {"uninstall", none, -60, 12, 13, false}, {"install", none, none, 20, 21, false}}, 20.9, true},
		"two reinstalls": {[]act{
			{"uninstall", -60, none, 10, 11, false}, {"install", none, none, 20, 21, false},
			{"uninstall", 20.9, none, 30, 31, false}, {"install", none, none, 40, 41, false}}, 40.9, true},
		"a crash between two reinstalls": {[]act{
			{"uninstall", -60, none, 10, 11, false}, {"install", none, none, 20, 21, false},
			{"uninstall", none, 20.9, 40, 41, false}, {"install", none, none, 50, 51, false}}, 50.9, false},
		"and the second uninstall failed": {[]act{
			{"uninstall", -60, none, 10, 11, false}, {"install", none, none, 20, 21, false},
			{"uninstall", none, 20.9, 40, 41, true}, {"install", none, none, 50, 51, false}}, 50.9, false},
		"a crash of one made by hand": {[]act{
			{"uninstall", -60, none, 10, 11, false},
			{"uninstall", none, 20.9, 40, 41, true}, {"install", none, none, 50, 51, false}}, 50.9, false},
		"an install that failed first": {[]act{
			{"uninstall", -60, none, 10, 11, false}, {"install", none, none, 20, 21, true},
			{"install", none, none, 30, 31, false}}, 30.9, true},
		"an install after a crash":      {[]act{{"install", none, -60, 20, 21, false}}, 20.9, false},
		"uninstall, by hand, a restart": {[]act{{"uninstall", -60, none, 10, 11, false}, {"restart", none, none, 20, 21, false}}, 20.9, false},
	} {
		t.Run(name, func(t *testing.T) {
			useTempDir(t)
			cl := clock(t, t0)
			for _, a := range c.acts {
				a.do(cl, "nginx")
			}
			*cl = t0.Add(26 * time.Hour) // the check runs once a day
			if _, ok := Started("nginx", sec(-60), sec(c.at)); ok != c.excused {
				t.Errorf("excused = %v", ok)
			}
		})
	}
}

// Older versions wrote neither the last run of a container that was down nor who
// acted.
func TestRecordsOfOlderVersionsAreRead(t *testing.T) {
	dir := useTempDir(t)
	clock(t, t0.Add(time.Hour))
	put := func(at float64, rest string) {
		p := filepath.Join(dir, fmt.Sprintf("docker-nginx@%d.json", sec(at).UnixNano()))
		if err := os.WriteFile(p, []byte(fmt.Sprintf(`{"action":"restart","start":%q%s}`, sec(at).Format(time.RFC3339Nano), rest)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(10, fmt.Sprintf(`,"end":%q,"died":true,"run":%q`, sec(11).Format(time.RFC3339Nano), sec(-60).Format(time.RFC3339Nano)))
	put(20, fmt.Sprintf(`,"end":%q,"run":%q`, sec(21).Format(time.RFC3339Nano), sec(10.9).Format(time.RFC3339Nano)))
	put(30, "") // killed
	if _, ok := Started("nginx", sec(-60), sec(20.9)); !ok {
		t.Error("two restarts by an older version were not matched")
	}
	if got := Acting(sec(40)); len(got) != 0 {
		t.Errorf("still at it: %v", got)
	}
}

func TestOnlySoManyRecordsAreKept(t *testing.T) {
	dir := useTempDir(t)
	c := clock(t, time.Now())
	for i := range keepMost + 20 {
		*c = c.Add(time.Second)
		Begin("restart", "nginx", oldRun)(true)
		if i < 3 {
			Begin("restart", "redis", oldRun)(true)
		}
	}
	entries, _ := os.ReadDir(dir)
	if n := len(records("nginx")); n != keepMost+1 || len(records("redis")) != 3 || len(entries) != n+3 {
		t.Errorf("%d for nginx, %d for redis, %d files", n, len(records("redis")), len(entries))
	}
	if rs := load("nginx"); !rs[len(rs)-1].Start.Equal(*c) {
		t.Error("not the newest ones")
	}
}

func TestActingIsWhileItGoesOnAndSinceAMoment(t *testing.T) {
	dir := useTempDir(t)
	c := clock(t, t0)
	done := Begin("restart", "nginx", oldRun)
	*c = sec(5)
	acting := func(since float64) string { return fmt.Sprint(Acting(sec(since))) }
	if got := acting(4); got != "map[nginx:true]" {
		t.Errorf("while it goes on: %v", got)
	}
	*c = sec(60) // docker waits for a slow container
	if got := acting(60); got != "map[nginx:true]" {
		t.Errorf("after a minute: %v", got)
	}
	if _, ok := claim("nginx", sec(59), oldRun); !ok {
		t.Error("the death at the end of a slow stop is not the restart's")
	}
	done(false)
	*c = sec(62)
	if got := acting(59); got != "map[nginx:true]" {
		t.Errorf("it ended since: %v", got)
	}
	if got := acting(61); got != "map[]" {
		t.Errorf("it was over: %v", got)
	}

	// Killed: this process has not begun it, and no other has that pid.
	for i, pid := range []int{os.Getpid(), 1 << 30, 0} {
		from := float64(100 * (i + 1))
		p := filepath.Join(dir, fmt.Sprintf("docker-killed@%d.json", sec(from).UnixNano()))
		if err := write(p, record{Action: "restart", Start: sec(from), Run: oldRun, Pid: pid}); err != nil {
			t.Fatal(err)
		}
		*c = sec(from + 20)
		if got := acting(from + 19); got != "map[killed:true]" {
			t.Errorf("pid %d, just killed: %v", pid, got)
		}
		*c = sec(from + 40)
		if got := acting(from + 39); got != "map[]" {
			t.Errorf("pid %d, killed before: %v", pid, got)
		}
	}
}

// A record from before the clock was set back says nothing about now.
func TestAClockSetBackSilencesNothing(t *testing.T) {
	useTempDir(t)
	c := clock(t, t0)
	act{"restart", -60, none, 3600, 3601, false}.do(c, "later")
	act{"restart", -60, none, -5, 3600, false}.do(c, "meanwhile")
	for _, at := range []float64{0, 1800, 3500} {
		*c = sec(at)
		if got := Acting(*c); len(got) != 0 {
			t.Errorf("%v s on: %v", at, got)
		}
	}
}

// What was down before homebutler came to it is not its doing.
func TestActingSaysWhoseDoingItIs(t *testing.T) {
	useTempDir(t)
	c := clock(t, t0)
	for _, a := range []act{
		{"restart", none, -60, 10, 20, false}, // crashed before
	} {
		a.do(c, "crashed")
	}
	act{"stop", -60, none, 1, 2, false}.do(c, "stopped")
	act{"restart", none, -60, 10, 20, false}.do(c, "stopped")
	act{"uninstall", -60, none, 1, 2, false}.do(c, "again")
	act{"install", none, none, 10, 20, true}.do(c, "again")
	Hold("restored", "restore", oldRun)
	if got := fmt.Sprint(Acting(sec(15))); got != "map[again:true crashed:false restored:true stopped:true]" {
		t.Error(got)
	}
	GiveUp("restored") // its job was killed
	if got := Acting(sec(15)); got["restored"] {
		t.Error("restoring for ever")
	}
}

// A container that homebutler was to start again, and that is still down.
func TestWhatIsLeftDownIsNotExcused(t *testing.T) {
	stop := act{"stop", -60, none, 10, 11, false}
	for name, c := range map[string]struct {
		acts []act
		left bool
	}{
		"a stop":                           {[]act{stop}, false},
		"a restore that did not start it":  {[]act{stop, {"restart", -60, none, 12, 13, true}}, true},
		"a failed restart, then a stop":    {[]act{{"restart", -60, none, 1, 2, true}, stop}, false},
		"a stop of another run":            {[]act{{"stop", -70, none, 10, 11, false}}, false},
		"a restart that started it, later": {[]act{{"restart", -60, none, 10, 11, false}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			useTempDir(t)
			cl := clock(t, t0)
			for _, a := range c.acts {
				a.do(cl, "nginx")
			}
			if got := LeftDown("nginx", sec(-60)); got != c.left {
				t.Errorf("left down = %v", got)
			}
			if _, ok := Stopped("nginx", sec(-60), sec(10.5)); ok == c.left && name != "a stop of another run" {
				t.Errorf("excused = %v", ok)
			}
		})
	}

	// Killed on the way.
	useTempDir(t)
	c := clock(t, t0)
	Begin("restart", "nginx", oldRun)
	begun.Clear()
	*c = sec(10)
	if LeftDown("nginx", oldRun) {
		t.Error("docker may still be at it")
	}
	*c = sec(40)
	if _, ok := Stopped("nginx", oldRun, sec(1)); ok || !LeftDown("nginx", oldRun) {
		t.Error("a restart that was killed excuses a container that stays down")
	}

	// So is the job that a stop was part of.
	Hold("db", "restore", oldRun)
	Begin("stop", "db", oldRun)(true)
	if LeftDown("db", oldRun) {
		t.Error("the restore still goes on")
	}
	GiveUp("db")
	if _, ok := Stopped("db", oldRun, sec(40)); ok || !LeftDown("db", oldRun) {
		t.Error("a restore that was killed excuses a container that stays down")
	}
}
