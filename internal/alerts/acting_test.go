package alerts

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/docker"
)

// look is one check that finds web in this state, or gone when it is "".
func look(prev *prevState, state string) string {
	ch := make(chan Event, 8)
	prev.acting = deliberate.Acting(time.Now())
	list := webState(state)
	if state == "" {
		list = []docker.Container{}
	}
	emitContainerChanges(WatchConfig{}, prev, list, time.Now(), ch)
	return strings.Join(drain(ch), ", ")
}

// A check that looks while homebutler replaces or restarts a container sees it
// dead, removed or not started yet, and docker inspect answers for the new one
// or for none.
func TestACheckInTheMiddleOfAnActionReportsNothing(t *testing.T) {
	oldRun := time.Now().Add(-time.Hour)
	for name, begin := range map[string]func() func(bool){
		"restart":   func() func(bool) { return deliberate.Begin("restart", "web", oldRun) },
		"uninstall": func() func(bool) { return deliberate.Begin("uninstall", "web", oldRun) },
		"install": func() func(bool) {
			deliberate.Begin("uninstall", "web", oldRun)(true)
			return deliberate.BeginDown("install", "web", time.Time{})
		},
		"restore": func() func(bool) {
			deliberate.Hold("web", "restore", oldRun)
			deliberate.Begin("stop", "web", oldRun)(true)
			return func(ok bool) {
				deliberate.Begin("restart", "web", oldRun)(ok)
				deliberate.Release("web")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			useDeliberateDir(t)
			for _, state := range []string{"exited", "dead", "removing", "created"} {
				r := map[string]run{}
				runs(t, r)
				prev := newPrevState()
				look(prev, "running")
				done := begin()
				for _, inspect := range []run{{oldRun, time.Now()}, {time.Now().Add(time.Second), time.Now()}, {}} {
					if r["web"] = inspect; inspect == (run{}) {
						delete(r, "web")
					}
					if got := look(prev, state); got != "" {
						t.Fatalf("%s: %s", state, got)
					}
				}
				done(true)
				if got := look(prev, "running"); got != "" {
					t.Fatalf("%s, and back: %s", state, got)
				}
			}
		})
	}
}

// What homebutler was to start again and did not is reported by the next check.
func TestAContainerThatDoesNotComeBackIsReported(t *testing.T) {
	oldRun := time.Now().Add(-time.Hour)
	for name, end := range map[string]func(dir string, r map[string]run){
		"the restart failed": func(_ string, r map[string]run) {
			done := deliberate.Begin("restart", "web", oldRun)
			r["web"] = run{oldRun, time.Now()}
			done(false)
		},
		"the restart was killed": func(dir string, r map[string]run) {
			at := time.Now().Add(-time.Minute)
			put(dir, fmt.Sprintf("docker-web@%d.json", at.UnixNano()), map[string]any{"action": "restart", "start": at, "run": oldRun, "pid": 1 << 30})
			r["web"] = run{oldRun, at.Add(time.Second)}
		},
		"the restore could not start it": func(_ string, r map[string]run) {
			deliberate.Hold("web", "restore", oldRun)
			done := deliberate.Begin("stop", "web", oldRun)
			r["web"] = run{oldRun, time.Now()}
			done(true)
			deliberate.Begin("restart", "web", oldRun)(false)
			deliberate.Release("web")
		},
		"the restore was killed": func(dir string, r map[string]run) {
			done := deliberate.Begin("stop", "web", oldRun)
			r["web"] = run{oldRun, time.Now()}
			done(true)
			put(dir, "hold-web.json", map[string]any{"by": "restore", "pid": 1 << 30, "run": oldRun, "at": time.Now()})
		},
		"the new run ended at once": func(_ string, r map[string]run) {
			done := deliberate.Begin("restart", "web", oldRun)
			r["web"] = run{time.Now(), time.Now().Add(time.Millisecond)}
			done(true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			useDeliberateDir(t)
			dir, _ := deliberate.Dir()
			r := map[string]run{}
			runs(t, r)
			prev := newPrevState()
			look(prev, "running")
			end(dir, r)
			time.Sleep(20 * time.Millisecond) // the action is over before the check
			if got := look(prev, "exited"); got != "critical container:web" {
				t.Fatalf("said %q", got)
			}
			if got := look(prev, "exited"); got != "" {
				t.Fatalf("said it again: %q", got)
			}
		})
	}
}

// A stop that was excused, and then the job it was part of was killed, or the
// container was started and died within a second.
func TestAnExcusedStopIsLookedAtAgain(t *testing.T) {
	oldRun := time.Now().Add(-time.Hour)
	for name, next := range map[string]func(dir string, r map[string]run){
		"killed": func(dir string, _ map[string]run) {
			put(dir, "hold-web.json", map[string]any{"by": "restore", "pid": 1 << 30, "run": oldRun, "at": time.Now()})
		},
		"died again": func(_ string, r map[string]run) {
			f := r["web"].finished
			r["web"] = run{f.Add(100 * time.Millisecond), f.Add(300 * time.Millisecond)}
		},
	} {
		t.Run(name, func(t *testing.T) {
			useDeliberateDir(t)
			dir, _ := deliberate.Dir()
			r := map[string]run{}
			runs(t, r)
			prev := newPrevState()
			look(prev, "running")
			done := deliberate.Begin("stop", "web", oldRun)
			r["web"] = run{oldRun, time.Now()}
			done(true)
			time.Sleep(20 * time.Millisecond)
			for range 2 {
				if got := look(prev, "exited"); got != "" {
					t.Fatalf("a stop was reported: %s", got)
				}
			}
			next(dir, r)
			if got := look(prev, "exited"); got != "critical container:web" {
				t.Errorf("said %q", got)
			}
		})
	}
}

// It went down by itself, and a restart through homebutler is bringing it back
// when the check looks.
func TestACrashBeforeARestartIsReportedDuringIt(t *testing.T) {
	useDeliberateDir(t)
	crashed := run{time.Now().Add(-time.Hour), time.Now().Add(-time.Second)}
	runs(t, map[string]run{"web": crashed})
	prev := newPrevState()
	look(prev, "running")
	done := deliberate.BeginDown("restart", "web", crashed.started)
	if got := look(prev, "exited"); got != "critical container:web" {
		t.Errorf("said %q", got)
	}
	if got := look(prev, "created"); got != "" {
		t.Errorf("said it again: %q", got)
	}
	done(true)
	if got := look(prev, "running"); got != "ok container:web" {
		t.Errorf("said %q when it was back", got)
	}
}

func put(dir, name string, v any) {
	data, err := json.Marshal(v)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, name), data, 0o600)
	}
	if err != nil {
		panic(err)
	}
}
