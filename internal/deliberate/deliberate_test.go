package deliberate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

// clock is a settable now for one test.
func clock(t *testing.T, at time.Time) *time.Time {
	t.Helper()
	cur := at
	saved := now
	now = func() time.Time { return cur }
	t.Cleanup(func() { now = saved })
	return &cur
}

func useTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	saved := Dir
	Dir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { Dir = saved })
	return dir
}

var t0 = time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)

// restartTaking records a restart that ran from t0 for d.
func restartTaking(t *testing.T, d time.Duration, ok bool) {
	t.Helper()
	c := clock(t, t0)
	done := Begin("restart", "nginx", true)
	*c = t0.Add(d)
	done(ok)
	*c = t0.Add(time.Hour / 2)
}

// What a restart excuses is what it did: a death while it ran, not one
// after it returned.
func TestARestartExcusesOnlyWhatItDid(t *testing.T) {
	useTempDir(t)
	restartTaking(t, 4*time.Second, true)
	for name, at := range map[string]time.Time{
		"while it ran":      t0.Add(2 * time.Second),
		"a moment of skew":  t0.Add(5 * time.Second),
		"just before, skew": t0.Add(-time.Second),
	} {
		if _, ok := Stopped("nginx", time.Time{}, at); !ok {
			t.Errorf("%s was not excused", name)
		}
	}
	for name, at := range map[string]time.Time{
		"3s after it returned": t0.Add(7 * time.Second),
		"9s after it returned": t0.Add(13 * time.Second),
		"well before":          t0.Add(-time.Minute),
	} {
		if _, ok := Stopped("nginx", time.Time{}, at); ok {
			t.Errorf("%s was excused: a death then is a crash", name)
		}
	}
	if _, ok := Stopped("redis", time.Time{}, t0.Add(time.Second)); ok {
		t.Error("another container was excused")
	}
}

// One restart, one death: a second death inside the same restart is a crash.
func TestARestartExcusesOneDeath(t *testing.T) {
	useTempDir(t)
	restartTaking(t, 4*time.Second, true)
	if _, ok := ClaimDeath("nginx", t0.Add(time.Second), time.Time{}); !ok {
		t.Fatal("the restart's own death was not excused")
	}
	if _, ok := ClaimDeath("nginx", t0.Add(3*time.Second), time.Time{}); ok {
		t.Fatal("a second death was excused by the same restart")
	}
}

// The death is often seen before the restart returns; recording the end
// must not forget that it was claimed.
func TestTheEndDoesNotUnclaimADeath(t *testing.T) {
	useTempDir(t)
	c := clock(t, t0)
	done := Begin("restart", "nginx", true)
	if _, ok := ClaimDeath("nginx", t0.Add(time.Second), time.Time{}); !ok {
		t.Fatal("not claimed")
	}
	*c = t0.Add(3 * time.Second)
	done(true)
	if _, ok := ClaimDeath("nginx", t0.Add(2*time.Second), time.Time{}); ok {
		t.Fatal("the end wrote over the claim")
	}
}

func TestAFailedRestartExcusesNothing(t *testing.T) {
	useTempDir(t)
	restartTaking(t, 4*time.Second, false)
	if _, ok := Stopped("nginx", time.Time{}, t0.Add(time.Second)); ok {
		t.Error("a failed restart excused a death")
	}
}

// An action whose process was killed before it wrote its end excuses at
// most half a minute.
func TestAnUnfinishedActionIsBounded(t *testing.T) {
	useTempDir(t)
	c := clock(t, t0)
	_ = Begin("restart", "nginx", true)
	*c = t0.Add(time.Hour / 2)
	if _, ok := Stopped("nginx", time.Time{}, t0.Add(20*time.Second)); !ok {
		t.Error("a death inside a restart still running was not excused")
	}
	if _, ok := Stopped("nginx", time.Time{}, t0.Add(45*time.Second)); ok {
		t.Error("an unfinished record excused a death past its bound")
	}
}

// A record nobody's restart could have written is not trusted: an end far
// past its start, or a start in the future.
func TestImplausibleRecordsAreIgnored(t *testing.T) {
	dir := useTempDir(t)
	clock(t, t0)
	for i, r := range []record{
		{Action: "restart", Start: t0, End: t0.Add(24 * time.Hour)},
		{Action: "restart", Start: t0.Add(time.Hour), End: t0.Add(time.Hour + time.Second)},
	} {
		data, _ := json.Marshal(r)
		if err := os.WriteFile(filepath.Join(dir, "docker-nginx@"+string(rune('a'+i))+".json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, at := range []time.Time{t0.Add(time.Minute), t0.Add(time.Hour)} {
		if _, ok := Stopped("nginx", time.Time{}, at); ok {
			t.Errorf("an implausible record excused %s", at)
		}
	}
}

// Two restarts of one container keep a record each.
func TestConcurrentActionsKeepTheirOwnRecords(t *testing.T) {
	useTempDir(t)
	c := clock(t, t0)
	first := Begin("restart", "nginx", true)
	*c = t0.Add(time.Second)
	second := Begin("restart", "nginx", true)
	*c = t0.Add(3 * time.Second)
	second(true)
	*c = t0.Add(4 * time.Second)
	first(true)
	if _, ok := ClaimDeath("nginx", t0.Add(500*time.Millisecond), time.Time{}); !ok {
		t.Fatal("the first restart's death was not excused")
	}
	if _, ok := ClaimDeath("nginx", t0.Add(2*time.Second), time.Time{}); !ok {
		t.Fatal("the second restart's death was not excused")
	}
}

func TestOldRecordsArePruned(t *testing.T) {
	dir := useTempDir(t)
	old := filepath.Join(dir, "docker-nginx@1.json")
	if err := os.WriteFile(old, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	Begin("restart", "web", true)(true)
	if _, err := os.Stat(old); err == nil {
		t.Error("a record two hours old was kept")
	}
}

// A name that is not a container name writes nothing anywhere.
func TestUnsafeNamesAreNotRecorded(t *testing.T) {
	dir := useTempDir(t)
	for _, name := range []string{"../escape", ".hidden", "a/b", "a@b", ""} {
		Begin("restart", name, true)(true)
		if _, ok := Stopped(name, time.Time{}, time.Now()); ok {
			t.Errorf("%q counted", name)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("wrote %v", entries)
	}
}

// A container that was not running when the restart began has no run for
// it to end: the next death is a crash, however close to the restart. An
// alert rule restarting a stopped container is exactly this.
func TestARestartOfAStoppedContainerExcusesNoDeath(t *testing.T) {
	useTempDir(t)
	c := clock(t, t0)
	done := Begin("restart", "nginx", false)
	*c = t0.Add(time.Second)
	done(true)
	if _, ok := ClaimDeath("nginx", t0.Add(1800*time.Millisecond), time.Time{}); ok {
		t.Fatal("the death of the run the restart started was excused")
	}
	if _, ok := Started("nginx", t0.Add(500*time.Millisecond)); !ok {
		t.Fatal("the start the restart made was not known")
	}
}

// The death of a run that started after the restart began is the death of
// the run the restart started.
func TestADeathOfTheRunTheRestartStartedIsACrash(t *testing.T) {
	useTempDir(t)
	restartTaking(t, 4*time.Second, true)
	if _, ok := ClaimDeath("nginx", t0.Add(4500*time.Millisecond), t0.Add(3*time.Second)); ok {
		t.Fatal("excused the death of the new run")
	}
	if _, ok := ClaimDeath("nginx", t0.Add(time.Second), t0.Add(-time.Hour)); !ok {
		t.Fatal("did not excuse the death of the run the restart ended")
	}
}

// A record past keep excuses nothing, pruned or not.
func TestAnOldRecordExcusesNothing(t *testing.T) {
	useTempDir(t)
	c := clock(t, t0)
	done := Begin("stop", "nginx", true)
	*c = t0.Add(time.Second)
	done(true)
	*c = t0.Add(30 * 24 * time.Hour)
	if _, ok := Stopped("nginx", t0.Add(-time.Hour), t0.Add(500*time.Millisecond)); ok {
		t.Fatal("a month-old record excused a death")
	}
}

// A claim and an end written at the same moment both stick.
func TestAClaimAndAnEndDoNotLoseEachOther(t *testing.T) {
	useTempDir(t)
	for i := range 200 {
		name := "c" + strconv.Itoa(i)
		done := Begin("restart", name, true)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); done(true) }()
		claimed := false
		go func() { defer wg.Done(); _, claimed = ClaimDeath(name, time.Now(), time.Time{}) }()
		wg.Wait()
		paths := records(name)
		r, _ := read(paths[0])
		if r.End.IsZero() || r.Failed || (claimed && !r.Died) {
			t.Fatalf("round %d: %+v, claimed %v", i, r, claimed)
		}
	}
}
