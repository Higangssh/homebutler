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
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/registry"
)

// Status is how an update ended.
type Status string

const (
	Available      Status = "available"       // the registry has another image; only a dry run says so
	Unchanged      Status = "unchanged"       // the app runs what its tag names
	Updated        Status = "updated"         // the new version runs, and answered for a while
	Refused        Status = "refused"         // homebutler will not begin, or will not undo a cut-off one unasked; nothing was changed
	NotUpdated     Status = "not_updated"     // it was given up before the new version started; Running says whether the old one runs
	RolledBack     Status = "rolled_back"     // it was undone; the old image and data are back, and work
	RollbackFailed Status = "rollback_failed" // the old version could not be brought back to where it works
)

// Statuses is the whole vocabulary.
func Statuses() []Status {
	return []Status{Available, Unchanged, Updated, Refused, NotUpdated, RolledBack, RollbackFailed}
}

// Good says whether an update ended with nothing left to see to.
func (s Status) Good() bool { return s == Available || s == Unchanged || s == Updated }

// Version says which of the two versions the app's containers run.
type Version string

const (
	Old  Version = "old"
	New  Version = "new"
	None Version = "none"    // it is down
	Else Version = "unknown" // docker did not say, or it is part one and part the other
)

// Versions is the whole vocabulary.
func Versions() []Version { return []Version{Old, New, None, Else} }

// Options is what an update can be asked for.
type Options struct {
	// DryRun says what an update would do. It asks the registry which image the
	// tag names, pulls nothing and changes nothing.
	DryRun bool
	// Wait is how long the new version may take to answer, for an app with a
	// large database to migrate. Zero is the limit of its health check.
	Wait time.Duration
	// Undo puts the old version and its data back after an update that was cut
	// off, whatever the new version does now. Without it one that was started is
	// not undone: it may have been in use since.
	Undo bool
	// Revert names an update that worked, to go back from. AskRevert, or another
	// name than that of the last one, says what that would do and changes nothing.
	Revert string
	// Retry updates to the version the owner went back from, too.
	Retry bool
	// Step is told each state once it is on disk and before the step is taken.
	Step func(State)
	// Begin is called once, before the first thing that changes anything. It is
	// not for a dry run, a refusal or an app another job has.
	Begin func()
}

// Result is how an update went.
type Result struct {
	App    string `json:"app"`
	Status Status `json:"status"`
	// Reason is why, for every status but available, unchanged and updated, and
	// Next what to do about it.
	Reason   string  `json:"reason,omitempty"`
	Next     string  `json:"next,omitempty"`
	Services []Image `json:"services"`
	// Running is which version the containers run now, and Answers whether the
	// app passed its health check when it was last asked, or nil when it was not.
	// Passing means that it answers, not that everything in it works.
	Running Version `json:"running"`
	Answers *bool   `json:"answers,omitempty"`
	// DownSeconds is how long the app was away: from when it was told to stop to
	// when it was first seen to work again. What a new version did before it was
	// given up counts as away. It is left out when the app was not stopped, does
	// not work, or was stopped by an update that was cut off.
	DownSeconds int `json:"down_seconds,omitempty"`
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
	// image stay until the next update that pulls something. docker image prune -a
	// takes the image, and it is then pulled again by its digest.
	Snapshot      string `json:"snapshot,omitempty"`
	SnapshotBytes int64  `json:"snapshot_bytes,omitempty"`
	// EarlierKept are the folders earlier failed updates kept.
	EarlierKept []string `json:"earlier_kept,omitempty"`
	// Recovered says what became of an earlier update that was cut off. The run
	// that says so begins no new one.
	Recovered   string `json:"recovered,omitempty"`
	Interrupted bool   `json:"interrupted,omitempty"`
	// Reverted says that the update that was undone had worked, and that the owner
	// asked to go back.
	Reverted bool     `json:"reverted,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

// Image is one service's image before and after: the digest a registry knows it
// under, and the version it calls itself. What is not known is left out.
type Image struct {
	Service       string `json:"service"`
	Image         string `json:"image"`
	Before        string `json:"before,omitempty"`
	BeforeVersion string `json:"before_version,omitempty"`
	After         string `json:"after,omitempty"`
	AfterVersion  string `json:"after_version,omitempty"`
}

// What an update can be given up for without the new version being at fault.
var (
	errInterrupted = errors.New("it was interrupted")
	errNotStarted  = errors.New("the new version could not be started")
)

// pastCause is why an update was given up, as the note remembers it.
type pastCause struct {
	msg  string
	kind error // one of the above, or nil
}

func (p *pastCause) Error() string { return p.msg }
func (p *pastCause) Unwrap() error { return p.kind }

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
	worksSince  time.Time // when the last check that passed first saw it work
	recovering  bool
	begun       bool
	told        func() // ends what tell began
	res         Result
}

// tellAll is deliberate.Tell. A variable for tests.
var tellAll = deliberate.Tell

// tell lets the watchers of every user know, until the end of the run, that the
// app is being updated. Without it only those of this user do.
func (e *engine) tell(ctx context.Context) {
	names := make([]string, 0, len(e.rec.Services))
	for _, s := range e.rec.Services {
		names = append(names, s.Container)
	}
	if over, err := tellAll(ctx, "update", names); err == nil {
		e.told = over
	}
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
	defer func() {
		if e.told != nil {
			e.told()
		}
	}()
	e.run(ctx)
	e.describe()
	return e.res
}

func (e *engine) refuse(err error) {
	e.res.Status, e.res.Reason = Refused, err.Error()
	e.res.Next = nextOf(err, "Run "+e.again()+" once that is seen to")
	e.res.Interrupted = errors.Is(err, errInterrupted)
}

func (e *engine) begin() {
	if !e.begun && e.opts.Begin != nil {
		e.opts.Begin()
	}
	e.begun = true
}

func (e *engine) run(ctx context.Context) {
	last, err := e.readRecord()
	if err != nil {
		e.refuse(err)
		return
	}
	if e.opts.Revert != "" {
		e.revert(ctx, last)
		return
	}
	if last.State != "" && (!last.Finished || last.State == string(RollbackFailed)) {
		if e.opts.DryRun {
			e.refuse(advise(fmt.Errorf("the update of %s did not end (%s)", last.StartedAt.Format(time.DateTime), last.State),
				"Run %s: it sees to that one, and begins no new one", e.again()))
			return
		}
		e.begin()
		e.rec, e.recovering = last, true
		e.recover(ctx)
		return
	}
	if e.opts.Undo {
		e.refuse(advise(fmt.Errorf("no update of %s was cut off, so there is none to undo", e.app),
			"To go back after an update that worked, run %s --revert", e.again()))
		return
	}
	// They are there until this one makes its own.
	e.rec = record{SnapshotBytes: last.SnapshotBytes, LastGood: last.good(), Rejected: last.Rejected}
	if err := e.plan(ctx); err != nil {
		if ctx.Err() != nil {
			err = advise(errInterrupted, "Run %s when you want to try it again", e.again())
		}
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
	e.begin()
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
		return false, advise(fmt.Errorf("the new image could not be pulled: %w", err), "See that %s works, then run %s", e.composeCommand("pull"), e.again())
	}
	for i := range e.rec.Services {
		s := &e.rec.Services[i]
		if s.NewImage, err = e.imageID(ctx, s.Image); err != nil {
			return false, err
		}
		s.NewDigest, s.NewVersion = e.digest(s.NewImage, s.Image), e.version(ctx, s.NewImage)
		changed = changed || s.NewImage != s.OldImage
	}
	if !changed {
		return false, nil
	}
	if err := e.refuseRejected(); err != nil {
		return false, err
	}

	e.tell(ctx)
	// Both can have changed while the image was pulled.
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
	e.rec.SnapshotBytes, e.rec.LastGood = 0, nil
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
	e.rec.StoppedAt = time.Now()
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
	// Again, since the pull can have taken long enough for one to come.
	if err := e.unshared(bg, e.rec.StoppedAt); err != nil {
		return err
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
	if err := e.unshared(bg, e.rec.StoppedAt); err != nil {
		return err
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
	e.rec.Switched = true
	if err := e.save(Switching); err != nil {
		e.startOld(err)
		return
	}
	if ctx.Err() != nil {
		e.startOld(errInterrupted)
		return
	}
	if err := e.up(bg, nil, "--force-recreate"); err != nil {
		e.rollBack(fmt.Errorf("%w: %w", errNotStarted, err))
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
	e.rec.Switched = false
	e.rec.because(cause)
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
	what := "The old version could not be started again"
	if err == nil {
		what = "The old version was started again and does not work"
		err = e.check(ctx, e.limit(false), steadyOld, oldImage)
	}
	if err != nil {
		e.finish(RollbackFailed, advise(fmt.Errorf("%w. %s: %w. Its data was not touched", cause, what, err),
			"See to that, then run %s: it starts the old version again. %s shows what it says", e.again(), e.composeCommand("logs --tail 50")))
		return
	}
	e.finish(NotUpdated, cause)
}

// rollBack takes the new version away and puts the old one back on the data it
// had. A signal does not stop it.
func (e *engine) rollBack(cause error) {
	ctx := context.Background()
	// It is there when this run finishes what another began. An app that worked
	// is in use until it is stopped.
	if e.rec.FailedAt.IsZero() && !e.rec.Reverted {
		e.rec.FailedAt = time.Now()
	}
	e.rec.because(cause)
	e.rec.SnapshotBytes = 0
	fail := func(what string, err error) {
		e.finish(RollbackFailed, advise(fmt.Errorf("%w. %s: %w", cause, what, err), "%s",
			nextOf(err, fmt.Sprintf("See to that, then run %s: it goes on with the rollback", e.again()))))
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
	if e.rec.FailedAt.IsZero() {
		e.rec.FailedAt = time.Now()
	}
	if err := e.save(RollingBack); err != nil {
		fail("The new version was stopped, and nothing was put back yet", err)
		return
	}
	if lost := e.lost(); lost != "" {
		err := fmt.Errorf("the copy of %s from before the update is gone, and the old version may not read what is there now", lost)
		how := "Restore a backup with homebutler restore, then start"
		if tagErr := e.tagOld(); tagErr == nil {
			how += " the old version"
		} else {
			how += " the app"
		}
		fail("The new version was stopped and nothing was put back", advise(err, "%s with %s", how, e.composeCommand("up -d")))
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
		fail("Its data is back, but the old image is not", advise(err,
			"Run %s once the registry can be reached. Do not start the app with docker compose before that: its image name still means the new version", e.again()))
		return
	}
	if err := e.up(ctx, all); err != nil {
		fail("Its data and the old image are back, but the old version could not be started", err)
		return
	}
	if err := e.check(ctx, e.limit(false), steadyOld, oldImage); err != nil {
		fail("The old image and data are back, and do not work either", err)
		return
	}
	e.finish(RolledBack, cause)
}

// recover sees to an update that was cut off, and to nothing else: whoever runs
// it to get the app back did not ask for a new update.
func (e *engine) recover(ctx context.Context) {
	bg := context.WithoutCancel(ctx)
	was := e.rec
	var cause error = &pastCause{fmt.Sprintf("the update of %s was cut off (%s)", was.StartedAt.Format(time.DateTime), was.State), errInterrupted}
	if was.Reason != "" {
		cause = was.cause()
	}
	say := func(what string) {
		what = " " + what
		if was.Reverted {
			e.res.Recovered = fmt.Sprintf("Going back from the update of %s had not ended (%s).%s", was.StartedAt.Format(time.DateTime), was.State, what)
			return
		}
		e.res.Recovered = fmt.Sprintf("The update of %s had not ended (%s).%s", was.StartedAt.Format(time.DateTime), was.State, what)
	}
	// It ends by itself when the update that started it is gone, but not at once.
	_, _ = e.docker(bg, quick, "rm", "-f", e.helperName())
	all, err := e.containers(bg)
	if err != nil {
		e.finishLater(advise(fmt.Errorf("%w, and docker does not say how the app is: %w", cause, err), "See that docker ps works for this user, then run %s", e.again()))
		return
	}
	e.found = all
	up := len(all) > 0
	for _, s := range e.rec.Services {
		c := of(all, s)
		up = up && c != nil && c.running()
	}
	if was.state() != Prepared {
		e.tell(bg)
	}

	switch was.state() {
	case Prepared:
		e.putTagsBack()
		e.finish(NotUpdated, cause)
		say("The app had not been touched.")
		return
	case Stopping, Snapshotting:
		e.startOld(cause)
		if e.res.Status == NotUpdated {
			say("The app was stopped for it and was started again, on its own data.")
		} else {
			say("The app was stopped for it and could not be started again. Its data was not touched.")
		}
		return
	case Switching, Checking:
		if e.opts.Undo {
			e.rollBack(cause)
			say("It was undone.")
			return
		}
		if !up && e.untried(all) {
			if e.replace(ctx); e.res.Status == Updated {
				say("It was finished.")
			} else {
				say("It was undone.")
			}
			return
		}
		say(e.takeUp(ctx, all, up, cause))
		return
	case Reverting:
		if (e.opts.Undo || e.opts.Revert != "") && e.lost() == "" {
			e.rollBack(cause)
			say("It was finished.")
			return
		}
		say(e.putOff(ctx, all, up, cause))
		if e.res.Status == Updated && (e.opts.Undo || e.opts.Revert != "") {
			// It was asked for, and did not happen.
			e.res.Recovered = ""
			e.refuse(advise(errors.New("the copy of the data from before the update is gone, so there is nothing to put back"), "Nothing is left to do: %s stays as it is", e.app))
		}
		return
	case RollingBack:
		e.rollBack(cause)
		say("The rollback was finished.")
		return
	}
	// A rollback that failed. Somebody may have seen to the app since.
	if up && !e.pending() && e.check(ctx, nowLimit, steadyOld, nil) == nil {
		status := RolledBack
		if e.lost() != "" || !e.runs(all, oldImage) {
			status = NotUpdated // it was put right by other means
		}
		e.finish(status, cause)
		say("The app works now.")
		return
	}
	if !was.Switched {
		e.startOld(cause)
		say("The old version was started again, on its own data.")
		return
	}
	e.rollBack(cause)
	say("The rollback was tried again.")
}

// untried reports whether an update was cut off before the new version ever ran,
// and the app was not in use since: the old version did not run again either, so
// the snapshot is still what the data is.
func (e *engine) untried(all []container) bool {
	for _, c := range all {
		if c.State.StartedAt.IsZero() {
			continue
		}
		if !slices.ContainsFunc(e.rec.Services, func(s service) bool {
			return s.Name == c.service() && s.OldImage == c.Image && s.Run.Equal(c.State.StartedAt)
		}) {
			return false
		}
	}
	return e.rec.state() == Switching && len(all) > 0
}

// takeUp goes on with an update whose new version was started. It may have been
// in use ever since, for all homebutler knows, so it is finished when it works
// and otherwise left as it is: undoing it takes what was written since out of the
// live data, and that is for a person to say.
func (e *engine) takeUp(ctx context.Context, all []container, up bool, cause error) (outcome string) {
	bg := context.WithoutCancel(ctx)
	then := "See to that, then run " + e.again()
	if !up {
		err := e.up(bg, all)
		if err == nil {
			all, err = e.containers(bg)
		}
		if err != nil {
			return e.leave(fmt.Errorf("%w: %w", errNotStarted, err), then)
		}
	}
	reverting := e.rec.state() == Reverting
	if !reverting && e.runs(all, oldImage) && !e.runs(all, newImage) {
		// It may have been put back by hand, on data that the new version
		// changed. The snapshot goes only if it works on that.
		if err := e.check(bg, e.limit(false), steadyOld, oldImage); err != nil {
			return e.leave(fmt.Errorf("the old version runs on the data as it is now, and does not work: %w", err), then)
		}
		e.startOld(cause)
		return "The old version was running on the data."
	}
	var err error
	if !reverting {
		err = e.save(Checking)
	}
	if err == nil {
		err = e.check(ctx, e.limit(true), steadyNew, nil)
	}
	var late *lateError
	switch {
	case err == nil:
		if reverting {
			e.rec.Reverted, e.rec.Reason, e.rec.StoppedAt = false, "", time.Time{}
		}
		e.finish(Updated, nil)
		return "It was finished."
	case errors.Is(err, errInterrupted):
		return e.leave(fmt.Errorf("%w while homebutler looked at the new version", err), "Run "+e.again())
	case errors.As(err, &late):
		then += ", with --wait 15m if it only needs more time"
	}
	return e.leave(fmt.Errorf("the new version does not work: %w", err), then)
}

// leave ends this run with the app, its data and the note as they are.
func (e *engine) leave(why error, then string) (outcome string) {
	back := e.again() + " --undo"
	if e.rec.state() == Reverting {
		back = e.again() + " --revert " + e.rec.ID
	}
	e.refuse(advise(why, "%s. That looks at it again. To go back to the old version instead, run %s: the data from %s comes back, and what was written since is kept, but is not in the app any more",
		then, back, e.rec.SnapshotAt.Local().Format(time.DateTime)))
	for _, s := range e.rec.Services {
		deliberate.Release(s.Container)
	}
	return "Nothing was undone, since the app may have been in use."
}

// finishLater ends this run with the note left as it is.
func (e *engine) finishLater(err error) {
	e.res.Status, e.res.Reason, e.res.Next = RollbackFailed, err.Error(), nextOf(err, "Run "+e.again())
}

// nextAfter is what to do about an update that ended this way.
func (e *engine) nextAfter(s Status, cause error) string {
	switch {
	case cause == nil:
		return ""
	case s == RollbackFailed:
		return nextOf(cause, "See to that, then run "+e.again())
	case errors.Is(cause, errInterrupted):
		return "Run " + e.again() + " when you want to try it again"
	case s == RolledBack && e.rec.Reverted:
		return fmt.Sprintf("%s stays at this version until there is another release. To try the same one again, run %s --retry", e.again(), e.again())
	case s == RolledBack && !errors.Is(cause, errNotStarted):
		next := "Wait for another release, since " + e.again() + " would try this one again"
		if exists(e.path(logName)) {
			next += ". What the new version said is in " + e.path(logName)
		}
		var late *lateError
		if errors.As(cause, &late) {
			next += ". If it only needed more time, give it some: " + e.again() + " --wait 15m"
		}
		return next
	}
	return nextOf(cause, "See to that, then run "+e.again())
}

// finish writes down how it ended and what is left to know about it.
func (e *engine) finish(s Status, cause error) {
	e.res.Status, e.res.Reason, e.res.Next = s, "", e.nextAfter(s, cause)
	e.res.Reverted = s == RolledBack && e.rec.Reverted
	if s == Updated {
		e.rec.Rejected = nil
	}
	if s != RollbackFailed && !e.recovering && !e.rec.StoppedAt.IsZero() && e.worksSince.After(e.rec.StoppedAt) {
		e.res.DownSeconds = int(e.worksSince.Sub(e.rec.StoppedAt).Seconds() + 1)
	}
	if cause != nil {
		e.res.Reason = cause.Error()
		e.res.Interrupted = errors.Is(cause, errInterrupted)
		e.rec.because(cause)
	}
	// What a rollback left undone keeps every other job off the app: data that is
	// not back, or an image name that would start the new version on data that is.
	// An app whose copy was lost is let go, since it takes a restore to mend it.
	e.rec.Finished = s != RollbackFailed || !e.rec.Switched || !e.pending() && (e.lost() != "" || e.namesOld())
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
		if e.lost() == "" {
			e.res.Snapshot, e.res.SnapshotBytes = e.path(snapshotDir), e.rec.SnapshotBytes
		}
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
		e.res.Services = append(e.res.Services, Image{
			Service: s.Name, Image: s.Image, Before: before, BeforeVersion: s.OldVersion, After: after, AfterVersion: s.NewVersion,
		})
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
	case e.runs(all, oldImage) && e.res.Status != Unchanged:
		e.res.Running = Old
	case e.runs(all, newImage), e.res.Status == Unchanged:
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

func (e *engine) helperName() string { return install.UpdateHelper(e.app) }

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
	ctx := context.Background()
	for _, s := range e.rec.Services {
		if _, err := e.docker(ctx, quick, "tag", e.rollbackTag(s), s.Image); err == nil {
			continue
		}
		// docker image prune -a took it, or somebody did.
		if err := e.pullOld(ctx, s); err != nil {
			return fmt.Errorf("%s is not on this machine any more: %w", e.rollbackTag(s), err)
		}
		if _, err := e.docker(ctx, quick, "tag", e.rollbackTag(s), s.Image); err != nil {
			return err
		}
	}
	return nil
}

// pullOld gets an old image back from its registry, which has it under the digest
// for as long as it keeps it, whatever the tag has moved to.
func (e *engine) pullOld(ctx context.Context, s service) error {
	ref, err := registry.ParseReference(s.Image)
	if err != nil {
		return err
	}
	if s.OldDigest == "" {
		return errors.New("its digest is not known, so it cannot be pulled again")
	}
	name := ref.Name() + "@" + s.OldDigest
	if _, err := e.docker(ctx, long, "pull", "--quiet", name); err != nil {
		return err
	}
	id, err := e.imageID(ctx, name)
	if err != nil {
		return err
	}
	if id != s.OldImage {
		return fmt.Errorf("%s is another image than the one the app ran", name)
	}
	_, err = e.docker(ctx, quick, "tag", id, e.rollbackTag(s))
	return err
}

// namesOld reports whether starting the compose file starts the old images.
func (e *engine) namesOld() bool {
	for _, s := range e.rec.Services {
		if id, err := e.imageID(context.Background(), s.Image); err != nil || id != s.OldImage {
			return false
		}
	}
	return true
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
	if e.writeNew(e.path(logName), []byte(b.String())) != nil {
		_ = os.Remove(e.path(logName)) // a full disk leaves an empty one
	}
}

func (e *engine) oldImageOf(c container) string {
	for _, s := range e.rec.Services {
		if s.Name == c.service() {
			return s.OldImage
		}
	}
	return ""
}
