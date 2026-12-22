package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/util"
)

// restorer is one restore, from the manifest to the containers running again.
//
// The order is what makes it safe to stop at any point. Every payload is
// unpacked beside its target and checked while the apps still run. Then the
// containers using the data are stopped, and only then does anything move, by
// renames that can be taken back. What was there before is kept.
type restorer struct {
	*job
	archive string
	opts    RestoreOptions
	volDir  string
	result  RestoreResult

	targets []restoreTarget
	stopped []dataUser // by this run, to be started again however it ends
	// inherited were stopped by a restore that was killed. They start again
	// when this one succeeds; until then their data may be half replaced.
	inherited []dataUser

	// watched is whether Docker can say which containers use the data, and
	// runs what each of them last ran, taken when all of them were stopped.
	watched bool
	runs    map[string]dataUser
	// unsettled is set when a container that started during the swap could
	// not be stopped again.
	unsettled string
}

// plan turns the manifest into targets, asking refuseMount about each mount.
func (r *restorer) plan(m Manifest) {
	r.result.Archive = r.archive
	var binds []*bindTarget
	for _, svc := range m.Services {
		if r.opts.Service != "" && svc.Name != r.opts.Service {
			continue
		}
		r.result.Services = append(r.result.Services, svc.Name)

		for _, mount := range svc.Mounts {
			// A mount with no payload is only refused in appearance: there is
			// nothing to write either way. It still counts in Volumes, which
			// keeps its meaning.
			if !mountHasPayload(mount, r.volDir) {
				r.result.Volumes++
				if mount.Excluded {
					r.warn("%s was left out of the backup with --exclude, so it was not restored (service %s)", mountTarget(mount), svc.Name)
				}
				continue
			}
			c := claim{svc.Name, mount.Type, mountTarget(mount)}
			cleared, reason := refuseMount(mount, r.opts)
			if reason != "" {
				r.result.Refused = append(r.result.Refused, RefusedMount{Service: c.service, Type: c.typ, Target: c.target, Reason: reason})
				continue
			}
			payload := mountArchivePath(mount.Name, r.volDir)
			if cleared.Type == "volume" {
				r.addVolume(cleared.Name, payload, c)
			} else {
				binds = r.addBind(binds, cleared.Source, payload, c)
			}
		}
	}
	for _, b := range nestBinds(binds) {
		r.targets = append(r.targets, b)
	}
}

func (r *restorer) warn(format string, args ...any) {
	r.result.Warnings = append(r.result.Warnings, fmt.Sprintf(format, args...))
}

// addVolume and addBind take two services that share one mount as one target:
// it is unpacked once, and restored for both.
func (r *restorer) addVolume(name, payload string, c claim) {
	for _, t := range r.targets {
		if v, ok := t.(*volumeTarget); ok && v.volume == name {
			v.restored = append(v.restored, c)
			return
		}
	}
	r.targets = append(r.targets, &volumeTarget{volume: name, payload: payload, noKeep: r.opts.NoKeep, claimList: claimList{restored: []claim{c}}})
}

func (r *restorer) addBind(binds []*bindTarget, path, payload string, c claim) []*bindTarget {
	for _, b := range binds {
		if rel, same := pathInside(b.path, path); same && rel == "." {
			b.restored = append(b.restored, c)
			return binds
		}
	}
	return append(binds, &bindTarget{path: path, payload: payload, noKeep: r.opts.NoKeep, asRoot: r.needsRoot, claimList: claimList{restored: []claim{c}}})
}

// nestBinds folds targets that lie inside another one into it, so that what is
// left can be swapped one by one without one moving the ground under the next.
func nestBinds(binds []*bindTarget) []*bindTarget {
	sort.SliceStable(binds, func(a, b int) bool {
		return strings.Count(binds[a].path, string(filepath.Separator)) < strings.Count(binds[b].path, string(filepath.Separator))
	})
	var outer []*bindTarget
next:
	for _, b := range binds {
		for _, o := range outer {
			if rel, inside := pathInside(o.path, b.path); inside {
				for _, c := range b.restored {
					o.nested = append(o.nested, nestedPayload{rel: rel, payload: b.payload, claim: c})
				}
				continue next
			}
		}
		outer = append(outer, b)
	}
	return outer
}

// needsRoot words an error that more permission would solve, with the command
// that has it. sudo has another home directory, and there no record of the
// apps this user installed, so the folders those permitted are named.
func (r *restorer) needsRoot(op string, cause error) error {
	if cause != nil && !util.IsPermissionError(cause) {
		return fmt.Errorf("%s: %w", op, cause)
	}
	if os.Geteuid() <= 0 {
		return fmt.Errorf("%s: %w", op, cause)
	}
	if cause == nil {
		cause = os.ErrPermission
	}
	archive := r.archive
	if abs, err := filepath.Abs(archive); err == nil {
		archive = abs
	}
	hint := "sudo homebutler restore " + util.ShellQuote(archive)
	if r.opts.Service != "" {
		hint += " --service " + util.ShellQuote(r.opts.Service)
	}
	allow := append([]string(nil), r.opts.AllowBind...)
	for _, t := range r.targets {
		if b, ok := t.(*bindTarget); ok {
			if _, own := ownAppData(b.path, r.opts.AppData); own {
				allow = append(allow, b.path)
			}
		}
	}
	for _, path := range allow {
		hint += " --allow-bind " + util.ShellQuote(path)
	}
	if r.opts.NoKeep {
		hint += " --no-keep"
	}
	return util.NewHintError(op+"; nothing was changed", cause, hint)
}

// unchanged adds to an error that no data was touched, and says so in the
// words of an interruption when that is what it was.
func (j *job) unchanged(err error) error {
	var hint *util.HintError
	switch {
	case j.interrupted():
		return fmt.Errorf("%w: nothing was changed", ErrInterrupted)
	case errors.As(err, &hint):
		return err // says it itself; see needsRoot
	}
	return fmt.Errorf("%w; nothing was changed", err)
}

// replace does the work. When it returns an error, the targets are as they
// were and the containers are running again, unless the error names one that is
// not.
func (r *restorer) replace() error {
	if len(r.targets) == 0 {
		return nil
	}
	var err error
	if r.watched, err = r.reachDocker(); err != nil {
		return r.unchanged(err)
	}

	err = r.stageAll()
	if err == nil && r.watched {
		if err = r.stopUsers(); err == nil {
			_, err = r.ranAgain()
		}
	}
	if err == nil {
		err = r.each("save the old data of", restoreTarget.keep)
	}
	if err == nil && r.watched {
		// Something else may have started one meanwhile: a supervisor, a cron
		// job, a person.
		var back []dataUser
		if back, err = r.ranAgain(); err == nil && len(back) > 0 {
			err = fmt.Errorf("container %s started using the data again before it could be replaced; find what starts it, and keep that from doing so during the restore", back[0].Name)
		}
	}
	if err != nil {
		return r.giveUp(r.unchanged(err), nil)
	}
	return r.swapAll()
}

// reachDocker clears away what a killed run left and reports whether the
// containers on this machine can be seen. With no Docker here, or none
// running, a folder can still be restored: nothing in a container is using it.
func (r *restorer) reachDocker() (bool, error) {
	err := r.removeLeftoverHelpers()
	if err == nil {
		return true, nil
	}
	for _, t := range r.targets {
		if _, ok := t.(*volumeTarget); ok {
			return false, err
		}
	}
	if !dockerAbsent(err) {
		return false, fmt.Errorf("cannot tell which containers use the data: %w", err)
	}
	r.warn("Docker is not running here, so homebutler could not check whether a container uses the restored data. Restart any that does")
	return false, nil
}

// dockerAbsent tells a daemon that is not there from one that would not
// answer. Only the first means that no container is running.
func dockerAbsent(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "executable file not found") ||
		strings.Contains(msg, "is the docker daemon running") ||
		strings.Contains(msg, "no such file or directory") ||
		strings.Contains(msg, "connection refused")
}

// each runs one step for every target and stops at the first failure or
// signal.
func (r *restorer) each(doing string, step func(restoreTarget, *job) error) error {
	for _, t := range r.targets {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		if err := step(t, r.job); err != nil {
			var hint *util.HintError
			if errors.As(err, &hint) {
				return err
			}
			return fmt.Errorf("could not %s %s: %w", doing, t.name(), err)
		}
	}
	return r.ctx.Err()
}

func (r *restorer) places() []place {
	places := make([]place, len(r.targets))
	for i, t := range r.targets {
		places[i] = t.place()
	}
	return places
}

// stageAll gets everything ready while the apps still run. What would stop the
// swap later is asked first, since unpacking can take a long time.
func (r *restorer) stageAll() error {
	if r.watched {
		users, err := r.runningUsers(r.places())
		if err != nil {
			return err
		}
		for _, u := range users {
			if why := u.canStop(); why != "" {
				return errors.New(why)
			}
		}
	}
	if err := r.each("restore", restoreTarget.prepare); err != nil {
		return err
	}
	if err := r.each("unpack the archived data of", restoreTarget.stage); err != nil {
		return err
	}
	for _, t := range r.targets {
		// Docker Desktop shows a container every shared file as its own, so
		// the owner only matters where the daemon runs on this kernel.
		if b, ok := t.(*bindTarget); ok && b.lostOwner != 0 && runtime.GOOS == "linux" {
			r.warn("the archive has files of user %d in %s, and they now belong to you. If the app cannot use them, restore again with sudo", b.lostOwner, b.path)
		}
	}
	return nil
}

// stopUsers stops the containers that use the data, newest first. Compose
// starts a service after the ones it depends on, so that is dependents before
// what they depend on, and starting in the other order is the reverse.
func (r *restorer) stopUsers() error {
	users, err := r.runningUsers(r.places())
	if err != nil {
		return err
	}
	for _, u := range users {
		if why := u.canStop(); why != "" {
			return errors.New(why)
		}
	}
	users = startOrder(users)
	slices.Reverse(users)

	note := &journal{Archive: r.archive, At: time.Now().Format(time.RFC3339)}
	if err := r.takeOver(note); err != nil {
		return err
	}
	note.Stopped = append(note.Stopped, users...)
	writeJournal(r.folder, note)
	for _, u := range users {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		// Listed before it is stopped: a stop that reports a failure may
		// have stopped it all the same.
		r.stopped = append(r.stopped, u)
		if err := r.stopUser(u); err != nil {
			return fmt.Errorf("could not stop container %s, which %s: %w", u.Name, strings.TrimSuffix(u.why(), ","), err)
		}
		r.result.Stopped = append(r.result.Stopped, u.Name)
	}
	return nil
}

// ranAgain returns the containers that use the data and have run since it was
// last asked, or are up now. Looking only at what is up would miss a job that
// came and went while the data was being replaced.
func (r *restorer) ranAgain() ([]dataUser, error) {
	out, err := r.docker("ps", "--all", "-q", "--no-trunc")
	if err != nil {
		return nil, err
	}
	users, _, err := r.usersOf(strings.Fields(out), r.places())
	if err != nil {
		return nil, err
	}
	runs := map[string]dataUser{}
	var ran []dataUser
	for _, u := range users {
		if strings.HasPrefix(u.Name, r.helperPrefix()) {
			continue // one of ours that docker is still removing
		}
		runs[u.ID] = u
		if u.up() || (r.runs != nil && !u.run.Equal(r.runs[u.ID].run)) {
			ran = append(ran, u)
		}
	}
	r.runs = runs
	return ran, nil
}

// stopStrays stops what something else started since ranAgain was last asked,
// so that it is started again with the rest, on data that no longer moves. It
// returns every container that ran, and the first reason one is still up.
func (r *restorer) stopStrays() (ran []dataUser, err error) {
	if ran, err = r.ranAgain(); err != nil || len(ran) == 0 {
		return nil, err
	}
	out, err := r.docker("ps", "-q", "--no-trunc")
	if err != nil {
		return ran, err
	}
	all, err := r.inspectContainers(strings.Fields(out))
	if err != nil {
		return ran, err
	}
	up := slices.DeleteFunc(slices.Clone(ran), func(u dataUser) bool { return !u.up() })
	up = startOrder(withAttached(up, all))
	slices.Reverse(up)
	for _, u := range up {
		if why := u.canStop(); why != "" {
			if err == nil {
				err = errors.New(why)
			}
			continue
		}
		mine := func(s dataUser) bool { return s.ID == u.ID }
		if i := slices.IndexFunc(r.stopped, mine); i >= 0 {
			r.stopped[i] = u // the run that ends now is the new one
		} else if !slices.ContainsFunc(r.inherited, mine) {
			r.stopped = append(r.stopped, u)
			r.result.Stopped = append(r.result.Stopped, u.Name)
			note := readJournal(r.folder)
			if note == nil {
				note = &journal{Archive: r.archive, At: time.Now().Format(time.RFC3339)}
			}
			note.Stopped = append(note.Stopped, u)
			writeJournal(r.folder, note)
		}
		if serr := r.stopUser(u); serr != nil && err == nil {
			err = fmt.Errorf("container %s could not be stopped: %w", u.Name, serr)
		}
	}
	return ran, err
}

// takeOver reads the note a killed restore left and adds the containers it had
// stopped to the ones to start at the end, as far as their data is part of
// this restore. The others stay in the note: their data may be half replaced,
// and starting them on it is not this run's decision.
func (r *restorer) takeOver(note *journal) error {
	left := readJournal(r.folder)
	if left == nil {
		return nil
	}
	ids := make([]string, len(left.Stopped))
	for i, u := range left.Stopped {
		ids[i] = u.ID
	}
	exist, err := r.inspectContainers(ids)
	if err != nil {
		return err
	}
	using, all, err := r.usersOf(ids, r.places())
	if err != nil {
		return err
	}
	ours := map[string]bool{}
	for _, u := range withAttached(using, all) {
		ours[u.ID] = true
	}
	for _, u := range exist {
		if u.status != "exited" && u.status != "created" {
			continue
		}
		note.Stopped = append(note.Stopped, u)
		if ours[u.ID] {
			r.inherited = append(r.inherited, u)
			r.warn("container %s was left stopped by a restore that was cut off", u.Name)
		} else {
			r.warn("container %s was stopped by a restore of %s that was cut off, and is still stopped; run that restore again", u.Name, left.Archive)
		}
	}
	return nil
}

// swapAll replaces every target, or none: a failure takes back the ones
// already done.
func (r *restorer) swapAll() error {
	var err error
	done := 0
	for _, t := range r.targets {
		if err = r.ctx.Err(); err != nil {
			break
		}
		done++
		if err = t.swap(r.job); err != nil {
			err = fmt.Errorf("could not replace %s: %w", t.name(), err)
			break
		}
	}
	if r.watched {
		var settled bool
		if settled, err = r.settle(err); settled {
			return nil
		}
	} else if err == nil {
		return nil
	}

	var changed []string
	stuck := map[restoreTarget]bool{}
	for i := done - 1; i >= 0; i-- {
		t := r.targets[i]
		if uerr := t.undo(r.job); uerr != nil {
			stuck[t] = true
			changed = append(changed, fmt.Sprintf("%s (%v)%s", t.name(), uerr, oldDataAt(t)))
		}
	}
	if r.watched {
		// One that came up while things were put back may have the folder
		// that is about to be discarded.
		_, _ = r.stopStrays()
	}
	if len(changed) == 0 {
		return r.giveUp(r.unchanged(err), nil)
	}
	if r.interrupted() {
		err = ErrInterrupted
	}
	return r.giveUp(fmt.Errorf("%w. These mounts were already changed and could not be put back: %s", err, strings.Join(changed, "; ")), stuck)
}

// settle looks, once the swaps are over, for a container that something else
// started while they went on: a supervisor, a self-heal rule, cron. Docker
// resolves a folder when a container starts, so such a container goes on using
// the folder that was moved aside, and one that started on a half-swapped
// volume may have written into it. Neither can be seen from outside, so the
// swap is not reported as good: it is taken back.
//
// settled is whether the data stays as it is now, which is when nothing went
// wrong, or when a container is in the way of taking it back.
func (r *restorer) settle(swapErr error) (settled bool, err error) {
	ran, strayErr := r.stopStrays()
	switch {
	case swapErr != nil && len(ran) > 0:
		return false, fmt.Errorf("%w (container %s was started by something else meanwhile)", swapErr, ran[0].Name)
	case swapErr != nil:
		return false, swapErr
	case len(ran) == 0 && strayErr != nil:
		r.warn("homebutler could not check whether a container was started while the data was being replaced (%v). Restart any that uses it", strayErr)
		return true, nil
	case len(ran) == 0:
		return true, nil
	case strayErr != nil:
		r.unsettled = fmt.Sprintf("container %s was started by something else while the data was being replaced, and is still running: %v. It may be using the old data, or have written into the restored data. Stop it and run this restore again", ran[0].Name, strayErr)
		return true, nil
	}
	return false, fmt.Errorf("container %s was started by something else while its data was being replaced; find what starts it, and keep that from doing so during the restore", ran[0].Name)
}

// oldDataAt says where a target's old data is, for the errors that need it.
func oldDataAt(t restoreTarget) string {
	if v, ok := t.(*volumeTarget); ok && v.noKeep {
		return "; its old data is inside the volume, in " + v.dir + "/old"
	}
	for _, k := range t.kept() {
		if !k.earlier {
			return "; its old data is in " + k.path + k.volume
		}
	}
	return ""
}

// giveUp cleans up after a failure and starts the containers again. Targets in
// keep hold data nowhere else to be found and are left as they are.
func (r *restorer) giveUp(cause error, keep map[restoreTarget]bool) error {
	var also []string
	for _, t := range r.targets {
		if keep[t] {
			continue
		}
		if err := t.discard(r.job); err != nil {
			also = append(also, fmt.Sprintf("temporary data of %s could not be removed: %v", t.name(), err))
		}
	}
	also = append(also, r.startAgain()...)
	if len(also) == 0 {
		return cause
	}
	return &followedError{cause: cause, also: also}
}

// followedError is a failure with others that came of it. It does not unwrap to
// a hint, which would print the hint alone and drop the rest.
type followedError struct {
	cause error
	also  []string
}

func (e *followedError) Error() string {
	return e.cause.Error() + "\nAlso: " + strings.Join(e.also, "\nAlso: ")
}

func (e *followedError) Is(target error) bool { return errors.Is(e.cause, target) }

// startAgain starts what was stopped, in the order it was first started, and
// returns a sentence for each container that did not start.
func (r *restorer) startAgain() []string {
	r.stopped = startOrder(r.stopped)
	var failed []string
	started := map[string]bool{}
	for _, u := range r.stopped {
		if err := r.startUser(u); err != nil {
			failed = append(failed, fmt.Sprintf("container %s was stopped for the restore and could not be started again: %v. Start it with: docker start %s", u.Name, err, u.Name))
			continue
		}
		started[u.ID] = true
		r.result.Started = append(r.result.Started, u.Name)
	}
	if note := readJournal(r.folder); note != nil {
		// Whoever did not start has been named; only what this run left
		// alone stays noted.
		var rest []dataUser
		mine := map[string]bool{}
		for _, u := range r.stopped {
			mine[u.ID] = true
		}
		for _, u := range note.Stopped {
			if !mine[u.ID] {
				rest = append(rest, u)
			}
		}
		note.Stopped = rest
		writeJournal(r.folder, note)
	}
	return failed
}

// finish cleans up after a successful swap, starts the containers again and
// writes the result.
func (r *restorer) finish() (*RestoreResult, error) {
	for _, t := range r.targets {
		if err := t.finish(r.job); err != nil {
			r.warn("temporary data of %s could not be removed: %v. The next restore of it will", t.name(), err)
		}
	}
	if r.watched && r.unsettled == "" {
		// Whatever came up since finds the new data in place, but may have
		// been given its folders a moment before that.
		if ran, err := r.stopStrays(); err != nil && len(ran) > 0 {
			r.warn("container %s was started by something else at the end of the restore, and homebutler could not restart it (%v). Restart it, so that it uses the restored data", ran[0].Name, err)
		}
	}
	r.stopped = append(r.stopped, r.inherited...)
	failed := r.startAgain()
	if r.unsettled != "" {
		failed = append([]string{r.unsettled}, failed...)
	}

	for _, t := range r.targets {
		c := t.claims()
		for _, m := range c.restored {
			r.result.Restored = append(r.result.Restored, RestoredMount{Service: m.service, Type: m.typ, Target: m.target})
			r.result.Volumes++
		}
		r.result.Refused = append(r.result.Refused, c.refused...)
		if len(c.leftOut) > 0 {
			r.warn("the archive also holds %s in %s, which an earlier restore had put there. It is not the app's data and was not restored; it is still in the archive", strings.Join(c.leftOut, ", "), t.name())
		}
		if b, ok := t.(*bindTarget); ok && b.inPlace && b.keptPath != "" {
			r.warn("%s could not be renamed, so the data that was replaced is in a hidden folder inside it. The app can see it and the next backup includes it until you delete it", b.path)
		}
		for _, k := range t.kept() {
			r.result.Kept = append(r.result.Kept, KeptData{Target: t.name(), Path: k.path, Volume: k.volume, Earlier: k.earlier})
		}
	}
	switch {
	case len(r.result.Restored) == 0:
		r.result.Status = RestoreNone
	case len(r.result.Refused) > 0:
		r.result.Status = RestorePartial
	default:
		r.result.Status = RestoreComplete
	}

	var err error
	switch {
	case len(failed) > 0:
		err = fmt.Errorf("the data was restored, but %s%s", strings.Join(failed, "; "), r.keptSentence())
	case r.interrupted() && len(r.result.Restored) > 0:
		err = fmt.Errorf("%w, but the restore had already finished: the data was restored%s", ErrInterrupted, r.keptSentence())
	}
	return &r.result, err
}

func (r *restorer) keptSentence() string {
	var at []string
	for _, k := range r.result.Kept {
		if !k.Earlier {
			at = append(at, k.Path+k.Volume)
		}
	}
	if len(at) == 0 {
		return ""
	}
	return ". The data it replaced is in " + strings.Join(at, ", ")
}

// tempPrefix starts the name of the folder an archive is unpacked in.
const tempPrefix = "homebutler-restore-"

// sweepTemp removes that folder of a run that was killed. It holds a copy of
// everything in the archive.
func sweepTemp() {
	entries, _ := os.ReadDir(os.TempDir())
	for _, e := range entries {
		if id, ok := strings.CutPrefix(e.Name(), tempPrefix); ok && e.IsDir() && strings.Count(id, "-") == 2 && !ownerRuns(id) {
			_ = removeTree(filepath.Join(os.TempDir(), e.Name()))
		}
	}
}
