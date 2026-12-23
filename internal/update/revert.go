package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
)

// Going back after an update that worked. The app has been in use since, so what
// was written in that time leaves the live data. That is for a person to decide,
// and they say which update they mean: the command without a name changes
// nothing and tells them what it would do.

// AskRevert is Options.Revert for one that only wants to know.
const AskRevert = "?"

// errReverted is why an update was undone that nothing was wrong with, as far as
// homebutler could see.
const errReverted = "you went back from it"

// IsUpdateID reports whether s has the form of an update's name.
func IsUpdateID(s string) bool { return idForm.MatchString(s) }

// rejected is an image the owner went back from. An update does not bring it
// again unasked.
type rejected struct {
	Service string    `json:"service"`
	Image   string    `json:"image"`
	Digest  string    `json:"digest,omitempty"`
	At      time.Time `json:"at"`
}

// good is the last update that worked and whose snapshot is there, unless
// somebody removed it. A run with nothing to do writes a note of its own, which
// carries it on.
func (r record) good() *record {
	if r.state() == State(Updated) {
		r.LastGood = nil
		return &r
	}
	return r.LastGood
}

// wentBackFrom says when the owner went back from the images an update would
// bring now, or nothing when any of them is another one.
func (r record) wentBackFrom() (at time.Time) {
	for _, s := range r.Services {
		if s.NewImage != "" && s.NewImage == s.OldImage || s.NewDigest != "" && s.NewDigest == s.OldDigest {
			continue
		}
		i := slices.IndexFunc(r.Rejected, func(no rejected) bool {
			return no.Service == s.Name && (no.Image == s.NewImage || no.Digest != "" && no.Digest == s.NewDigest)
		})
		if i < 0 {
			return time.Time{}
		}
		at = r.Rejected[i].At
	}
	return at
}

// refuseRejected is the reason not to bring back what the owner went back from.
func (e *engine) refuseRejected() error {
	at := e.rec.wentBackFrom()
	if e.opts.Retry || at.IsZero() {
		return nil
	}
	return advise(fmt.Errorf("the newest version is the one you went back from on %s", at.Local().Format(time.DateTime)),
		"Wait for another release. To try this one again, run %s --retry", e.again())
}

func (e *engine) revert(ctx context.Context, last record) {
	back := e.again() + " --revert"
	byHand := "To go back by hand, see https://docs.homebutler.dev/apps/install-apps#go-back-by-hand"
	open := last.State != "" && (!last.Finished || last.State == string(RollbackFailed))
	if open && last.Reverted && last.ID == e.opts.Revert {
		// Asked again for what was cut off.
		e.begin()
		e.rec, e.recovering = last, true
		e.recover(ctx)
		return
	}
	if open {
		e.refuse(advise(fmt.Errorf("the update of %s did not end (%s)", last.StartedAt.Local().Format(time.DateTime), last.State),
			"Run %s first: it sees to that one", e.again()))
		return
	}
	good := last.good()
	if good == nil && last.Reverted {
		e.rec = last
		next := "Nothing is left to do"
		if exists(e.path(failedDir)) {
			next += ". What it wrote after the update is in " + e.path(failedDir)
		}
		e.refuse(advise(fmt.Errorf("%s went back from that update already, on %s", e.app, last.At.Local().Format(time.DateTime)),
			"%s", next))
		return
	}
	if good == nil {
		e.refuse(advise(fmt.Errorf("homebutler has no note of an update of %s that it could undo", e.app), "%s", byHand))
		return
	}
	e.rec = *good
	if err := e.canRevert(ctx); err != nil {
		if ctx.Err() != nil {
			err = errInterrupted
		}
		e.refuse(advise(err, "%s", nextOf(err, byHand)))
		return
	}
	if e.opts.Revert != e.rec.ID {
		since := e.rec.SnapshotAt.Local().Format(time.DateTime)
		why := fmt.Errorf("going back puts the data from %s in place again, so what %s wrote since is not in the app any more. It is kept in a folder", since, e.app)
		if e.opts.Revert != AskRevert {
			why = fmt.Errorf("the update that can be undone is %s, not %s. %w", e.rec.ID, e.opts.Revert, why)
		}
		e.refuse(advise(why, "To go back, run %s %s", back, e.rec.ID))
		return
	}

	e.begin()
	for _, s := range e.rec.Services {
		if id, err := e.imageID(ctx, e.rollbackTag(s)); err == nil && id == s.OldImage {
			continue
		}
		if err := e.pullOld(ctx, s); err != nil {
			if ctx.Err() != nil {
				err = errInterrupted
			}
			e.refuse(advise(fmt.Errorf("the old image of %s is not on this machine any more and could not be pulled: %w", s.Name, err),
				"See to that, then run %s %s", back, e.rec.ID))
			return
		}
	}
	e.tell(ctx)
	if ctx.Err() != nil {
		e.refuse(advise(errInterrupted, "Run %s %s when you want to go back", back, e.rec.ID))
		return
	}

	// Once the app is stopped it is a rollback like any other. One that was cut
	// off before that is not gone on with unasked: see putOff.
	now := time.Now()
	e.rec.Finished, e.rec.Reverted, e.rec.StoppedAt = false, true, now
	for _, s := range e.rec.Services {
		if s.NewImage != s.OldImage {
			e.rec.Rejected = append(e.rec.Rejected, rejected{s.Name, s.NewImage, s.NewDigest, now})
		}
		// Somebody may have pulled another one since.
		if c := of(e.found, s); c != nil && c.Image != s.NewImage && c.Image != s.OldImage {
			e.rec.Rejected = append(e.rec.Rejected, rejected{s.Name, c.Image, e.digest(c.Image, s.Image), now})
		}
	}
	cause := errors.New(errReverted)
	e.rec.because(cause)
	if err := e.save(Reverting); err != nil {
		e.refuse(advise(err, "See to that, then run %s %s", back, e.rec.ID))
		return
	}
	for _, c := range e.found {
		deliberate.Hold(c.Name, "update", c.State.StartedAt)
	}
	e.rollBack(cause)
}

// putOff is what a run does about going back that was cut off before the note
// says that the app was stopped. It may have been in use ever since, and nobody
// said that what was written in that time may go, so it stays with the new
// version, which is started if it is down.
func (e *engine) putOff(ctx context.Context, all []container, up bool, cause error) (outcome string) {
	outcome = e.takeUp(ctx, all, up, cause)
	if e.res.Status != Updated {
		return outcome
	}
	if e.lost() != "" {
		return "Nothing was put back: the copy of the data from before the update is gone, and the app stays as it is."
	}
	if now, err := e.containers(context.WithoutCancel(ctx)); err == nil && e.runs(now, oldImage) {
		return "Nothing was put back. The old version was started by other means, on the data as it is now. The data from before the update is still in " + e.path(snapshotDir)
	}
	return fmt.Sprintf("Nothing was put back, since the app may have been in use. To go back, run %s --revert %s", e.again(), e.rec.ID)
}

// canRevert returns why the app cannot go back from e.rec, having changed
// nothing.
func (e *engine) canRevert(ctx context.Context) error {
	if err := e.plainFolders(e.rec.ID); err != nil {
		return err
	}
	var live []string
	for _, u := range e.rec.Units {
		if !exists(filepath.Join(e.path(snapshotDir), u)) {
			return fmt.Errorf("the copy of %s from before the update is gone", filepath.Join(e.dir, u))
		}
		if exists(filepath.Join(e.dir, u)) {
			live = append(live, u)
		}
	}
	var err error
	if e.found, err = e.containers(ctx); err != nil {
		return advise(fmt.Errorf("its containers cannot be listed: %w", err), "See that docker ps works for this user, then try again")
	}
	if len(e.found) > 0 && e.runs(e.found, oldImage) {
		return fmt.Errorf("%s already runs the version from before the update", e.app)
	}
	if err := e.sameApp(ctx); err != nil {
		return err
	}
	if err := e.unshared(ctx, time.Time{}); err != nil {
		return err
	}
	if len(live) > 0 {
		if _, err := e.files(ctx, opMeasure, "", live); err != nil {
			return advise(fmt.Errorf("its data cannot be moved: %w", err), "Change that, then try again")
		}
	}
	return nil
}

// sameApp refuses a compose file that names other images or other data than at
// the update. The old version would start on something it never had.
func (e *engine) sameApp(ctx context.Context) error {
	out, err := e.compose(ctx, quick, "config", "--format", "json")
	var p project
	if err == nil {
		err = json.Unmarshal([]byte(out), &p)
	}
	if err != nil {
		return advise(fmt.Errorf("its docker-compose.yml cannot be read: %w", err), "See what is wrong with %s, then try again", e.composeCommand("config"))
	}
	changed := len(p.Services) != len(e.rec.Services)
	var mounts []mount
	var missing []string
	for _, s := range e.rec.Services {
		now, ok := p.Services[s.Name]
		changed = changed || !ok || now.Image != s.Image
		for _, v := range now.Volumes {
			// Data that is gone is a reason to go back, and no other data.
			source := hostPath(v.Source)
			rel, err := filepath.Rel(e.dir, withoutLinks(source))
			if v.Type == "bind" && !v.ReadOnly && err == nil && filepath.IsLocal(rel) && !exists(source) {
				unit, _, _ := strings.Cut(rel, "/")
				missing = append(missing, unit)
				continue
			}
			mounts = append(mounts, mount{Type: v.Type, Name: v.Source, Source: v.Source, Destination: v.Target, RW: !v.ReadOnly})
		}
	}
	units, err := e.unitsOf(mounts)
	if err != nil {
		return errors.New(err.Error()) // its advice is for an update
	}
	units = append(units, missing...)
	slices.Sort(units)
	units = slices.Compact(units)
	if changed || !slices.Equal(units, e.rec.Units) {
		return errors.New("docker-compose.yml names other images or other data than it did at the update")
	}
	return nil
}

// withoutLinks resolves the links in as much of a path as is there.
func withoutLinks(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	dir := filepath.Dir(path)
	if dir == path {
		return path
	}
	return filepath.Join(withoutLinks(dir), filepath.Base(path))
}
