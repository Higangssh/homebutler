package backup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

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
type journalEntry struct {
	Archive string `json:"archive"`
	// Command runs the same restore again, by its flags as well.
	Command string     `json:"command"`
	At      string     `json:"at"`
	Pid     int        `json:"pid"`
	Stopped []dataUser `json:"stopped"`
}

func readJournal(folder string) journal {
	var n journal
	if data, err := os.ReadFile(filepath.Join(folder, journalName)); err == nil {
		if json.Unmarshal(data, &n) != nil {
			return journal{}
		}
	}
	return n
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
	tmp := path + ".tmp"
	// Readable by others: a restore run with sudo writes it, and the doctor
	// that has to find it runs as the user whose folder this is.
	if os.WriteFile(tmp, data, 0o644) == nil {
		_ = os.Rename(tmp, path)
	}
}

// noteStopped adds containers to this restore's entry in the note. An earlier
// run of the same restore that was killed shares the entry.
func (r *restorer) noteStopped(users ...dataUser) {
	n := readJournal(r.folder)
	command := r.command(r.opts.AllowBind)
	if os.Geteuid() == 0 && os.Getenv("SUDO_USER") != "" {
		command = "sudo " + command
	}
	i := slices.IndexFunc(n.Restores, func(e journalEntry) bool { return e.Command == command })
	if i < 0 {
		archive, err := filepath.Abs(r.archive)
		if err != nil {
			archive = r.archive
		}
		n.Restores = append(n.Restores, journalEntry{Archive: archive, Command: command, At: time.Now().Format(time.RFC3339)})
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
	n := readJournal(r.folder)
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
}

// CutOffRestores reads them from a backup folder. A restore that is running now
// has the same note, and is not one of them.
func CutOffRestores(folder string) []CutOffRestore {
	var out []CutOffRestore
	for _, e := range readJournal(folder).Restores {
		// The lock settles it, and is asked only when the pid is in use, by the
		// restore or by something else since. Asking takes the lock for an
		// instant, and a backup that starts in it would be refused.
		if util.ProcessAlive(e.Pid) && folderHeld(folder) {
			continue
		}
		c := CutOffRestore{Archive: e.Archive, Command: e.Command, At: e.At, Note: filepath.Join(folder, journalName)}
		for _, u := range e.Stopped {
			c.Containers = append(c.Containers, u.Name)
		}
		out = append(out, c)
	}
	return out
}

func folderHeld(folder string) bool {
	f, err := os.Open(filepath.Join(folder, lockFileName))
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
