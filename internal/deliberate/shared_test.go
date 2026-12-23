package deliberate

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseSharedHolds(t *testing.T) {
	c := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	saved := now
	now = func() time.Time { return c }
	t.Cleanup(func() { now = saved })
	got := parseSharedHolds(strings.Join([]string{
		"homebutler-hold-12-0a1b2c3d|2026-12-01 20:59:50 +0900 KST|backup|web,db",
		"homebutler-hold-13-0a1b2c3e|2026-12-01 17:29:50 +0530 +0530|update|gitea",
		"homebutler-hold-14-0a1b2c3f|yesterday|restore|app",
		// An image can have labels, and every container of it then has them.
		"web|2026-12-01 11:59:50 +0000 UTC|backup|web",
		"homebutler-hold-x|2026-12-01 11:59:50 +0000 UTC|backup|web",
		// One that hangs does not silence a container for good.
		"homebutler-hold-15-0a1b2c40|2026-11-30 11:59:50 +0000 UTC|backup|web",
		"homebutler-hold-16-0a1b2c41|2026-12-01 11:59:50 +0000 UTC||web",
		"id\tweb\timage",
		"",
	}, "\n"))
	for i := range got {
		got[i].Since = got[i].Since.UTC()
	}
	at := c.Add(-10 * time.Second)
	want := []SharedHold{{"backup", []string{"web", "db"}, at}, {"update", []string{"gitea"}, at}, {"restore", []string{"app"}, time.Time{}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func sharing(t *testing.T, holds ...SharedHold) (asked *int) {
	t.Helper()
	asked = new(int)
	saved := SharedHolds
	SharedHolds = func() ([]SharedHold, error) { *asked++; return holds, nil }
	t.Cleanup(func() { SharedHolds = saved })
	return asked
}

func TestALookAsksDockerOnceAndOnlyWhenItHasTo(t *testing.T) {
	asked := sharing(t, SharedHold{By: "backup", Containers: []string{"web", "db"}}, SharedHold{By: "update", Containers: []string{"gitea"}})
	var l Look
	if *asked != 0 {
		t.Error("asked before there was a question")
	}
	for _, c := range []struct{ name, state, by string }{
		{"web", "paused", "backup"},
		{"db", "paused", "backup"},
		{"web", "exited", ""}, // a backup stops nothing
		{"web", "", "backup"},
		{"other", "paused", ""},
		{"gitea", "exited", "update"},
		{"gitea", "not found", "update"},
		{"gitea", "paused", ""}, // an update pauses nothing
		{"gitea", "", "update"},
		{"we", "paused", ""},
	} {
		if by, held := l.Held(c.name, c.state); by != c.by || held != (c.by != "") {
			t.Errorf("%s %q: held %v by %q, want %q", c.name, c.state, held, by, c.by)
		}
	}
	if *asked != 1 {
		t.Errorf("asked %d times", *asked)
	}
}

// watch start sees a death by its events, and asks whose doing it was.
func TestADeathByAJobOfAnotherUser(t *testing.T) {
	saved := Dir
	dir := t.TempDir()
	Dir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { Dir = saved })
	at := func(s float64) time.Time { return sec(s) }
	never := time.Time{}
	for name, c := range map[string]struct {
		by           string
		since        time.Time
		died, killed time.Time
		claimed      bool
	}{
		"stopped by a restore":        {"restore", at(0), at(5), at(4), true},
		"died in a restore by itself": {"restore", at(0), at(5), never, false},
		"killed before the restore":   {"restore", at(4.5), at(5), at(4), false},
		"killed after it died":        {"restore", at(0), at(5), at(6), false},
		"tried by an update":          {"update", at(0), at(5), never, true},
		"died before the update":      {"update", at(6), at(5), at(4), false},
		"died while it was paused":    {"backup", at(0), at(5), at(4), false},
		"nobody knows since when":     {"update", never, at(5), at(4), false},
	} {
		sharing(t, SharedHold{By: c.by, Containers: []string{"app"}, Since: c.since})
		by, ok := ClaimDeath("app", c.died, at(-60), c.killed)
		if ok != c.claimed || ok && by != c.by {
			t.Errorf("%s: claimed %v by %q", name, ok, by)
		}
		if _, ok := ClaimDeath("other", c.died, at(-60), c.killed); ok {
			t.Errorf("%s: claimed the death of another container", name)
		}
	}
}

func TestOwnContainer(t *testing.T) {
	for name, own := range map[string]bool{
		"homebutler-hold-12-0a1b2c3d": true, "homebutler-backup-12-0a1b2c3d-3": true, "homebutler-drill-1-0a1b2c3d-1": true,
		"homebutler": false, "homebutler-backup-1": false, "homebutler-hold-12-0a1b2c3d-web": false, "my-homebutler-hold-12-0a1b2c3d": false,
	} {
		if OwnContainer(name) != own {
			t.Errorf("%s: %v", name, !own)
		}
	}
}
