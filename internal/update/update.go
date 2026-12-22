// Package update moves an app homebutler installed to the image its tag names
// now, and moves it back when the new version does not work.
//
// An image alone cannot be moved back: a new version may migrate its database at
// the first start, and the old one then refuses it. So the app is stopped, its
// data is copied beside itself, and a rollback puts the copy and the old image
// back together. What the app wrote after the copy is then not in its live data.
// It is kept, and the result says where.
//
// Each step is on disk before it is taken. An update that was killed is finished
// or undone by the next one of the same app, and until then no other job of
// homebutler touches that app.
//
// The compose file is only read.
package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/install"
)

// Status is how an update ended.
type Status string

const (
	Available      Status = "available"       // the registry has another image; only a dry run says so
	Unchanged      Status = "unchanged"       // the app runs what its tag names
	Updated        Status = "updated"         // the new version runs, and answered for a while
	Refused        Status = "refused"         // homebutler will not begin; nothing was changed
	NotUpdated     Status = "not_updated"     // it was given up before the new version started; the old one runs on its data
	RolledBack     Status = "rolled_back"     // the new version did not work; the old image and data are back, and work
	RollbackFailed Status = "rollback_failed" // the old version could not be brought back to where it works
)

// Statuses is the whole vocabulary.
func Statuses() []Status {
	return []Status{Available, Unchanged, Updated, Refused, NotUpdated, RolledBack, RollbackFailed}
}

// Version says which of the two versions the app's containers run.
type Version string

const (
	Old  Version = "old"
	New  Version = "new"
	None Version = "none"    // it is down
	Else Version = "unknown" // docker did not say, or it is part one and part the other
)

// Options is what an update can be asked for.
type Options struct {
	// DryRun says what an update would do. It asks the registry which image the
	// tag names, pulls nothing and changes nothing.
	DryRun bool
	// Wait is how long the new version may take to answer, for an app with a
	// large database to migrate. Zero is the limit of its health check.
	Wait time.Duration
	// Step is told each state once it is on disk and before the step is taken.
	Step func(State)
}

// Result is how an update went.
type Result struct {
	App    string `json:"app"`
	Status Status `json:"status"`
	// Reason is why, for every status but available, unchanged and updated.
	Reason   string  `json:"reason,omitempty"`
	Services []Image `json:"services"`
	// Running is which version the containers run now, and Answers whether the
	// app passed its health check when it was last asked, or nil when it was not.
	// Passing means that it answers, not that everything in it works.
	Running Version `json:"running"`
	Answers *bool   `json:"answers,omitempty"`
	// SnapshotAt is when the app had been stopped for the copy, and FailedAt when
	// the new version was given up. After a rollback, what was written between
	// them is not in the live data. Kept is the folder it is in. Nothing removes
	// that but a purge.
	SnapshotAt time.Time `json:"snapshot_at,omitzero"`
	FailedAt   time.Time `json:"failed_at,omitzero"`
	Kept       string    `json:"kept,omitempty"`
	// Log is the last the new version printed before it was removed.
	Log string `json:"log,omitempty"`
	// Snapshot is the copy of the data from before a good update. It and the old
	// image stay until the next update that pulls something.
	Snapshot      string `json:"snapshot,omitempty"`
	SnapshotBytes int64  `json:"snapshot_bytes,omitempty"`
	// EarlierKept are the folders earlier failed updates kept.
	EarlierKept []string `json:"earlier_kept,omitempty"`
	// Recovered says what became of an earlier update that was cut off.
	Recovered   string   `json:"recovered,omitempty"`
	Interrupted bool     `json:"interrupted,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

// Image is one service's image before and after. After is empty when it is not
// known.
type Image struct {
	Service string `json:"service"`
	Image   string `json:"image"`
	Before  string `json:"before,omitempty"`
	After   string `json:"after,omitempty"`
}

var errInterrupted = errors.New("it was interrupted")

type engine struct {
	app         string
	opts        Options
	catalogue   install.App
	health      backup.HealthCheck
	dir         string // the app's folder, without links
	composeFile string
	lock        *install.AppLock
	rec         record
	found       []container // the app's containers as the plan found them
	size        int64
	res         Result
}

// Run updates one app. It always returns with the app in the state it names, on
// a signal and when ctx is cancelled too: both undo the update.
func Run(ctx context.Context, app string, opts Options) Result {
	e := &engine{app: app, opts: opts, res: Result{App: app, Services: []Image{}, Running: Else}}
	if err := e.open(); err != nil {
		e.refuse(err)
		return e.res
	}
	defer e.lock.Release()
	if !opts.DryRun {
		var letGo func()
		ctx, letGo = untilSignal(ctx)
		defer letGo()
	}
	e.run(ctx)
	e.describe()
	return e.res
}

func (e *engine) refuse(err error) {
	e.res.Status, e.res.Reason = Refused, err.Error()
	e.res.Interrupted = errors.Is(err, errInterrupted)
}

func (e *engine) run(ctx context.Context) {
	last, err := e.readRecord()
	if err != nil {
		e.refuse(err)
		return
	}
	if last.State != "" && (!last.Finished || last.State == string(RollbackFailed)) {
		if e.opts.DryRun {
			e.refuse(fmt.Errorf("the update of %s did not end (%s). Without --dry-run, homebutler finishes or undoes it first", last.StartedAt.Format(time.DateTime), last.State))
			return
		}
		e.rec = last
		if e.recover(ctx) {
			return
		}
		e.res = Result{App: e.app, Services: e.res.Services, Recovered: e.res.Recovered, Warnings: e.res.Warnings}
		last = e.rec
	}
	e.rec = record{SnapshotBytes: last.SnapshotBytes} // it is there until this one makes its own
	if err := e.plan(ctx); err != nil {
		e.refuse(err)
		return
	}
	if e.opts.DryRun {
		e.dryRun(ctx)
		return
	}
	e.update(ctx)
}

func (e *engine) update(ctx context.Context) {
	changed, err := e.prepare(ctx)
	if err != nil && ctx.Err() != nil {
		err = errInterrupted
	}
	if err != nil || !changed {
		// Nothing of the app was touched.
		e.putTagsBack()
		status := Unchanged
		if err != nil {
			status = NotUpdated
		}
		e.finish(status, err)
		return
	}
	if err := e.snapshot(ctx); err != nil {
		e.startOld(err)
		return
	}
	e.replace(ctx)
}

// prepare gets everything ready while the app runs: the old image is kept under
// a name of homebutler's own, and the new one pulled.
func (e *engine) prepare(ctx context.Context) (changed bool, err error) {
	now := time.Now()
	e.rec.ID, e.rec.StartedAt = now.Format("20060102-150405.000"), now
	if err := e.mkdir(filepath.Join(e.dir, ".update")); err != nil {
		return false, err
	}
	for i := range e.rec.Services {
		// It fails when the name means nothing here any more.
		e.rec.Services[i].Tagged, _ = e.imageID(ctx, e.rec.Services[i].Image)
	}
	if err := errors.Join(e.save(Prepared), e.writeReserve()); err != nil {
		return false, err
	}
	for _, s := range e.rec.Services {
		if _, err := e.docker(ctx, quick, "tag", s.OldImage, e.rollbackTag(s)); err != nil {
			return false, fmt.Errorf("the image it runs could not be kept: %w", err)
		}
	}
	if _, err := e.compose(ctx, long, "pull", "--quiet"); err != nil {
		return false, fmt.Errorf("the new image could not be pulled: %w", err)
	}
	for i := range e.rec.Services {
		s := &e.rec.Services[i]
		if s.NewImage, err = e.imageID(ctx, s.Image); err != nil {
			return false, err
		}
		s.NewDigest = e.digest(s.NewImage, s.Image)
		changed = changed || s.NewImage != s.OldImage
	}
	if !changed {
		return false, nil
	}

	// A pull can take long enough for both to have changed.
	if err := e.room(e.rec.SnapshotBytes); err != nil {
		return false, err
	}
	all, err := e.containers(ctx)
	if err != nil {
		return false, err
	}
	for _, s := range e.rec.Services {
		if c := of(all, s); c == nil || !c.running() || !c.State.StartedAt.Equal(s.Run) {
			return false, fmt.Errorf("container %s was restarted or stopped by something else meanwhile", s.Container)
		}
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	// Only now, with another one to be made.
	return true, e.dropEarlier(ctx)
}

// dropEarlier removes the snapshot and the image of the update before. What a
// failed one kept stays.
func (e *engine) dropEarlier(ctx context.Context) error {
	entries, err := os.ReadDir(filepath.Join(e.dir, ".update"))
	if err != nil {
		return err
	}
	for _, d := range entries {
		at := filepath.Join(e.dir, ".update", d.Name())
		if !d.IsDir() || d.Name() == e.rec.ID {
			continue
		}
		if exists(filepath.Join(at, snapshotDir)) || exists(filepath.Join(at, copyingDir)) {
			if _, err := e.files(ctx, opDrop, d.Name(), nil); err != nil {
				return fmt.Errorf("the snapshot of the update before could not be removed: %w", err)
			}
		}
		_ = os.Remove(at) // when nothing is left in it
	}
	e.rec.SnapshotBytes = 0
	install.RemoveRollbackImages(e.app, e.rec.ID)
	return nil
}

// snapshot stops the app and copies its data.
func (e *engine) snapshot(ctx context.Context) error {
	if err := e.save(Stopping); err != nil {
		return err
	}
	for _, s := range e.rec.Services {
		deliberate.Hold(s.Container, "update", s.Run)
	}
	bg := context.WithoutCancel(ctx)
	if err := e.stop(bg); err != nil {
		return err
	}
	e.rec.SnapshotAt = time.Now()
	if err := e.save(Snapshotting); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return errInterrupted
	}
	if _, err := e.files(ctx, opCopy, e.rec.ID, e.rec.Units); err != nil {
		if ctx.Err() != nil {
			return errInterrupted
		}
		return fmt.Errorf("its data could not be copied: %w", err)
	}
	e.rec.SnapshotBytes = e.size
	// A restart policy, when docker itself is restarted, or somebody else: the
	// copy is then of data that moved.
	all, err := e.containers(bg)
	if err != nil {
		return err
	}
	for _, s := range e.rec.Services {
		if c := of(all, s); c == nil || c.running() || !c.State.StartedAt.Equal(s.Run) {
			return fmt.Errorf("something else started container %s while its data was being copied", s.Container)
		}
	}
	if ctx.Err() != nil {
		return errInterrupted
	}
	return nil
}

// stop stops the app's containers and tells the watcher that it did.
func (e *engine) stop(ctx context.Context) error {
	all, err := e.containers(ctx)
	if err != nil {
		return err
	}
	done := announce(all)
	_, err = e.compose(ctx, slow, "stop")
	done(err == nil)
	if err != nil {
		return fmt.Errorf("it could not be stopped: %w", err)
	}
	return nil
}

// announce tells the watcher that homebutler is about to end the runs the
// containers are on.
func announce(all []container) (done func(ok bool)) {
	var dones []func(bool)
	for _, c := range all {
		if c.running() {
			dones = append(dones, deliberate.Begin("update", c.Name, c.State.StartedAt))
		}
	}
	return func(ok bool) {
		for _, d := range dones {
			d(ok)
		}
	}
}

// start brings the app up with a compose command. The watcher is told that the
// runs in ended, and the one the app was on before the update, are what the new
// ones take the place of: it may have seen either last.
func (e *engine) start(ctx context.Context, ended []container, args ...string) error {
	for _, s := range e.rec.Services {
		var c container
		c.Name, c.State.Status, c.State.StartedAt = s.Container, "running", s.Run
		ended = append(ended, c)
		// From here until the end it is about whatever container has the name.
		deliberate.Hold(s.Container, "update", time.Time{})
	}
	done := announce(ended)
	_, err := e.compose(ctx, slow, args...)
	done(err == nil)
	return err
}

// up makes the containers from the images the compose file names, as those are
// on this machine.
func (e *engine) up(ctx context.Context, ended []container, args ...string) error {
	return e.start(ctx, ended, append([]string{"up", "-d", "--pull", "never", "--no-build"}, args...)...)
}

// replace starts the new version, and sees whether it stays.
func (e *engine) replace(ctx context.Context) {
	bg := context.WithoutCancel(ctx)
	if err := e.save(Switching); err != nil {
		e.startOld(err)
		return
	}
	if err := e.up(bg, nil, "--force-recreate"); err != nil {
		e.rollBack(fmt.Errorf("the new version could not be started: %w", err))
		return
	}
	if err := e.save(Checking); err != nil {
		e.rollBack(err)
		return
	}
	if err := e.check(ctx, e.limit(true), steadyNew, newImage); err != nil {
		if !errors.Is(err, errInterrupted) {
			err = fmt.Errorf("the new version did not work: %w", err)
		}
		e.rollBack(err)
		return
	}
	e.finish(Updated, nil)
}

// startOld undoes an update that has not got as far as the new version: the data
// was only read.
func (e *engine) startOld(cause error) {
	ctx := context.Background()
	// The note must not say that there is a snapshot when it goes.
	err := e.save(Stopping)
	if err == nil {
		_, err = e.files(ctx, opDrop, e.rec.ID, nil)
	}
	if err != nil {
		e.warn("the unfinished copy of its data could not be removed: %v", err)
	}
	_ = os.Remove(filepath.Join(e.dir, ".update", e.rec.ID))
	e.rec.SnapshotBytes = 0
	e.putTagsBack()
	if err = e.start(ctx, nil, "start"); err != nil { // its container is gone
		if err = e.tagOld(); err == nil {
			err = e.up(ctx, nil)
		}
	}
	if err == nil {
		err = e.check(ctx, e.limit(false), steadyOld, oldImage)
	}
	if err != nil {
		e.finish(RollbackFailed, fmt.Errorf("%w. The old version was started again and does not work: %w", cause, err))
		return
	}
	e.finish(NotUpdated, cause)
}

// rollBack takes the new version away and puts the old one back on the data it
// had. A signal does not stop it.
func (e *engine) rollBack(cause error) {
	ctx := context.Background()
	if e.rec.FailedAt.IsZero() { // or this run finishes what another began
		e.rec.FailedAt, e.rec.Reason = time.Now(), cause.Error()
	}
	e.rec.SnapshotBytes = 0
	fail := func(what string, err error) {
		e.finish(RollbackFailed, fmt.Errorf("%w. %s: %w", cause, what, err))
	}
	all, err := e.containers(ctx)
	if err != nil {
		fail("The new version could not be stopped", err)
		return
	}
	if e.rec.state() != RollingBack {
		e.keepLog(ctx, all)
	}
	if err := e.stop(ctx); err != nil {
		fail("The new version could not be stopped", err)
		return
	}
	if err := e.save(RollingBack); err != nil {
		fail("The new version was stopped, and nothing was put back yet", err)
		return
	}
	if lost := e.lost(); lost != "" {
		fail("The new version was stopped and nothing was put back", fmt.Errorf("the copy of %s from before the update is gone, and the old version may not read what is there now. Restore a backup of it", lost))
		return
	}
	// Before any data moves. A restart policy could otherwise start the new
	// version on the old data after a reboot, and migrate the only copy of it.
	// Listed again, for what an interrupted recreation left.
	left, err := e.containers(ctx)
	if err == nil && len(left) > 0 {
		args := []string{"rm", "-f"}
		for _, c := range left {
			args = append(args, c.ID)
		}
		_, err = runDocker(ctx, slow, nil, e.lock.File(), args...)
	}
	if err != nil {
		fail("The new version was stopped but could not be removed, so its data was not put back", err)
		return
	}
	if e.pending() {
		if _, err := e.files(ctx, opSwap, e.rec.ID, e.rec.Units); err != nil {
			fail("The data from before the update could not be put back. It is in "+e.path(snapshotDir), err)
			return
		}
	}
	if err := e.tagOld(); err != nil {
		fail("Its data is back, but the old image is not", err)
		return
	}
	if err := e.up(ctx, all); err != nil {
		fail("Its data is back, but the old version could not be started", err)
		return
	}
	if err := e.check(ctx, e.limit(false), steadyOld, oldImage); err != nil {
		fail("The old image and data are back, and do not work either", err)
		return
	}
	e.finish(RolledBack, cause)
}

// recover finishes or undoes an update that was cut off. done is false when the
// app is as it was before that one, so that a new one can begin.
func (e *engine) recover(ctx context.Context) (done bool) {
	bg := context.WithoutCancel(ctx)
	was := e.rec
	cause := fmt.Errorf("the update of %s was cut off (%s)", was.StartedAt.Format(time.DateTime), was.State)
	if was.Reason != "" {
		cause = errors.New(was.Reason)
	}
	say := func(what string) {
		e.res.Recovered = fmt.Sprintf("The update of %s had not ended (%s). %s", was.StartedAt.Format(time.DateTime), was.State, what)
	}
	// It ends by itself when the update that started it is gone, but not at once.
	_, _ = e.docker(bg, quick, "rm", "-f", e.helperName())
	all, err := e.containers(bg)
	if err != nil {
		e.finishLater(fmt.Errorf("%w, and docker does not say how the app is: %w", cause, err))
		return true
	}
	e.found = all
	up := len(all) > 0
	for _, s := range e.rec.Services {
		c := of(all, s)
		up = up && c != nil && c.running()
	}

	switch was.state() {
	case Prepared:
		e.putTagsBack()
		e.finish(NotUpdated, cause)
		say("The app had not been touched.")
		return false
	case Stopping, Snapshotting:
		e.startOld(cause)
		say("The app was stopped for it and was started again, on its own data.")
		return e.res.Status != NotUpdated
	case Switching, Checking:
		// The new version may have been in use since. So it is looked at as it
		// is, before anything is undone.
		say("It was finished.")
		if !up {
			if err := e.up(bg, all); err != nil {
				e.rollBack(fmt.Errorf("%w, and the new version could not be started: %w", cause, err))
				say("It was undone.")
				return true
			}
		}
		if all, err := e.containers(bg); err == nil && e.runs(all, oldImage) && !e.runs(all, newImage) {
			// It may have been put back by hand, on data that the new version
			// changed. The snapshot goes only if it works on that.
			if err := e.check(bg, e.limit(false), steadyOld, oldImage); err != nil {
				e.rollBack(cause)
				say("It was undone.")
				return true
			}
			e.startOld(cause)
			say("The old version was running and works.")
			return e.res.Status != NotUpdated
		}
		err := e.save(Checking)
		if err == nil {
			err = e.check(ctx, e.limit(true), steadyNew, nil)
		}
		switch {
		case err == nil:
			e.finish(Updated, nil)
		case errors.Is(err, errInterrupted):
			// Not undone, for the same reason. The note still says checking.
			e.refuse(fmt.Errorf("%w, and looking at the new version was interrupted: %w. Run it again to finish", cause, err))
		default:
			e.rollBack(fmt.Errorf("%w, and the new version did not work: %w", cause, err))
			say("It was undone.")
		}
		return true
	case RollingBack:
		e.rollBack(cause)
		say("The rollback was finished.")
		return true
	}
	// A rollback that failed. Somebody may have seen to the app since.
	if up && !e.pending() && e.check(ctx, nowLimit, steadyOld, nil) == nil {
		e.finish(RolledBack, cause)
		say("The app works now.")
		return false
	}
	e.rollBack(cause)
	say("The rollback was tried again.")
	return true
}

// finishLater ends this run with the note left as it is.
func (e *engine) finishLater(err error) {
	e.res.Status, e.res.Reason = RollbackFailed, err.Error()
}

// finish writes down how it ended and what is left to know about it.
func (e *engine) finish(s Status, cause error) {
	e.res.Status, e.res.Reason = s, ""
	if cause != nil {
		e.res.Reason = cause.Error()
		e.res.Interrupted = errors.Is(cause, errInterrupted)
		if e.rec.Reason == "" {
			e.rec.Reason = e.res.Reason
		}
	}
	// What a rollback left undone keeps every other job off the app.
	e.rec.Finished = s != RollbackFailed || !e.pending()
	if err := e.save(State(s)); err != nil {
		e.rec.Finished = false
		e.warn("%v. The next update of %s will look at the app again", err, e.app)
	}
	_ = os.Remove(e.reserve())
	for _, c := range e.rec.Services {
		deliberate.Release(c.Container)
	}
	switch s {
	case Updated:
		e.res.Snapshot, e.res.SnapshotBytes = e.path(snapshotDir), e.rec.SnapshotBytes
	case Unchanged, NotUpdated, RolledBack:
		// The tag of the compose file names the old image again, or still.
		for _, s := range e.rec.Services {
			_, _ = e.docker(context.Background(), quick, "image", "rm", e.rollbackTag(s))
		}
	}
	if s == RolledBack || s == RollbackFailed {
		if exists(e.path(failedDir)) {
			e.res.SnapshotAt, e.res.FailedAt, e.res.Kept = e.rec.SnapshotAt, e.rec.FailedAt, e.path(failedDir)
			if free, err := freeSpace(e.dir); err == nil && free < spare {
				e.warn("the disk of %s has only %s left, and what the new version wrote is on it. Move or delete %s once you do not need it", e.dir, megabytes(free), e.res.Kept)
			}
		}
		if exists(e.path(logName)) {
			e.res.Log = e.path(logName)
		}
	}
}

// describe fills in what is asked of the machine and not remembered.
func (e *engine) describe() {
	for _, s := range e.rec.Services {
		before, after := s.OldDigest, s.NewDigest
		if before == "" {
			before = s.OldImage
		}
		if after == "" {
			after = s.NewImage
		}
		e.res.Services = append(e.res.Services, Image{Service: s.Name, Image: s.Image, Before: before, After: after})
	}
	kept, _ := filepath.Glob(filepath.Join(e.dir, ".update", "*", failedDir))
	sort.Strings(kept)
	for _, k := range kept {
		if k != e.res.Kept {
			e.res.EarlierKept = append(e.res.EarlierKept, k)
		}
	}
	e.res.Running = Else
	if len(e.rec.Services) == 0 {
		return
	}
	all, err := e.containers(context.Background())
	if err != nil {
		return
	}
	up := 0
	for _, c := range all {
		if c.running() {
			up++
		}
		for _, m := range c.Mounts {
			if m.Type == "volume" && m.RW && e.res.Status == Updated {
				e.warn("the new version keeps %s in a Docker volume that docker-compose.yml does not name. It is not in the app's folder, and is lost when the container is replaced", m.Destination)
			}
		}
	}
	switch {
	case up == 0:
		e.res.Running, e.res.Answers = None, new(bool)
	case up < len(e.rec.Services):
	case e.runs(all, oldImage):
		e.res.Running = Old
	case e.runs(all, newImage):
		e.res.Running = New
	}
}

// runs reports whether every service runs the image it is asked about.
func (e *engine) runs(all []container, image func(service) string) bool {
	for _, s := range e.rec.Services {
		if c := of(all, s); c == nil || c.Image != image(s) {
			return false
		}
	}
	return true
}

func of(all []container, s service) *container {
	for i := range all {
		if all[i].service() == s.Name {
			return &all[i]
		}
	}
	return nil
}

func (e *engine) warn(format string, args ...any) {
	e.res.Warnings = append(e.res.Warnings, fmt.Sprintf(format, args...))
}

func (e *engine) path(name string) string {
	return filepath.Join(e.dir, ".update", e.rec.ID, name)
}

func (e *engine) helperName() string { return "homebutler-update-" + e.app }

// pending reports whether some of the snapshot is still to be put in place, which
// only means something once the update has got as far as the new version.
func (e *engine) pending() bool {
	for _, u := range e.rec.Units {
		if exists(filepath.Join(e.path(snapshotDir), u)) {
			return true
		}
	}
	return false
}

// lost names a folder that is neither in the snapshot nor was put back from it.
// Somebody removed the copy.
func (e *engine) lost() string {
	for _, u := range e.rec.Units {
		if !exists(filepath.Join(e.path(snapshotDir), u)) && !exists(filepath.Join(e.path(failedDir), u)) {
			return filepath.Join(e.dir, u)
		}
	}
	return ""
}

func (e *engine) rollbackTag(s service) string {
	return install.RollbackImages(e.app) + ":" + e.rec.ID + "-" + s.Name
}

// tagOld makes the names in the compose file mean the old images again.
func (e *engine) tagOld() error {
	for _, s := range e.rec.Services {
		if _, err := e.docker(context.Background(), quick, "tag", e.rollbackTag(s), s.Image); err != nil {
			return err
		}
	}
	return nil
}

// putTagsBack makes the names in the compose file mean what they did before the
// pull, so that the next `docker compose up` does not turn into the update this
// one was not.
func (e *engine) putTagsBack() {
	ctx := context.Background()
	for _, s := range e.rec.Services {
		if now, err := e.imageID(ctx, s.Image); s.Tagged == "" || err == nil && now == s.Tagged {
			continue
		}
		if _, err := e.docker(ctx, quick, "tag", s.Tagged, s.Image); err != nil {
			e.warn("%s now names the new image on this machine, so the next docker compose up starts that: %v", s.Image, err)
		}
	}
}

// logName is the file with the last the new version printed.
const logName = "failed.log"

// keepLog saves it, since the container it is in is about to go. The file is
// readable by its owner only: some apps print a password they made up.
func (e *engine) keepLog(ctx context.Context, all []container) {
	var b strings.Builder
	for _, c := range all {
		if c.Image == e.oldImageOf(c) {
			continue
		}
		out, err := runLogs(ctx, c.ID)
		if err == nil {
			fmt.Fprintf(&b, "%s:\n%s\n", c.Name, printable(out))
		}
	}
	if b.Len() == 0 {
		return
	}
	if os.WriteFile(e.path(logName), []byte(b.String()), 0o600) != nil {
		_ = os.Remove(e.path(logName)) // a full disk leaves an empty one
		return
	}
	_ = giveTo(e.path(logName), e.dir)
}

func (e *engine) oldImageOf(c container) string {
	for _, s := range e.rec.Services {
		if s.Name == c.service() {
			return s.OldImage
		}
	}
	return ""
}
