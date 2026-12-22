package backup

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// useTell has say answer for docker, and returns what was told, with "over" for
// each end.
func useTell(t *testing.T, say func(by string, names []string) error, over func()) *[]string {
	t.Helper()
	saved := tellAll
	t.Cleanup(func() { tellAll = saved })
	var told []string
	tellAll = func(_ context.Context, by string, names []string) (func(), error) {
		names = slices.Sorted(slices.Values(names))
		told = append(told, by+" "+strings.Join(names, ","))
		if err := say(by, names); err != nil {
			return nil, err
		}
		return func() { over(); told = append(told, "over") }, nil
	}
	return &told
}

// A watcher of another user has no other way to know.
func TestABackupTellsEveryUserBeforeItPauses(t *testing.T) {
	s := newStillTest(t, app("shop", "web", "uploads"), app("shop", "db", "tables"), app("blog", "ghost", "posts"))
	told := useTell(t,
		func(_ string, names []string) error {
			if got := s.paused(); got != "" {
				t.Errorf("%s was paused before anybody was told", got)
			}
			return nil
		},
		func() {
			if got := s.paused(); got != "" {
				t.Errorf("said it was over while %s was paused", got)
			}
		})
	if _, err := s.copy(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(*told)
	if got := strings.Join(*told, "; "); got != "backup db,web; backup ghost; over; over" {
		t.Errorf("told %q", got)
	}
	if s.during["tables"] != "web db" && s.during["tables"] != "db web" {
		t.Errorf("paused during the copy: %q", s.during["tables"])
	}
}

// Without the image, and offline, each try can take a while.
func TestABackupThatCannotTellGoesOnAndTriesOnce(t *testing.T) {
	s := newStillTest(t, app("shop", "db", "tables"), app("blog", "ghost", "posts"))
	told := useTell(t, func(string, []string) error { return errors.New("no route to host") }, func() {})
	c, err := s.copy()
	if err != nil || len(c.warnings) != 0 || len(c.paused) != 2 {
		t.Errorf("err %v, warnings %q, paused %v", err, c.warnings, c.paused)
	}
	if len(*told) != 1 {
		t.Errorf("tried %d times", len(*told))
	}
	s.wantAllRunning()
}

func TestABackupInterruptedWhileItTellsPausesNothing(t *testing.T) {
	s := newStillTest(t, app("shop", "db", "tables"))
	told := useTell(t, func(string, []string) error { s.job.cancel(ErrInterrupted); return nil }, func() {})
	if _, err := s.copy(); err == nil {
		t.Error("it went on")
	}
	if n := len(s.called("pause id-db")); n != 0 {
		t.Errorf("paused %d times", n)
	}
	if got := strings.Join(*told, "; "); got != "backup db; over" {
		t.Errorf("told %q", got)
	}
	s.wantAllRunning()
}

func TestARestoreTellsEveryUserUntilTheAppRunsAgain(t *testing.T) {
	s, _, app := volumeSite(t)
	told := useTell(t,
		func(string, []string) error {
			if app.status != "running" {
				t.Errorf("app was %s before anybody was told", app.status)
			}
			return nil
		},
		func() {
			if app.status != "running" {
				t.Errorf("said it was over while app was %s", app.status)
			}
		})
	if _, err := s.restore(); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*told, "; "); got != "restore app; over" {
		t.Errorf("told %q", got)
	}
}
