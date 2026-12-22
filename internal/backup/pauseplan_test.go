package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/util"
)

const small, large = "1048576", "600000000000" // bytes

// freeOnDisk makes df say that this many bytes are free.
func freeOnDisk(t *testing.T, bytes int64) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as df")
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "df"), fmt.Sprintf("#!/bin/sh\necho 'Filesystem 1024-blocks Used Available Capacity Mounted on'\necho '/dev/a b 100 100 %d 0%% /'\n", bytes/1024))
	if err := os.Chmod(filepath.Join(dir, "df"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// liveMounts are the volumes the manifest will say were copied live.
func (s *stillTest) liveMounts() string {
	var names []string
	for _, mc := range s.copied {
		if mc.mount.Live {
			names = append(names, mc.mount.Name)
		}
	}
	return strings.Join(names, " ")
}

func TestThePauseIsForAnUncompressedCopy(t *testing.T) {
	freeOnDisk(t, 1<<40)
	s := newStillTest(t, app("shop", "web", "uploads"), app("shop", "db", "tables"))
	var paused []string
	s.on["unpause"] = func(args []string) error {
		// Nothing is compressed yet when they go on.
		found, _ := filepath.Glob(filepath.Join(s.dir, "*"))
		for _, f := range found {
			paused = append(paused, filepath.Base(f))
		}
		return nil
	}
	if _, err := s.copy(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(paused)
	if got := strings.Join(slices.Compact(paused), " "); got != "tables.tar uploads.tar" {
		t.Errorf("when the containers were resumed there was %q, want only uncompressed copies", got)
	}
	if left := strings.Join(remaining(t, s.dir), " "); left != "tables.tar.gz uploads.tar.gz" {
		t.Errorf("left %q, want the payloads and nothing else", left)
	}
	if s.liveMounts() != "" {
		t.Errorf("marked as copied live: %s", s.liveMounts())
	}
	s.wantAllRunning()
}

func TestWithoutRoomItIsCompressedInThePause(t *testing.T) {
	s := newStillTest(t, app("shop", "db", "tables"))
	s.size = map[string]string{"tables": small + " 1"}
	freeOnDisk(t, 2<<20) // the copy and its payload fit, and nothing beside them
	if _, err := s.copy(); err != nil {
		t.Fatal(err)
	}
	if calls := s.called("run"); !strings.HasSuffix(calls[len(calls)-1], " czf tables.tar.gz") || s.during["tables"] != "db" {
		t.Errorf("copied with %q while %q was paused", calls[len(calls)-1], s.during["tables"])
	}

	// The disk filled up since it was asked.
	freeOnDisk(t, 1<<40)
	s.copying = func(string) error {
		if calls := s.called("run"); strings.HasSuffix(calls[len(calls)-1], ".tar") {
			return errors.New("exit status 1: tar: write error: No space left on device")
		}
		return nil
	}
	if _, err := s.copy(); err != nil || strings.Join(remaining(t, s.dir), " ") != "tables.tar.gz" {
		t.Errorf("err %v, left %v", err, remaining(t, s.dir))
	}
	s.wantAllRunning()
}

func TestWhatTakesTooLongIsCopiedAfterThePause(t *testing.T) {
	freeOnDisk(t, 1<<50)
	s := newStillTest(t, app("shop", "web", "media", "notes"), app("shop", "db", "tables"))
	s.size = map[string]string{"media": large + " 0", "notes": "1024 0", "tables": small + " 1"}
	s.maxPause = time.Minute
	c, err := s.copy()
	if err != nil {
		t.Fatal(err)
	}
	// The first copy of the media is the trial.
	if got := strings.Join(s.order, " "); got != "media tables notes media" {
		t.Errorf("copied in the order %q, want the database first and the media last", got)
	}
	want := map[string]string{"tables": "web db", "notes": "web db", "media": ""}
	if fmt.Sprint(s.during) != fmt.Sprint(want) {
		t.Errorf("paused during each copy: %v, want %v", s.during, want)
	}
	if len(c.warnings) != 1 || !strings.HasPrefix(c.warnings[0], "media (558.8 GB): not copied from one moment, because the app would have been paused for ") ||
		!strings.Contains(c.warnings[0], "1m is the most") || !strings.Contains(c.warnings[0], "--max-pause") {
		t.Errorf("warnings %q", c.warnings)
	}
	if s.liveMounts() != "media" {
		t.Errorf("marked as copied live: %q", s.liveMounts())
	}
	if left := strings.Join(remaining(t, s.dir), " "); left != "media.tar.gz notes.tar.gz tables.tar.gz" {
		t.Errorf("left %q", left)
	}

	// Without a limit nothing is tried and everything is of one moment.
	s.maxPause, s.order = 0, nil
	if c, err = s.copy(); err != nil || len(c.warnings) != 0 || s.during["media"] != "web db" || len(s.order) != 3 {
		t.Errorf("err %v, warnings %q, media copied with %q paused, copies %q", err, c.warnings, s.during["media"], s.order)
	}
	s.wantAllRunning()
}

func TestAnAppThatIsOneLargeMountIsNotPaused(t *testing.T) {
	freeOnDisk(t, 1<<50)
	s := newStillTest(t, app("films", "films", "library"))
	s.size = map[string]string{"library": large + " 1"}
	s.maxPause = time.Minute
	c, err := s.copy()
	if err != nil || len(s.called("pause")) != 0 {
		t.Errorf("err %v, paused %q", err, s.called("pause"))
	}
	if len(c.warnings) != 1 || !strings.Contains(c.warnings[0], "There is a database in library, which") {
		t.Errorf("warnings %q", c.warnings)
	}
}

// A file that was uploaded after the files were copied would be missing for the
// row that names it, if the database came last.
func TestFilesAreNotCopiedBeforeADatabaseThatHasToWait(t *testing.T) {
	freeOnDisk(t, 1<<50)
	s := newStillTest(t, app("shop", "web", "uploads"), app("shop", "db", "tables", "cache"))
	s.size = map[string]string{"tables": large + " 1", "cache": "1024 1"}
	s.maxPause = time.Minute
	c, err := s.copy()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(s.order, " "); got != "tables cache tables uploads" {
		t.Errorf("copied in the order %q", got)
	}
	if s.during["cache"] != "db" || s.during["tables"] != "" || s.liveMounts() != "uploads tables" || len(c.warnings) != 1 {
		t.Errorf("paused %v, marked %q, warnings %q", s.during, s.liveMounts(), c.warnings)
	}
}

// The estimate was wrong, or something else is using the disk.
func TestTheAppGoesOnWhenTheTimeIsUp(t *testing.T) {
	freeOnDisk(t, 1<<40)
	s := newStillTest(t, app("shop", "web", "uploads"), app("shop", "db", "tables"))
	s.size = map[string]string{"tables": "1024 1", "uploads": "2048 0"}
	s.maxPause = 300 * time.Millisecond
	real := execDocker
	execDocker = func(ctx context.Context, in io.Reader, args ...string) (string, error) {
		for copies(args) && strings.Contains(strings.Join(args, " "), "uploads:") {
			s.mu.Lock()
			waiting := s.paused()
			s.mu.Unlock()
			if waiting == "" {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		return real(ctx, in, args...)
	}
	c, err := s.copy()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.warnings) != 1 || !strings.HasPrefix(c.warnings[0], "uploads (2.0 KB): not copied from one moment, because copying took longer than the 300ms") {
		t.Errorf("warnings %q", c.warnings)
	}
	if s.liveMounts() != "uploads" || s.during["tables"] != "web db" {
		t.Errorf("marked %q, tables copied with %q paused", s.liveMounts(), s.during["tables"])
	}
	if left := strings.Join(remaining(t, s.dir), " "); left != "tables.tar.gz uploads.tar.gz" {
		t.Errorf("left %q, want both copies kept", left)
	}
	if got := namesOf(c.paused); got != "db web" {
		t.Errorf("reported %q paused", got)
	}
	s.wantAllRunning()
}

func TestAnInterruptionWhileItCompressesLeavesNothing(t *testing.T) {
	vols := composeDocker(t, nil, composeContainer{project: "app", service: "web", running: true, mounts: []Mount{volume("data", "/data")}})
	writeFile(t, filepath.Join(vols, "data", "f"), strings.Repeat("hello", 1<<20))
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if found, _ := filepath.Glob(filepath.Join(dir, "*", "volumes", "data.tar.gz")); len(found) > 0 {
				cancel()
			}
		}
	}()
	res, err := RunContext(ctx, dir, Options{})
	cancel()
	<-done
	if err == nil {
		t.Skipf("it had finished before it could be interrupted: %v", res.Archive)
	}
	if left := leftIn(t, dir); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}

func TestAMountIsMeasuredAsItsCopyWillBe(t *testing.T) {
	files := map[string]string{"a": strings.Repeat("x", 1000), "sub/b": "", "sub/c with space|7": "1", insidePrefix + "20261222-101500/f": strings.Repeat("x", 5000)}
	want := int64(2*512 + 3*512 + 1024 + 512)
	dir := tree(t, t.TempDir(), files)
	j := newJob(context.Background(), "backup", t.TempDir())
	check := func(database bool) {
		t.Helper()
		p := &part{mountCopy: &mountCopy{mount: bind(dir, "/data")}}
		if j.measure(p); p.size != want || p.database != database {
			t.Errorf("a folder: %d bytes, database %v, want %d, %v", p.size, p.database, want, database)
		}
		if _, err := util.RunCmd("stat", "-c", "%s", dir); err != nil {
			return // not the stat that Alpine has
		}
		if out := inDir(t, measureScript, map[string]string{"/data": dir}); out != fmt.Sprintf("%d %d", want, map[bool]int{true: 1}[database]) {
			t.Errorf("a volume: %q, want %d, %v", out, want, database)
		}
	}
	check(false)
	writeFile(t, filepath.Join(dir, "sub", "Thumbs.db"), "")
	want += 512
	check(false)
	writeFile(t, filepath.Join(dir, "sub", "App.SQLite3"), "")
	want += 512
	check(true)
	if runtime.GOOS == "windows" {
		return
	}
	// Another name for a file that is there is only a name in the copy.
	if err := os.Link(filepath.Join(dir, "a"), filepath.Join(dir, "sub", "same as a")); err != nil {
		t.Fatal(err)
	}
	want += 512
	check(true)
}

func TestADrillSaysWhatWasCopiedLive(t *testing.T) {
	iso := &drillIsolation{mountDir: t.TempDir()}
	live, still := volume("media", "/media"), volume("tables", "/data")
	live.Live = true
	iso.warnLive([]Mount{live, still, live})
	if len(iso.warnings) != 1 || !strings.HasPrefix(iso.warnings[0], "media, media: copied while it could be written to") {
		t.Errorf("warnings %q", iso.warnings)
	}
}

func TestATimeOverTheLimitDoesNotReadLikeLess(t *testing.T) {
	freeOnDisk(t, 2<<20) // no room, so that what is expected does not depend on this disk
	s := newStillTest(t, app("shop", "db", "tables"))
	s.maxPause = 100 * time.Millisecond
	for size, want := range map[int64]string{gzipRate/10 + gzipRate/100: "for about 110ms, and 100ms", gzipRate/10 + 1: "for about 110ms, and", 60*gzipRate + 1: "for about 1m1s, and"} {
		s.size = map[string]string{"tables": fmt.Sprintf("%d 1", size)}
		if c, err := s.copy(); err != nil || len(c.warnings) != 1 || !strings.Contains(c.warnings[0], want) {
			t.Errorf("err %v, warnings %q, want %q", err, c.warnings, want)
		}
	}
}

func TestAPauseIsWrittenShortly(t *testing.T) {
	for d, want := range map[time.Duration]string{time.Minute: "1m", 90 * time.Second: "1m30s", 2 * time.Hour: "2h", 30 * time.Second: "30s", 10 * time.Minute: "10m"} {
		if got := shortly(d); got != want {
			t.Errorf("%v is written %q, want %q", d, got, want)
		}
	}
}
