package backup

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/util"
)

// volumeSite is an archive of a volume, v, and a folder, data, with the folder
// changed since and one container on both. During the volume's swap, which is a
// docker command, a test can do what something else does meanwhile.
func volumeSite(t *testing.T) (site, *fakeDocker, *fakeContainer) {
	t.Helper()
	s := newSite(t, map[string]map[string]string{"data": {"f": "old"}, "vol": {"f": "old"}}, "data", "vol")
	volumes := filepath.Join(filepath.Dir(s.archive), "backup_x", "volumes")
	if err := os.Rename(payloadOf(s.path("vol"), volumes), payloadOf("v", volumes)); err != nil {
		t.Fatal(err)
	}
	s.pack(t, Manifest{Services: []ServiceInfo{{Name: "s", Mounts: []Mount{
		{Type: "bind", Name: s.path("data"), Source: s.path("data")},
		{Type: "volume", Name: "v"},
	}}}})
	s.rewrite(t, "data", map[string]string{"f": "new", "n": "new"})
	app := &fakeContainer{id: "c1", name: "app", status: "running", started: "2026-01-01T00:00:00Z",
		mounts: []map[string]any{bindOf(s.path("data"), true), volumeOf("v")}}
	d := useDocker(t, app)
	d.volumes = []string{"v"}
	return s, d, app
}

// ran reports whether args run this script in a helper.
func ran(args []string, script string) bool { return slices.Contains(args, script) }

// during calls do each time the helper with this script runs.
func (f *fakeDocker) during(script string, do func()) {
	f.on["run"] = func(args []string) error {
		if ran(args, script) {
			do()
		}
		return nil
	}
}

func (f *fakeDocker) ranScript(script string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, "run ") && strings.Contains(c, script) {
			n++
		}
	}
	return n
}

// Docker resolves a folder when the container starts. One that a self-heal rule
// restarted during the swap went on writing to the old folder, which the output
// said to delete.
func TestAContainerStartedDuringTheSwapTakesItBack(t *testing.T) {
	cases := map[string]func(d *fakeDocker, app *fakeContainer){
		"one that was stopped for it": func(d *fakeDocker, app *fakeContainer) { d.start(app) },
		"another one": func(d *fakeDocker, app *fakeContainer) {
			c := &fakeContainer{id: "c2", name: "app-2", mounts: app.mounts}
			d.containers = append(d.containers, c)
			d.start(c)
		},
		"one that has ended again": func(d *fakeDocker, app *fakeContainer) { d.start(app); app.status = "exited" },
	}
	for name, stray := range cases {
		t.Run(name, func(t *testing.T) {
			s, d, app := volumeSite(t)
			d.during(swapScript, func() { stray(d, app) })
			_, err := s.restore()
			if err == nil || !strings.Contains(err.Error(), "container app") ||
				!strings.Contains(err.Error(), "started by something else") || !strings.Contains(err.Error(), "nothing was changed") ||
				!strings.Contains(err.Error(), "alert rule with action: restart in a homebutler of 1.16.0 or earlier that runs as another user") {
				t.Fatalf("err = %v, want it to name the container and say nothing was changed", err)
			}
			wantContents(t, s.path("data"), "f=new n=new")
			if d.ranScript(undoScript) != 1 {
				t.Error("the volume was not put back")
			}
			for _, c := range d.containers {
				if c.status != "running" {
					t.Errorf("%s was left %s", c.name, c.status)
				}
			}
			// Whatever ran was stopped before its data moved back under it.
			stops := 0
			for _, c := range d.calls {
				if strings.HasPrefix(c, "stop ") {
					stops++
				}
				if strings.Contains(c, undoScript) {
					break
				}
			}
			if name != "one that has ended again" && stops != 2 {
				t.Errorf("%d stops before the undo, want the first one and the stray's", stops)
			}
		})
	}
}

func TestAStrayThatCannotBeStoppedIsNamedBesideTheResult(t *testing.T) {
	s, d, app := volumeSite(t)
	d.during(swapScript, func() {
		c := &fakeContainer{id: "c2", name: "nightly-job", autoRemove: true, mounts: app.mounts}
		d.containers = append(d.containers, c)
		d.start(c)
	})
	result, err := s.restore()
	if err == nil || result == nil {
		t.Fatalf("result = %v, err = %v; want both", result, err)
	}
	for _, want := range []string{"the data was restored", "nightly-job", "run this restore again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want %q in it", err, want)
		}
	}
	wantContents(t, s.path("data"), "f=old")
	if app.status != "running" {
		t.Error("the app was left stopped")
	}
}

// Started once everything is in place, a container is right but for a folder it
// may have been given a moment earlier, so it is only started afresh.
func TestAContainerStartedRightAfterTheSwapIsRestarted(t *testing.T) {
	s, d, app := volumeSite(t)
	strayed := false
	d.on["run"] = func(args []string) error {
		if !strayed && d.ranScript(swapScript) == 1 && !ran(args, swapScript) {
			strayed = true
			d.start(app)
		}
		return nil
	}
	result, err := s.restore()
	if err != nil || result.Status != RestoreComplete {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	if !strayed || len(d.called("stop c1")) != 2 || app.status != "running" {
		t.Errorf("stopped %d times and now %s, want it started afresh", len(d.called("stop c1")), app.status)
	}
}

// While the app is down the self-heal rules are told so.
func TestAStoppedContainerIsHeldUntilItIsStartedAgain(t *testing.T) {
	s, d, app := volumeSite(t)
	var held, going bool
	d.during(keepScript, func() { _, going, held = deliberate.Held("app", parseTime(t, app.started)) })
	before := parseTime(t, app.started)
	if _, err := s.restore(); err != nil {
		t.Fatal(err)
	}
	if !held || !going {
		t.Errorf("held %v, going %v while the restore had it down", held, going)
	}
	if _, _, held := deliberate.Held("app", before); held {
		t.Error("still held after the restore")
	}
}

// A container in another one's network loses it when only that one is stopped
// and started, and stays up without it.
func TestAttachedContainersAreRestartedAroundTheOneTheyAreAttachedTo(t *testing.T) {
	s := oneSite(t)
	gw := strings.Repeat("a", 64)
	// The client was started first, as after a restart of the gateway alone.
	d := useDocker(t,
		&fakeContainer{id: gw, name: "gw", status: "running", started: "2026-01-02T00:00:00Z", mounts: []map[string]any{bindOf(s.path("data"), true)}},
		&fakeContainer{id: "client", name: "client", status: "running", started: "2026-01-01T00:00:00Z", network: "container:" + gw},
		&fakeContainer{id: "deeper", name: "deeper", status: "running", started: "2026-01-01T00:00:00Z", network: "container:client"},
		&fakeContainer{id: "off", name: "off", status: "exited", network: "container:" + gw},
		&fakeContainer{id: "apart", name: "apart", status: "running", network: "bridge"},
	)
	result, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"stop deeper", "stop client", "stop " + gw}; !slices.Equal(d.called("stop"), want) {
		t.Errorf("stops %q, want %q", d.called("stop"), want)
	}
	if want := []string{"start " + gw, "start client", "start deeper"}; !slices.Equal(d.called("start"), want) {
		t.Errorf("starts %q, want %q", d.called("start"), want)
	}
	if len(result.Stopped) != 3 || len(result.Started) != 3 {
		t.Errorf("result names stopped %v and started %v", result.Stopped, result.Started)
	}
}

func TestAnAttachedContainerThatCannotBeStoppedStopsTheRestore(t *testing.T) {
	s := oneSite(t)
	d := useDocker(t,
		&fakeContainer{id: "gw", name: "gw", status: "running", mounts: []map[string]any{bindOf(s.path("data"), true)}},
		&fakeContainer{id: "shell", name: "netshoot", status: "running", autoRemove: true, network: "container:gw"},
	)
	_, err := s.restore()
	if err == nil || !strings.Contains(err.Error(), "netshoot is attached to container gw, which uses the data, and was started with --rm") {
		t.Fatalf("err = %v", err)
	}
	if len(d.called("stop")) != 0 {
		t.Error("stopped a container for a restore that could not go ahead")
	}
}

// The old data of a volume is in its own volume before the volume changes.
func TestAVolumesOldDataIsCopiedBeforeTheSwap(t *testing.T) {
	s, d, _ := volumeSite(t)
	result, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	var kept string
	for _, k := range result.Kept {
		if k.Target == "v" {
			kept = k.Volume
		}
	}
	if kept == "" || !slices.Contains(d.volumes, kept) {
		t.Fatalf("kept = %+v and volumes = %v, want the old data of v in a volume of its own", result.Kept, d.volumes)
	}
	at := func(what string) int {
		return slices.IndexFunc(d.calls, func(c string) bool { return strings.Contains(c, what) })
	}
	created, copied, swapped := at("volume create --label "+keptLabel+"=v --label "+keptByLabel+"="), at(keepScript), at(swapScript)
	if created < 0 || copied < created || swapped < copied {
		t.Errorf("created at %d, copied at %d, swapped at %d", created, copied, swapped)
	}
	if !strings.Contains(d.calls[copied], "-v "+kept+":/kept") {
		t.Errorf("copied with %s", d.calls[copied])
	}
}

func TestAFullDockerDiskSaysWhichDiskAndWhatToDo(t *testing.T) {
	s, d, app := volumeSite(t)
	d.on["run"] = func(args []string) error {
		if ran(args, keepScript) {
			return errors.New("exit status 1: tar: write error: No space left on device")
		}
		return nil
	}
	_, err := s.restore()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"No space left", "/var/lib/docker", "--no-keep", "nothing was changed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want %q in it", err, want)
		}
	}
	if len(d.volumes) != 1 || app.status != "running" {
		t.Errorf("left volumes %v and the app %s", d.volumes, app.status)
	}
}

func TestNoKeepDeletesTheOldDataOnlyAfterTheSwap(t *testing.T) {
	s, d, app := volumeSite(t)
	restore := func() (*RestoreResult, error) {
		return Restore(s.archive, RestoreOptions{AllowBind: []string{s.dir}, NoKeep: true})
	}
	// A swap that fails still has what to go back to.
	d.on["run"] = func(args []string) error {
		if ran(args, swapScript) {
			return errors.New("it broke")
		}
		return nil
	}
	if _, err := restore(); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("err = %v", err)
	}
	wantContents(t, s.path("data"), "f=new n=new")

	d.on["run"] = nil
	result, err := restore()
	if err != nil {
		t.Fatal(err)
	}
	wantContents(t, s.path("data"), "f=old")
	if left, _ := filepath.Glob(s.path("data" + keptInfix + "*")); len(left) != 0 || len(result.Kept) != 0 {
		t.Errorf("kept %+v, and on disk %v", result.Kept, left)
	}
	if len(d.volumes) != 1 || len(d.called("volume create")) != 0 {
		t.Errorf("volumes = %v, want no copy made", d.volumes)
	}
	if app.status != "running" {
		t.Error("the app was left stopped")
	}
}

// Until a container is stopped nobody needs it in the note, and from then on a
// kill leaves nothing else that says what to start again.
func TestTheNoteNamesAContainerFromItsStopOn(t *testing.T) {
	s := oneSite(t)
	mounts := []map[string]any{bindOf(s.path("data"), true)}
	d := useDocker(t,
		&fakeContainer{id: fullID("1"), name: "one", status: "running", mounts: mounts},
		&fakeContainer{id: fullID("2"), name: "two", status: "running", mounts: mounts},
	)
	stops := 0
	d.on["stop"] = func(args []string) error {
		stops++
		n, err := readJournal(filepath.Dir(s.archive))
		if err != nil || len(n.Restores) != 1 || len(n.Restores[0].Stopped) != stops || n.Restores[0].Stopped[stops-1].ID != args[1] {
			t.Errorf("stop %d is of %s with the note %+v, %v", stops, args[1], n, err)
		}
		if c := CutOffRestores(filepath.Dir(s.archive)); len(c) != 0 {
			t.Errorf("a restore that is running is reported as cut off: %+v", c)
		}
		return nil
	}
	if _, err := s.restore(); err != nil {
		t.Fatal(err)
	}
	wantNothingLeft(t, filepath.Dir(s.archive))
}

// One that is cut short while it stops them has started them again, and there
// is nothing left for doctor to report.
func TestARestoreThatFailsWhileStoppingLeavesNoNote(t *testing.T) {
	s := oneSite(t)
	mounts := []map[string]any{bindOf(s.path("data"), true)}
	d := useDocker(t,
		&fakeContainer{id: fullID("1"), name: "one", status: "running", mounts: mounts},
		&fakeContainer{id: fullID("2"), name: "two", status: "running", mounts: mounts},
		&fakeContainer{id: fullID("3"), name: "three", status: "running", mounts: mounts},
	)
	d.on["stop"] = func([]string) error {
		if len(d.called("stop")) == 2 {
			return errors.New("it does not stop")
		}
		return nil
	}
	if _, err := s.restore(); err == nil || !strings.Contains(err.Error(), "it does not stop") {
		t.Fatalf("err = %v", err)
	}
	wantNothingLeft(t, filepath.Dir(s.archive))
	for _, c := range d.containers {
		if c.status != "running" {
			t.Errorf("%s was left %s", c.name, c.status)
		}
	}
}

// killed stands for a kill -9: nothing after it runs.
type killed struct{}

// A kill between two moves of the swap inside a folder that cannot be renamed.
// The run after it has only what is on disk to go by.
func TestAKillWhileTheOldFilesMoveOutLosesNothing(t *testing.T) {
	s, b, j := inPlaceSite(t)
	for _, step := range []func(*job) error{b.prepare, b.stage, b.keep} {
		if err := step(j); err != nil {
			t.Fatal(err)
		}
	}
	func() {
		moves := 0
		renameEntry = func(from, to string) error {
			if moves++; moves == 2 {
				panic(killed{})
			}
			return os.Rename(from, to)
		}
		defer func() {
			renameEntry = os.Rename
			if _, ok := recover().(killed); !ok {
				t.Fatal("the swap was not cut off")
			}
		}()
		_ = b.swap(j)
	}()
	j.end()

	r, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Kept) != 1 {
		t.Fatalf("kept = %+v, want the old files in one place", r.Kept)
	}
	wantContents(t, r.Kept[0].Path, oneNew)
	wantNothingLeft(t, s.dir)
}

// A backup of a mount point holds what the restore before it kept in there. It
// could not be restored for as long as the original was there too.
func TestWhatAnEarlierRestoreKeptIsNotRestored(t *testing.T) {
	s, _, _ := inPlaceSite(t)
	first, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	original := first.Kept[0].Path
	tree(t, s.path("data"), map[string]string{stagePrefix + "0-0000dead/new/f": "staging"})
	payload := payloadOf(s.path("data"), filepath.Join(filepath.Dir(s.archive), "backup_x", "volumes"))
	if _, err := util.RunCmd("tar", "czf", payload, "-C", s.path("data"), "."); err != nil {
		t.Fatal(err)
	}
	s.pack(t, Manifest{Services: []ServiceInfo{{Name: "s", Mounts: []Mount{{Type: "bind", Name: s.path("data"), Source: s.path("data")}}}}})

	second, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	wantContents(t, original, oneNew)
	wantNothingLeft(t, s.dir)
	if !slices.ContainsFunc(second.Warnings, func(w string) bool { return strings.Contains(w, filepath.Base(original)) }) {
		t.Errorf("warnings = %q, want one naming what was left out", second.Warnings)
	}
	for _, k := range second.Kept {
		if err := os.RemoveAll(k.Path); err != nil {
			t.Fatal(err)
		}
	}
	wantContents(t, s.path("data"), oneOld)
}

func parseTime(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatal(err)
	}
	return at
}
