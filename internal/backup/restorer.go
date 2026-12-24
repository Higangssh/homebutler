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
	// readBy is a backup that was reading the data during the swap.
	readBy string
	// unsettled is set when a container that started during the swap could
	// not be stopped again.
	unsettled string
	// unsure is set when a container may still be using the data that was
	// replaced, because it could not be stopped or could not be looked for.
	unsure bool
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
			// nothing to write either way.
			if !mountHasPayload(mount, r.volDir) {
				switch mount.LeftOut {
				case noDataSocket, noDataPipe, noDataDevice:
				case "":
					if mount.Excluded {
						r.warn("%s was left out of the backup with --exclude, so it was not restored (service %s)", mountTarget(mount), svc.Name)
					}
				default:
					r.warn("%s is not in the archive, so it was not restored (service %s): when the backup was made, %s", mountTarget(mount), svc.Name, mount.LeftOut)
				}
				continue
			}
			c := claim{svc.Name, mount.Type, mountTarget(mount)}
			cleared, err := refuseMount(mount, r.opts)
			if err != nil {
				refused := RefusedMount{Service: c.service, Type: c.typ, Target: c.target, Reason: err.Error()}
				if errors.As(err, &refused.lacks) && refused.lacks.path != refused.lacks.target {
					refused.LeadsTo = refused.lacks.path
				}
				r.result.Refused = append(r.result.Refused, refused)
				continue
			}
			payload := mountArchivePath(mount, r.volDir)
			if cleared.Type == "volume" {
				r.addVolume(cleared.Name, payload, c)
			} else {
				binds = r.addBind(binds, cleared.Source, payload, c, mount.Type == typeFile)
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

func (r *restorer) addBind(binds []*bindTarget, path, payload string, c claim, file bool) []*bindTarget {
	for _, b := range binds {
		if rel, same := pathInside(b.path, path); same && rel == "." {
			if b.file != file {
				b.refuse(c, fmt.Sprintf("the archive holds %s both as a file and as a folder", path))
				return binds
			}
			b.restored = append(b.restored, c)
			return binds
		}
	}
	return append(binds, &bindTarget{path: path, payload: payload, file: file, noKeep: r.opts.NoKeep, asRoot: r.needsRoot, claimList: claimList{restored: []claim{c}}})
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
				o.refused = append(o.refused, b.refused...)
				for _, c := range b.restored {
					o.nested = append(o.nested, nestedPayload{rel: rel, payload: b.payload, file: b.file, claim: c})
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
	opts := r.opts
	opts.AllowBind = slices.Clone(opts.AllowBind)
	for _, t := range r.targets {
		if b, ok := t.(*bindTarget); ok {
			if _, own := ownAppData(b.path, r.opts.AppData); own {
				opts.AllowBind = append(opts.AllowBind, b.path)
			}
		}
	}
	return util.NewHintError(op+"; nothing was changed", cause, "sudo "+restoreCommand(r.archive, opts))
}

// restoreCommand is the command line of a restore, for any folder.
func restoreCommand(archive string, opts RestoreOptions) string {
	full := func(path string) string { return util.ShellQuote(absPath(path)) }
	c := "homebutler restore " + full(archive)
	if opts.Service != "" {
		c += " --service " + util.ShellQuote(opts.Service)
	}
	for _, path := range opts.AllowBind {
		c += " --allow-bind " + allowBindValue(absPath(path))
	}
	if opts.NoKeep {
		c += " --no-keep"
	}
	return c
}

func absPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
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
	// No answer is not the same as no containers: with sudo, a rootless Docker
	// or colima is out of sight, and its containers run on.
	r.unsure = !r.watched

	err = r.stageAll()
	if err == nil && r.watched {
		if err = r.stopUsers(); err == nil {
			_, _, err = r.ranAgain()
		}
	}
	if err == nil {
		err = r.each("save the old data of", restoreTarget.keep)
	}
	if err == nil && r.watched {
		// Something else may have started one meanwhile: a supervisor, a cron
		// job, a person.
		var back, jobs []dataUser
		back, jobs, err = r.ranAgain()
		switch {
		case err != nil:
		case len(back) > 0:
			err = fmt.Errorf("container %s started using the data again before it could be replaced; %s", back[0].Name, whoStartsIt)
		case len(jobs) > 0:
			err = errors.New(jobs[0].canStop())
		}
	}
	if err != nil {
		return r.giveUp(r.unchanged(err), nil)
	}
	return r.swapAll()
}

// whoStartsIt ends an error about a container that came up during a restore. The
// rule is named because those of homebutler 1.16.0 and earlier wait for a restore
// only when they run as the same user, and a restore that needs sudo does not.
const whoStartsIt = "find what starts it, and keep that from doing so during the restore. A usual cause is an alert rule with action: restart in a homebutler of 1.16.0 or earlier that runs as another user than this restore"

// reachDocker clears away what a killed run left and reports whether the
// containers on this machine can be seen. With no Docker here, or none
// running, a folder can still be restored: nothing in a container is using it.
func (r *restorer) reachDocker() (bool, error) {
	err := r.removeLeftoverHelpers("")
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
		b, ok := t.(*bindTarget)
		switch {
		case !ok || runtime.GOOS != "linux":
		case b.lostOwner != 0:
			r.warn("the archive has files of user %d in %s, and they now belong to you. If the app cannot use them, restore again with sudo", b.lostOwner, b.path)
		case b.lostGroup != 0:
			r.warn("the archive has files of group %d in %s, which you are not in, and they now have your group. If the app cannot use them, restore again with sudo", b.lostGroup, b.path)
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

	if err := r.takeOver(); err != nil {
		return err
	}
	r.tell(users)
	for _, u := range users {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		// Listed and noted before it is stopped: a stop that reports a failure
		// may have stopped it all the same, and a kill may come right after.
		// Not earlier, or the note names containers that were never stopped.
		r.stopped = append(r.stopped, u)
		r.noteStopped(u)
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
//
// jobs are the helpers of other homebutler jobs, which are not the app's and
// not to be stopped. One that starts now finds this restore's staging and gives
// up by itself, so it is given a moment to; see copyScript and stageScript.
func (r *restorer) ranAgain() (ran, jobs []dataUser, err error) {
	var users []dataUser
	for try := range 10 {
		if try > 0 {
			time.Sleep(otherJobPause)
		}
		out, err := r.docker("ps", "--all", "-q", "--no-trunc")
		if err != nil {
			return nil, nil, err
		}
		if users, _, err = r.usersOf(strings.Fields(out), r.places()); err != nil {
			return nil, nil, err
		}
		jobs = nil
		for _, u := range users {
			if u.helper != "" && u.up() && !strings.HasPrefix(u.Name, r.helperPrefix()) {
				jobs = append(jobs, u)
			}
		}
		if len(jobs) == 0 {
			break
		}
	}
	runs := map[string]dataUser{}
	for _, u := range users {
		if u.helper != "" {
			continue
		}
		runs[u.ID] = u
		if u.up() || (r.runs != nil && !u.run.Equal(r.runs[u.ID].run)) {
			ran = append(ran, u)
		}
	}
	r.runs = runs
	return ran, jobs, nil
}

// otherJobPause is between two looks at another job's helper.
var otherJobPause = 300 * time.Millisecond

// stopStrays stops what something else started since ranAgain was last asked,
// so that it is started again with the rest, on data that no longer moves. It
// returns every container that ran, and the first reason one is still up.
func (r *restorer) stopStrays() (ran []dataUser, err error) {
	ran, jobs, err := r.ranAgain()
	for _, u := range jobs {
		if u.helper == "backup" {
			r.readBy = u.Name
		}
	}
	if err != nil || len(ran) == 0 {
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
			r.noteStopped(u)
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
// and starting them on it is not this run's decision. So do the first until
// this run has succeeded. One that is up again, or gone, needs no note.
func (r *restorer) takeOver() error {
	note, err := readJournal(r.folder)
	if err != nil {
		r.warn("the note of containers an earlier restore may have left stopped cannot be used (%v)", err)
	}
	var ids []string
	for _, e := range note.Restores {
		for _, u := range e.Stopped {
			ids = append(ids, u.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	using, all, err := r.usersOf(ids, r.places())
	if err != nil {
		return fmt.Errorf("look for the containers in %s: %w", filepath.Join(r.folder, journalName), err)
	}
	ours := map[string]bool{}
	for _, u := range withAttached(using, all) {
		ours[u.ID] = true
	}
	down := map[string]dataUser{}
	for _, u := range all {
		if u.status == "exited" || u.status == "created" {
			down[u.ID] = u
		}
	}
	told := map[string]bool{}
	for i := range note.Restores {
		e := &note.Restores[i]
		var left []dataUser
		for _, u := range e.Stopped {
			now, ok := down[u.ID]
			if !ok {
				continue
			}
			left = append(left, now)
			switch {
			case told[u.ID]:
			case ours[u.ID]:
				r.inherited = append(r.inherited, now)
				r.warn("container %s was left stopped by a restore that was cut off", now.Name)
			default:
				r.warn("container %s was stopped by a restore of %s that was cut off, and is still stopped. Run that restore again: %s", now.Name, filepath.Join(r.folder, e.Archive), e.command(r.folder))
			}
			told[u.ID] = true
		}
		e.Stopped = left
	}
	writeJournal(r.folder, note)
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
		r.unsure = true
		r.warn("homebutler could not check whether a container was started while the data was being replaced (%v). Restart any that uses it", strayErr)
		return true, nil
	case len(ran) == 0:
		return true, nil
	case strayErr != nil:
		r.unsure = true
		r.unsettled = fmt.Sprintf("container %s was started by something else while the data was being replaced, and is still running: %v. It may be using the old data, or have written into the restored data. Stop it and run this restore again", ran[0].Name, strayErr)
		return true, nil
	}
	return false, fmt.Errorf("container %s was started by something else while its data was being replaced; %s", ran[0].Name, whoStartsIt)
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
	defer r.untell()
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
	// Whoever did not start has been named; only what this run left alone stays
	// noted.
	r.forgetStopped(r.stopped)
	return failed
}

// finish cleans up after a successful swap, starts the containers again and
// writes the result.
func (r *restorer) finish() (*RestoreResult, error) {
	if r.opts.NoKeep {
		// Once more before the old data goes: until now it could be put back.
		r.stopLateStrays()
		if r.unsure {
			for _, t := range r.targets {
				t.spareOld()
			}
		}
	}
	for _, t := range r.targets {
		if err := t.finish(r.job); err != nil {
			r.warn("temporary data of %s could not be removed: %v", t.name(), err)
		}
	}
	r.stopLateStrays()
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
		if b, ok := t.(*bindTarget); ok && len(b.noPipes) > 0 {
			r.warn("%s: the filesystem it is on cannot hold a named pipe, so this was left out: %s. There is no data in one, and an app that needs it has to make it", b.path, strings.Join(b.noPipes, ", "))
		}
		if b, ok := t.(*bindTarget); ok && b.inPlace && b.keptPath != "" {
			r.warn("%s could not be renamed, so the data that was replaced is in a hidden folder inside it. The app can see it until you delete it", b.path)
		}
		for _, k := range t.kept() {
			r.result.Kept = append(r.result.Kept, KeptData{Target: t.name(), Path: k.path, Volume: k.volume, Earlier: k.earlier, remove: k.remove})
		}
	}
	r.offerCommand()
	if r.readBy != "" {
		r.warn("a homebutler backup (container %s) was reading this data while it was being replaced. Its archive may hold some of the old data and some of the restored: delete that archive and back up again", r.readBy)
	}
	if r.opts.NoKeep && r.unsure && r.keptSentence() != "" {
		r.warn("the data that was replaced was kept although --no-keep was given, because a container may still be using it")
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

// stopLateStrays stops what came up once everything was in place, to be started
// again with the rest. It finds the new data there, but may have been given its
// folders a moment before that.
func (r *restorer) stopLateStrays() {
	if !r.watched || r.unsure {
		return
	}
	ran, err := r.stopStrays()
	if err == nil {
		return
	}
	r.unsure = true
	if len(ran) > 0 {
		r.warn("container %s was started by something else at the end of the restore, and homebutler could not restart it (%v). Restart it, so that it uses the restored data", ran[0].Name, err)
	}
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

// sweepTemp removes what a run that was killed left in the temporary folders:
// a copy of everything in the archive, and its lock file.
func sweepTemp() {
	entries, _ := os.ReadDir(os.TempDir())
	for _, e := range entries {
		if m := tempName.FindStringSubmatch(e.Name()); m != nil && e.IsDir() && !ownerRuns(m[1]) {
			_ = removeTree(filepath.Join(os.TempDir(), e.Name()))
		}
	}
	entries, _ = os.ReadDir(restoreLocks)
	for _, e := range entries {
		// Not when its process lives: it may be about to lock it.
		if m := lockName.FindStringSubmatch(e.Name()); m != nil && !util.ProcessAlive(pidOf(m[1])) && !restoreHeld(m[1]) {
			_ = os.Remove(filepath.Join(restoreLocks, e.Name()))
		}
	}
}
