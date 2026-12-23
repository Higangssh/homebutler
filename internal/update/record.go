package update

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/Higangssh/homebutler/internal/install"
)

// State is how far an update is. It is on disk before the step it names begins,
// so that the next run knows what a killed one may have done.
type State string

const (
	Prepared     State = "prepared"     // the images are pulled; nothing of the app is touched
	Stopping     State = "stopping"     // the app is being stopped
	Snapshotting State = "snapshotting" // its data is being copied
	Switching    State = "switching"    // the containers are being replaced; the snapshot is whole
	Checking     State = "checking"     // the new version runs on the data
	Reverting    State = "reverting"    // the owner goes back from it, and the app is being stopped
	RollingBack  State = "rolling_back" // the new version is removed, then the data and image go back
)

// record is the note of one update: install.UpdateNote, and what it takes to
// finish or undo it.
type record struct {
	install.UpdateNote
	ID        string    `json:"id"`
	StartedAt time.Time `json:"started_at"`
	// StoppedAt is when the app was told to stop, and SnapshotAt when it had.
	StoppedAt  time.Time `json:"stopped_at,omitzero"`
	SnapshotAt time.Time `json:"snapshot_at,omitzero"`
	// Switched says that the new version may have been started on the data. As
	// long as it was not, there is nothing to put back.
	Switched bool      `json:"switched"`
	FailedAt time.Time `json:"failed_at,omitzero"`
	Services []service `json:"services"`
	Units    []string  `json:"units"`
	// SnapshotBytes is what the snapshot takes, for the next update, which
	// removes it.
	SnapshotBytes int64 `json:"snapshot_bytes,omitempty"`
	// Reason is why it was given up, and the other two which kind of reason
	// that is, for a later run that finishes the job.
	Reason      string `json:"reason,omitempty"`
	Interrupted bool   `json:"interrupted,omitempty"`
	NotStarted  bool   `json:"not_started,omitempty"`
	// Reverted says that the update worked and the owner went back from it.
	Reverted bool `json:"reverted,omitempty"`
	// LastGood is the note of the last update that worked, once a later run has
	// written its own. It goes with the snapshot.
	LastGood *record `json:"last_good,omitempty"`
	// Rejected are the images the owner went back from, until an update works.
	Rejected []rejected `json:"rejected,omitempty"`
}

// because notes the first cause: what failed after it was put right since.
func (r *record) because(cause error) {
	if r.Reason == "" {
		r.Reason, r.Interrupted, r.NotStarted = cause.Error(), errors.Is(cause, errInterrupted), errors.Is(cause, errNotStarted)
	}
}

func (r record) cause() error {
	switch {
	case r.Interrupted:
		return &pastCause{r.Reason, errInterrupted}
	case r.NotStarted:
		return &pastCause{r.Reason, errNotStarted}
	}
	return errors.New(r.Reason)
}

type service struct {
	Name      string    `json:"name"`
	Image     string    `json:"image"` // as the compose file names it
	Container string    `json:"container"`
	Run       time.Time `json:"run"` // when the run the update ends began
	OldImage  string    `json:"old_image"`
	OldDigest string    `json:"old_digest,omitempty"`
	// OldVersion and NewVersion are what the images call themselves.
	OldVersion string `json:"old_version,omitempty"`
	NewImage   string `json:"new_image,omitempty"`
	NewDigest  string `json:"new_digest,omitempty"`
	NewVersion string `json:"new_version,omitempty"`
	// Tagged is the image the name meant on this machine before the pull.
	Tagged string `json:"tagged,omitempty"`
}

func (r record) state() State { return State(r.State) }

func (e *engine) notePath() string {
	return filepath.Join(e.dir, ".update", install.UpdateNoteName)
}

// What may be in a note. The app's folder can belong to another user than the one
// who runs the update, root for one, and what the note names is moved, removed
// and given to docker.
var (
	idForm    = regexp.MustCompile(`^\d{8}-\d{6}\.\d{3}$`)
	nameForm  = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_.-]*$`)
	refForm   = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_.:/-]*$`)
	imageForm = regexp.MustCompile(`^([0-9a-z]+:)?[0-9a-f]+$`)
)

func (r record) wellFormed() bool {
	states := []State{Prepared, Stopping, Snapshotting, Switching, Checking, Reverting, RollingBack}
	for _, s := range Statuses() {
		states = append(states, State(s))
	}
	if !slices.Contains(states, r.state()) || !idForm.MatchString(r.ID) {
		return false
	}
	if r.LastGood != nil && (r.LastGood.LastGood != nil || !r.LastGood.wellFormed()) {
		return false
	}
	for _, no := range r.Rejected {
		if !imageForm.MatchString(no.Image) || no.Digest != "" && !imageForm.MatchString(no.Digest) {
			return false
		}
	}
	for _, u := range r.Units {
		if u == "" || u[0] == '.' || u != filepath.Base(u) {
			return false
		}
	}
	for _, s := range r.Services {
		if !refForm.MatchString(s.Image) || !nameForm.MatchString(s.Name) || !nameForm.MatchString(s.Container) || !imageForm.MatchString(s.OldImage) {
			return false
		}
		for _, image := range []string{s.OldDigest, s.NewImage, s.NewDigest, s.Tagged} {
			if image != "" && !imageForm.MatchString(image) {
				return false
			}
		}
		for _, v := range []string{s.OldVersion, s.NewVersion} {
			if v != "" && !versionLabel.MatchString(v) {
				return false
			}
		}
	}
	return true
}

// plainFolder refuses what is there and is no folder of its own, such as a link
// to another one.
func plainFolder(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil && !info.IsDir() {
		err = fmt.Errorf("%s is not a folder", path)
	}
	return err
}

// plainFolders is plainFolder for all that an update keeps.
func (e *engine) plainFolders(id string) error {
	j := fileJob{Dir: e.dir, ID: id}
	return errors.Join(plainFolder(j.path()), plainFolder(j.path(copyingDir)), plainFolder(j.path(snapshotDir)), plainFolder(j.path(failedDir)))
}

func (e *engine) readRecord() (record, error) {
	var r record
	if err := plainFolder(filepath.Dir(e.notePath())); err != nil {
		return r, advise(err, "Move it away, then run %s", e.again())
	}
	data, err := os.ReadFile(e.notePath())
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &r)
	}
	if err == nil && !r.wellFormed() {
		err = errors.New("it is not a note an update wrote")
	}
	if err == nil {
		r.Reason = printable(r.Reason)
		err = e.plainFolders(r.ID)
	}
	if err != nil {
		return r, advise(fmt.Errorf("%s, which says how the last update went, cannot be read: %w", e.notePath(), err),
			"See that the app and its data are as they should be, move that file away, then run %s", e.again())
	}
	return r, nil
}

// save writes the note for the step that comes next, and returns once it is on
// the disk.
func (e *engine) save(s State) error {
	e.rec.State, e.rec.Pid, e.rec.At = string(s), os.Getpid(), time.Now()
	err := e.writeNote()
	if err != nil {
		// A full disk is one of the reasons to roll back.
		_ = os.Remove(e.reserve())
		err = e.writeNote()
	}
	if err != nil {
		return fmt.Errorf("could not write down the next step: %w", err)
	}
	if e.opts.Step != nil {
		e.opts.Step(s)
	}
	return nil
}

// toDisk returns once what was written is on the disk. A variable, because the
// tests kill hundreds of updates and lose no power.
var toDisk = (*os.File).Sync

func (e *engine) writeNote() error {
	data, err := json.MarshalIndent(e.rec, "", "  ")
	if err != nil {
		return err
	}
	tmp := e.notePath() + ".tmp"
	defer os.Remove(tmp)
	if err := e.writeNew(tmp, append(data, '\n')); err != nil {
		return err
	}
	if err := os.Rename(tmp, e.notePath()); err != nil {
		return err
	}
	return syncDir(filepath.Dir(tmp))
}

// reserve is a file that is only there to be removed when the disk is full and
// the note has to be written all the same.
func (e *engine) reserve() string { return filepath.Join(e.dir, ".update", "reserve") }

func (e *engine) writeReserve() error {
	return e.writeNew(e.reserve(), bytes.Repeat([]byte("x"), 1<<20))
}

// writeNew writes a file of the update's own. What has its name goes first, so a
// link that was put there is not written through.
func (e *engine) writeNew(path string, data []byte) error {
	_ = os.Remove(path)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, toDisk(f), f.Close(), giveTo(path, e.dir))
}

func (e *engine) mkdir(path string) error {
	err := os.Mkdir(path, 0o700)
	if errors.Is(err, fs.ErrExist) {
		return plainFolder(path)
	}
	if err != nil {
		return err
	}
	return giveTo(path, e.dir)
}
