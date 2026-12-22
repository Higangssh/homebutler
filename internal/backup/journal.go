package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Higangssh/homebutler/internal/filelock"
	"github.com/Higangssh/homebutler/internal/util"
)

// journalName is the note of containers a restore stopped. It lies beside the
// lock while they are down, and is what is left of a restore that was killed
// outright: running that restore again starts them, and doctor says so.
const journalName = ".homebutler-restore.json"

type journal struct {
	Restores []journalEntry `json:"restores"`
}

// journalEntry is one restore. There is more than one after a restore that was
// killed and then another, of other data, from the same folder.
//
// The command that runs it again is not in it, only what the command is made
// of. Anyone who can write to the backup folder can write this file, and a NAS
// share is written to by other machines; a command read from it would be shown
// by doctor as homebutler's own advice.
type journalEntry struct {
	// Archive is a file name: the archive lies beside the note.
	Archive   string   `json:"archive"`
	Service   string   `json:"service,omitempty"`
	AllowBind []string `json:"allow_bind,omitempty"`
	NoKeep    bool     `json:"no_keep,omitempty"`
	// Sudo says that it was run with sudo, and has to be again.
	Sudo    bool       `json:"sudo,omitempty"`
	At      string     `json:"at"`
	Pid     int        `json:"pid"`
	Stopped []dataUser `json:"stopped"`
}

// command runs the same restore again, from any folder.
func (e journalEntry) command(folder string) string {
	c := restoreCommand(filepath.Join(folder, e.Archive), RestoreOptions{Service: e.Service, AllowBind: e.AllowBind, NoKeep: e.NoKeep})
	if e.Sudo {
		return "sudo " + c
	}
	return c
}

var (
	containerID   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	containerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
)

// sound reports whether a restore can have written this entry.
func (e journalEntry) sound() bool {
	plain := func(s string) bool { return !strings.ContainsFunc(s, unicode.IsControl) }
	if e.Archive != filepath.Base(e.Archive) || e.Archive == "." || e.Archive == ".." || !plain(e.Archive) || !plain(e.Service) {
		return false
	}
	return !slices.ContainsFunc(e.AllowBind, func(p string) bool { return !filepath.IsAbs(p) || !plain(p) })
}

// maxJournal is far more than a note of every container on a host takes.
const maxJournal = 4 << 20

// readJournal reads the note. What no restore writes is not in what it returns:
// the ids go to docker, and the names and paths to the terminal.
func readJournal(folder string) (journal, error) {
	path := filepath.Join(folder, journalName)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return journal{}, nil
	}
	if err == nil && (!info.Mode().IsRegular() || info.Size() > maxJournal) {
		err = errors.New("not a note a restore wrote")
	}
	var data []byte
	if err == nil {
		data, err = os.ReadFile(path)
	}
	var n journal
	if err == nil {
		err = json.Unmarshal(data, &n)
	}
	if err != nil {
		return journal{}, fmt.Errorf("read %s: %w", path, err)
	}
	for i := range n.Restores {
		n.Restores[i].Stopped = slices.DeleteFunc(n.Restores[i].Stopped, func(u dataUser) bool {
			return !containerID.MatchString(u.ID) || !containerName.MatchString(u.Name)
		})
	}
	n.Restores = slices.DeleteFunc(n.Restores, func(e journalEntry) bool { return len(e.Stopped) == 0 || !e.sound() })
	return n, nil
}

// writeJournal is best effort, like the lock: an archive can be restored from
// a folder that cannot be written to. Entries with no container left are
// dropped, and the file with the last of them.
func writeJournal(folder string, n journal) {
	n.Restores = slices.DeleteFunc(n.Restores, func(e journalEntry) bool { return len(e.Stopped) == 0 })
	path := filepath.Join(folder, journalName)
	if len(n.Restores) == 0 {
		_ = os.Remove(path)
		return
	}
	data, err := json.MarshalIndent(n, "", "  ")
	if err != nil {
		return
	}
	_ = writeAnew(path, data)
}

// writeAnew writes a file in the backup folder without ever opening one that is
// there already: with sudo, a link the folder's owner put in its place would be
// written through.
func writeAnew(path string, data []byte) error {
	tmp := path + ".tmp"
	_ = os.Remove(tmp)
	// Readable by others: a job run with sudo writes it, and the doctor that has
	// to find it runs as the user whose folder this is.
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// noteStopped adds containers to this restore's entry in the note. An earlier
// run of the same restore that was killed shares the entry.
func (r *restorer) noteStopped(users ...dataUser) {
	n, _ := readJournal(r.folder) // takeOver has said what is wrong with it
	mine := journalEntry{
		Archive: filepath.Base(r.archive),
		Service: r.opts.Service,
		NoKeep:  r.opts.NoKeep,
		Sudo:    os.Geteuid() == 0 && os.Getenv("SUDO_USER") != "",
		At:      time.Now().Format(time.RFC3339),
	}
	for _, path := range r.opts.AllowBind {
		mine.AllowBind = append(mine.AllowBind, absPath(path))
	}
	i := slices.IndexFunc(n.Restores, func(e journalEntry) bool { return e.command(r.folder) == mine.command(r.folder) })
	if i < 0 {
		n.Restores = append(n.Restores, mine)
		i = len(n.Restores) - 1
	}
	e := &n.Restores[i]
	e.Pid = os.Getpid()
	for _, u := range users {
		if !slices.ContainsFunc(e.Stopped, func(have dataUser) bool { return have.ID == u.ID }) {
			e.Stopped = append(e.Stopped, u)
		}
	}
	writeJournal(r.folder, n)
}

// forgetStopped takes containers out of the note, whichever entry they are in.
func (r *restorer) forgetStopped(users []dataUser) {
	n, err := readJournal(r.folder)
	if err != nil {
		return
	}
	for i := range n.Restores {
		e := &n.Restores[i]
		e.Stopped = slices.DeleteFunc(e.Stopped, func(have dataUser) bool {
			return slices.ContainsFunc(users, func(u dataUser) bool { return u.ID == have.ID })
		})
	}
	writeJournal(r.folder, n)
}

// CutOffRestore is a restore that was killed after it had stopped containers,
// and has not been run again.
type CutOffRestore struct {
	Archive    string
	Command    string
	At         string
	Containers []string
	// Note is the file that says so.
	Note string

	ids []string
}

// CutOffRestores reads them from a backup folder. A restore that is running now
// has the same note, and is not one of them.
func CutOffRestores(folder string) []CutOffRestore {
	return cutOff(folder, func(e journalEntry) bool {
		// The lock settles it, and is asked only when the pid is in use, by the
		// restore or by something else since. Asking takes the lock for an
		// instant, and a backup that starts in it would be refused.
		return util.ProcessAlive(e.Pid) && folderHeld(folder)
	})
}

func cutOff(folder string, runs func(journalEntry) bool) []CutOffRestore {
	folder = absPath(folder)
	var out []CutOffRestore
	n, _ := readJournal(folder)
	for _, e := range n.Restores {
		if runs(e) {
			continue
		}
		c := CutOffRestore{Archive: filepath.Join(folder, e.Archive), Command: e.command(folder), At: e.At, Note: filepath.Join(folder, journalName)}
		for _, u := range e.Stopped {
			c.Containers = append(c.Containers, u.Name)
			c.ids = append(c.ids, u.ID)
		}
		out = append(out, c)
	}
	return out
}

// cutOffWarnings says which of the containers being backed up a killed restore
// left stopped. Their data may be half replaced, and this backup would be the
// newest one. The caller holds the folder's lock, so no restore in it runs.
func cutOffWarnings(folder string, containers []container) []string {
	var out []string
	for _, c := range cutOff(folder, func(journalEntry) bool { return false }) {
		var names []string
		for i, id := range c.ids {
			if slices.ContainsFunc(containers, func(have container) bool { return have.Container == id }) {
				names = append(names, c.Containers[i])
			}
		}
		if len(names) > 0 {
			out = append(out, fmt.Sprintf("a restore of %s was cut off and left %s stopped, so the data in this backup may be half replaced. Run that restore again, then back up again: %s", c.Archive, strings.Join(names, ", "), c.Command))
		}
	}
	return out
}

func folderHeld(folder string) bool {
	f, err := openPlain(filepath.Join(folder, lockFileName), os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := filelock.Try(f); err != nil {
		return filelock.Held(err)
	}
	filelock.Unlock(f)
	return false
}
