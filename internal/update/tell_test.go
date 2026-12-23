package update

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// A watcher of another user knows nothing but what docker shows it.
func TestAnUpdateTellsEveryUserFromTheStopToTheEnd(t *testing.T) {
	saved := tellAll
	t.Cleanup(func() { tellAll = saved })
	var told []string
	w := newWorld(t, "exits")
	tellAll = func(_ context.Context, by string, names []string) (func(), error) {
		if !w.boxes[0].running() || slices.ContainsFunc(w.log, func(l string) bool { return strings.HasPrefix(l, "compose stop") }) {
			told = append(told, "too late")
		}
		told = append(told, by+" "+strings.Join(names, ","))
		return func() {
			if len(w.boxes) != 1 || !w.boxes[0].running() || w.boxes[0].Image != oldID {
				told = append(told, "too early")
			}
			told = append(told, "over")
		}, nil
	}
	if res := w.update(Options{DryRun: true}); len(told) != 0 {
		t.Errorf("a dry run (%+v) told %q", res, told)
	}
	res := w.update(Options{})
	w.settled(t, res)
	if got := strings.Join(told, "; "); res.Status != RolledBack || got != "update "+appName+"; over" {
		t.Errorf("%s: told %q", res.Status, got)
	}

	// Killed with the app down, and then seen to by the next run.
	w = newWorld(t, "")
	told = nil
	tellAll = func(_ context.Context, by string, names []string) (func(), error) {
		told = append(told, by+" "+strings.Join(names, ","))
		return func() { told = append(told, "over") }, nil
	}
	for at := 1; ; at++ {
		if !w.updateKilled(at, Options{}) {
			t.Fatal("never down when it was killed")
		}
		if len(w.boxes) == 1 && !w.boxes[0].running() {
			break
		}
		w = newWorld(t, "")
	}
	told = nil
	w.settled(t, w.update(Options{}))
	if got := strings.Join(told, "; "); got != "update "+appName+"; over" {
		t.Errorf("the next run told %q", got)
	}
}

func TestAnUpdateInterruptedWhileItTellsStopsNothing(t *testing.T) {
	saved := tellAll
	t.Cleanup(func() { tellAll = saved })
	w := newWorld(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	tellAll = func(context.Context, string, []string) (func(), error) { cancel(); return nil, context.Canceled }
	res := Run(ctx, appName, Options{})
	w.settled(t, res)
	if res.Status != NotUpdated || !res.Interrupted || slices.ContainsFunc(w.log, func(l string) bool { return strings.HasPrefix(l, "compose stop") }) {
		t.Errorf("%+v\n%s", res, strings.Join(w.log, "\n"))
	}
}
