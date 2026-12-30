package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/Higangssh/homebutler/internal/notify"
	"github.com/Higangssh/homebutler/internal/watch"
)

const (
	// backupLookEvery is also how long after the start the first look is. By
	// then drives are mounted, the clock is set, and a job that was missed
	// while the machine was off has had its chance.
	backupLookEvery = time.Hour
	// backupReadEvery is how many looks a folder nothing is wrong with is left
	// alone for, so that a disk that sleeps is woken once a day.
	backupReadEvery = 24
	// backupReadWait is how long the folder has to answer. A network mount
	// whose server is gone may never.
	backupReadWait = 2 * time.Minute
	// backupTellAgain is when a problem that is still there is said again.
	backupTellAgain = 3 * 24 * time.Hour
	// backupClockSlack is how far two clocks may be apart: this machine's
	// before and after it was set, or its own and that of a NAS.
	backupClockSlack = 5 * time.Minute
)

// The problems there can be, as the state file names them. A drill is named by
// its app and not by its record, so that one that fails every night is one.
const (
	backupProblem = "backup"
	drillProblem  = "drill "
)

// BackupWatch is what WatchBackups looks after.
type BackupWatch struct {
	Folder string
	// After is how old the newest good backup may get.
	After time.Duration
	Send  func(notify.Event)
	Log   io.Writer
}

// WatchBackups tells about a backup that failed, one that is overdue, and one
// that did not come back in a drill, until ctx ends.
//
// The question is how old the newest good backup is, and not whether the folder
// is well: a drive that is away for an hour is nothing to be told, and a job
// that no longer runs leaves nothing behind to look for but the age.
func WatchBackups(ctx context.Context, w BackupWatch) {
	t := newBackupTeller(w)
	tick := time.NewTicker(backupLookEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			t.look(ctx, time.Now())
		}
	}
}

// backupState is what is kept between looks and across restarts, in
// ~/.homebutler/watch/backup-alert.json.
type backupState struct {
	Folder string `json:"folder"`
	// Since is when the folder was first looked after. The age counts from
	// here until there is a backup to count from.
	Since    time.Time `json:"since"`
	LastGood time.Time `json:"last_good,omitzero"`
	// Told are the problems that were told and are not over.
	Told   []string  `json:"told,omitempty"`
	ToldAt time.Time `json:"told_at,omitzero"`
}

// folderLook is what one read of the backup folder found.
type folderLook struct {
	// trouble is why the folder could not be read, as the end of a sentence
	// that begins with its name.
	trouble string
	newest  time.Time // of the good ones
	cut     int       // how many were cut short
	// failed are the failed drills of apps in the newest archive, and drills
	// is whether the records could be read.
	failed []backup.DrillRecord
	drills bool
}

type backupTeller struct {
	BackupWatch
	path    string
	st      backupState
	saved   []byte // what the file holds
	badSave bool   // said once
	skipped int    // looks in a row with the clock behind the state
	rest    int    // looks until the folder is read with nothing wrong
	read    func(folder string, now time.Time) folderLook
	out     chan folderLook // a read that has not answered
}

func newBackupTeller(w BackupWatch) *backupTeller {
	t := &backupTeller{BackupWatch: w, read: readBackupFolder}
	if dir, err := watch.WatchDir(); err == nil {
		t.path = filepath.Join(dir, "backup-alert.json")
		// Without a state that can be read this begins anew, and at worst says
		// something again.
		if data, err := os.ReadFile(t.path); err == nil && json.Unmarshal(data, &t.st) != nil {
			t.st = backupState{}
		}
	}
	return t
}

func (t *backupTeller) look(ctx context.Context, now time.Time) {
	now = now.Round(0) // the wall clock, which is what the files have
	st := t.st
	limit := now.Add(backupClockSlack)
	if st.Since.After(limit) || st.LastGood.After(limit) || st.ToldAt.After(limit) {
		// Either the clock is not set yet, as after a boot without a network,
		// or it was wrong when the state was written.
		if t.skipped++; t.skipped <= backupReadEvery {
			return
		}
		st = backupState{}
	}
	t.skipped = 0
	if st.Folder != t.Folder {
		st = backupState{Folder: t.Folder, Since: now}
		t.rest = 0
	}

	last := t.lastBackup()
	t.rest--
	if t.rest > 0 && len(st.Told) == 0 && !didFail(last, st.LastGood) && !st.overdue(now, t.After) {
		return
	}
	t.rest = backupReadEvery
	seen := t.readFolder(ctx, now)
	if ctx.Err() != nil {
		return
	}

	next, event := judgeBackups(st, now, t.After, last, seen)
	t.st = next
	// Saved first: a restart between the two loses a message that is due again
	// in three days, where the other order would repeat one at every restart
	// of a service that keeps dying here.
	t.save()
	if event != nil {
		t.Send(*event)
	}
}

// lastBackup is the newest backup of everything that has ended. One of a single
// service or project, or one put elsewhere, says nothing about the job this is
// for. A ledger that cannot be read is no information: the age still tells.
func (t *backupTeller) lastBackup() *ledger.Record {
	h, err := ledger.Read(0)
	if err != nil {
		return nil
	}
	for _, r := range h.Actions {
		if r.Tool == "backup_create" && r.EndedAt != nil && r.Args["service"] == "" && r.Args["project"] == "" && r.Args["to"] == "" {
			return &r
		}
	}
	return nil
}

// didFail is whether the last backup failed and there is no archive since it
// began. One that made its archive and failed after it is not told.
func didFail(last *ledger.Record, lastGood time.Time) bool {
	return last != nil && last.Result == ledger.ResultFailed && last.StartedAt.After(lastGood)
}

func (st backupState) overdue(now time.Time, after time.Duration) bool {
	from := st.LastGood
	if from.IsZero() {
		from = st.Since
	}
	return now.Sub(from) > after
}

// readFolder reads the folder beside this goroutine, because a read of a
// network mount whose server is gone can hang for good. It begins no second one
// while the first is out.
func (t *backupTeller) readFolder(ctx context.Context, now time.Time) folderLook {
	silent := folderLook{trouble: "does not answer"}
	if t.out != nil {
		select {
		case <-t.out: // hours old by now
		default:
			return silent
		}
	}
	out := make(chan folderLook, 1)
	t.out = out
	go func() { out <- t.read(t.Folder, now) }()
	select {
	case seen := <-out:
		t.out = nil
		return seen
	case <-time.After(backupReadWait):
	case <-ctx.Done():
	}
	return silent
}

func readBackupFolder(folder string, now time.Time) folderLook {
	// List answers a folder that is missing with no backups.
	_, err := os.Stat(folder)
	var entries []backup.ListEntry
	if err == nil {
		entries, err = backup.List(folder)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return folderLook{trouble: "is not there"}
	case errors.Is(err, fs.ErrPermission):
		return folderLook{trouble: "cannot be read by the user watch runs as"}
	case err != nil:
		return folderLook{trouble: "cannot be read"}
	}

	newest, at, cut := backup.Newest(entries, now.Add(backupClockSlack))
	seen := folderLook{newest: at, cut: len(cut)}
	records, err := backup.ListDrillRecords(folder)
	if at.IsZero() || err != nil {
		return seen
	}
	seen.drills = true
	apps, err := backup.ArchiveApps(newest.Path)
	for _, rec := range backup.LatestPerApp(records, now) {
		// Whoever can write to the folder can have written a record, and the
		// app's name goes into a message and a command. A real one is drillable.
		if rec.Passed || err == nil && !slices.Contains(apps, rec.App) || backup.CheckDrillable(rec.App) != nil {
			continue
		}
		seen.failed = append(seen.failed, rec)
	}
	slices.SortFunc(seen.failed, func(a, b backup.DrillRecord) int { return strings.Compare(a.App, b.App) })
	return seen
}

// judgeBackups decides what one look comes to: the state after it, and what to
// send, if anything.
func judgeBackups(st backupState, now time.Time, after time.Duration, last *ledger.Record, seen folderLook) (backupState, *notify.Event) {
	if seen.newest.After(st.LastGood) {
		st.LastGood = seen.newest
	}

	event := &notify.Event{Source: "backup", Name: "backup", Time: now}
	var open, lines []string
	failed := didFail(last, st.LastGood)
	if failed || st.overdue(now, after) {
		event.Status = "overdue"
		if failed {
			event.Status = "failed"
		}
		open = append(open, backupProblem)
		lines = append(lines, aboutBackup(st, now, after, last, failed, seen))
	}
	for _, rec := range seen.failed {
		if len(open) == 0 {
			event.Name, event.Status = "backup drill", "failed"
		}
		open = append(open, drillProblem+rec.App)
		at, _ := backup.ParseDrillTime(rec)
		lines = append(lines, fmt.Sprintf("%s did not come back when its backup was tried on %s. Do not count on that backup. To try again: homebutler backup drill %s", rec.App, day(at), rec.App))
	}

	// Not finding a problem is not the end of it: the drive may be unmounted,
	// the ledger unreadable or alert_after raised. A backup problem ends with an
	// archive newer than the message about it. A drill ends when the folder is
	// the one with the newest backup in it, and that app has no failure there.
	left := slices.DeleteFunc(slices.Clone(st.Told), func(p string) bool {
		switch {
		case slices.Contains(open, p):
			return false
		case p == backupProblem:
			return st.LastGood.After(st.ToldAt)
		}
		return seen.drills && !seen.newest.Before(st.LastGood)
	})

	isNew := func(p string) bool { return !slices.Contains(st.Told, p) }
	switch {
	case slices.ContainsFunc(open, isNew), len(open) > 0 && now.Sub(st.ToldAt) >= backupTellAgain:
		st.Told = append(left, slices.DeleteFunc(open, func(p string) bool { return slices.Contains(left, p) })...)
		st.ToldAt = now
	case len(st.Told) > 0 && len(left) == 0:
		st.Told, st.ToldAt = nil, time.Time{}
		event.Status = "ok"
		lines = []string{fmt.Sprintf("What was wrong with the backups is over. The newest one is from %s.", day(st.LastGood))}
	default:
		st.Told = left
		return st, nil
	}
	event.Details = strings.Join(lines, "\n")
	return st, event
}

// aboutBackup says which backup failed or how old the newest is, what is in the
// way, and what to do. Never why a backup failed: the error can quote a
// password, and the ledger does not keep it for that reason.
func aboutBackup(st backupState, now time.Time, after time.Duration, last *ledger.Record, failed bool, seen folderLook) string {
	var s []string
	if failed {
		s = append(s, fmt.Sprintf("The backup that started %s did not finish.", day(last.StartedAt)))
	}
	away := seen.trouble != ""
	switch {
	case !seen.newest.IsZero() && failed:
		s = append(s, fmt.Sprintf("The newest one is from %s.", day(seen.newest)))
	case !seen.newest.IsZero():
		s = append(s, fmt.Sprintf("The newest backup in %s is from %s, %s ago.", st.Folder, day(seen.newest), Age(now.Sub(seen.newest))))
	case !away:
		s = append(s, fmt.Sprintf("There is no backup in %s.", st.Folder))
		if !st.LastGood.IsZero() {
			s = append(s, fmt.Sprintf("The last one seen there was from %s.", day(st.LastGood)))
			away = true // an empty folder is what an unmounted drive leaves
		}
	case !st.LastGood.IsZero():
		s = append(s, fmt.Sprintf("The last backup seen in %s was from %s, %s ago.", st.Folder, day(st.LastGood), Age(now.Sub(st.LastGood))))
	default:
		s = append(s, fmt.Sprintf("No backup has been seen in %s yet.", st.Folder))
	}
	if !failed {
		s = append(s, fmt.Sprintf("You asked to be told after %s.", Age(after)))
	}
	switch seen.cut {
	case 0:
	case 1:
		s = append(s, "1 file there was cut short and cannot be restored.")
	default:
		s = append(s, fmt.Sprintf("%d files there were cut short and cannot be restored.", seen.cut))
	}
	if seen.trouble != "" {
		s = append(s, fmt.Sprintf("%s %s.", st.Folder, seen.trouble))
	}
	switch {
	case away:
		// Not the command: with the drive away it would fill the disk under it.
		s = append(s, "If it is on another disk or a NAS, check that it is connected.")
	case failed:
		s = append(s, "To see why, run: homebutler backup")
	default:
		s = append(s, "Check the job that makes the backups, or make one now: homebutler backup")
	}
	return strings.Join(s, " ")
}

func day(t time.Time) string { return t.Local().Format("Mon 2 Jan 15:04") }

// Age is a duration as a person says it: 2d 7h, 8d, 1h 30m or 40m.
func Age(d time.Duration) string {
	big, small, units := int(d.Hours()), int(d.Minutes())%60, "hm"
	if big >= 24 {
		big, small, units = big/24, big%24, "dh"
	}
	switch {
	case big == 0:
		return fmt.Sprintf("%d%c", small, units[1])
	case small == 0:
		return fmt.Sprintf("%d%c", big, units[0])
	}
	return fmt.Sprintf("%d%c %d%c", big, units[0], small, units[1])
}

// save writes the state when it changed. One that cannot be written is said
// once and lives in memory until it can.
func (t *backupTeller) save() {
	data, err := json.Marshal(t.st)
	if err != nil || bytes.Equal(data, t.saved) {
		return
	}
	if err := writeBackupState(t.path, data); err != nil {
		if !t.badSave {
			_, _ = fmt.Fprintf(t.Log, "warning: what was told about backups is not kept, so it is told again after a restart: %v\n", err)
		}
		t.badSave = true
		return
	}
	t.saved = data
}

// writeBackupState goes through a file beside it, so that a crash leaves the
// old state or the new one.
func writeBackupState(path string, data []byte) error {
	if path == "" {
		return errors.New("there is no home directory")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".backup-alert-*") // 0600
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
