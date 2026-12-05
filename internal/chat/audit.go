package chat

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Decision is what happened to one request. The words are written to the
// audit log for a person to read; docs/compatibility.md says they are not
// frozen in 1.x.
type Decision string

const (
	// DecisionAllowed ran without asking: a read, or a command.
	DecisionAllowed Decision = "allowed"
	// DecisionRefused did not run, and nobody could have made it: the
	// sender is not on allowed_users, the tool is above max_risk, the
	// arguments are invalid, or the button was not theirs to press.
	DecisionRefused Decision = "refused"
	// DecisionProposed is a call waiting for Approve or Decline.
	DecisionProposed Decision = "proposed"
	// DecisionApproved is written before an approved call runs, with result
	// "running", and again with what it returned. A destructive call has a
	// third, for the first of its two presses.
	DecisionApproved Decision = "approved"
	DecisionDeclined Decision = "declined"
	// DecisionExpired was proposed and not answered: left past its
	// lifetime, or pending when homebutler stopped.
	DecisionExpired Decision = "expired"
	// DecisionIgnored is an update the chat does not answer by design: from
	// a group or channel, with no text, addressed to another bot, or sent
	// before the chat could have seen it.
	DecisionIgnored Decision = "ignored"
	// DecisionSkipped is an update that could not be read.
	DecisionSkipped Decision = "skipped"
	// DecisionError is an update whose handling panicked.
	DecisionError Decision = "error"
)

// Entry is one line of the audit log.
type Entry struct {
	Time     string          `json:"time"`
	UserID   int64           `json:"user_id,omitempty"`
	ChatID   int64           `json:"chat_id,omitempty"`
	UpdateID int64           `json:"update_id,omitempty"`
	Command  string          `json:"command,omitempty"`
	Tool     string          `json:"tool,omitempty"`
	Args     json.RawMessage `json:"args,omitempty"`
	Risk     string          `json:"risk,omitempty"`
	Decision Decision        `json:"decision"`
	Approval string          `json:"approval,omitempty"`
	Result   string          `json:"result,omitempty"`
	Error    string          `json:"error,omitempty"`
	// Via is "model" for a call a model asked for and for a message it
	// answered, with the provider and model ID it went to. A command
	// leaves all three out. The API key is never here.
	Via      string `json:"via,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
}

// viaModel marks an entry that came from a model rather than a command.
const viaModel = "model"

// auditMaxField bounds the free text in one entry. An entry is a record of
// what happened rather than a copy of what was returned.
const auditMaxField = 300

// defaultAuditMaxBytes is where the file is rotated to audit.jsonl.1. One
// old file is kept, so the log never holds more than about twice this.
const defaultAuditMaxBytes = 10 << 20

// audit appends to a JSON lines file only this user can read. Each entry is
// opened, written and closed: an O_APPEND write of one short line is atomic,
// so two processes sharing the file interleave whole lines, and a file
// rotated by one of them is picked up by the other on its next entry.
//
// The path is opened without following a symlink and must be a regular
// file. The audit log is written by a long-running process, often as root
// under a supervisor; a symlink planted at the path would otherwise make it
// append to, or chmod, whatever the link names.
type audit struct {
	path     string
	maxBytes int64
	mu       sync.Mutex
	now      func() time.Time
	// writeLine and syncFile are f.Write and f.Sync, held so a test can cut
	// a write short or count syncs.
	writeLine func(f *os.File, b []byte) (int, error)
	syncFile  func(f *os.File) error
}

func openAudit(path string, now func() time.Time, warn func(string)) (*audit, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("audit log: %w", err)
	}
	f, created, err := openAuditFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if !created && runtime.GOOS != "windows" {
		if info, err := f.Stat(); err == nil && info.Mode().Perm()&0o077 != 0 {
			// Not changed: homebutler only sets the mode of a file it made.
			// A file it did not make may be somebody's on purpose.
			warn(fmt.Sprintf("audit log %s can be read by other accounts (%04o); run: chmod 600 %s",
				path, info.Mode().Perm(), path))
		}
	}
	return &audit{
		path: path, maxBytes: defaultAuditMaxBytes, now: now,
		writeLine: func(f *os.File, b []byte) (int, error) { return f.Write(b) },
		syncFile:  func(f *os.File) error { return f.Sync() },
	}, nil
}

// openAuditFile opens path for appending, creating it 0600 if it is not
// there. created says whether this call made it, which is the only case
// its mode is set.
func openAuditFile(path string) (*os.File, bool, error) {
	f, err := openNoFollow(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|os.O_EXCL, 0o600)
	created := err == nil
	if errors.Is(err, fs.ErrExist) {
		f, err = openNoFollow(path, os.O_WRONLY|os.O_APPEND, 0)
	}
	if err != nil {
		return nil, false, fmt.Errorf("audit log %s: %w", path, symlinkError(err))
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, false, fmt.Errorf("audit log %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, false, fmt.Errorf("audit log %s is not a regular file", path)
	}
	// A hard link is a second name for the same file, which may sit
	// somewhere other accounts can read, or be a file that is not ours.
	if extraLinks(info) {
		_ = f.Close()
		return nil, false, fmt.Errorf("audit log %s has another hard link; it must be a file of its own", path)
	}
	if created {
		// The umask can only narrow 0600; this says exactly what it is.
		if err := f.Chmod(0o600); err != nil {
			_ = f.Close()
			return nil, false, fmt.Errorf("audit log %s: %w", path, err)
		}
	}
	return f, created, nil
}

// write appends one entry, rotating first when it would take the file past
// maxBytes. Its error is what the chat fails closed on.
func (a *audit) write(e Entry) error { return a.append(e, false) }

// writeSynced is write, then fsync. It is for the line written before an
// approved call runs: the record the whole guarantee rests on, which has to
// be on disk before the call can change anything.
func (a *audit) writeSynced(e Entry) error { return a.append(e, true) }

func (a *audit) append(e Entry, sync bool) error {
	e.Time = a.now().UTC().Format(time.RFC3339Nano)
	e.Command = readable(clip(e.Command, auditMaxField))
	e.Result = readable(clip(e.Result, auditMaxField))
	e.Error = readable(clip(e.Error, auditMaxField))
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	a.mu.Lock()
	defer a.mu.Unlock()
	if info, err := os.Lstat(a.path); err == nil && info.Mode().IsRegular() &&
		info.Size() > 0 && info.Size()+int64(len(line)) > a.maxBytes {
		if err := os.Rename(a.path, a.path+".1"); err != nil {
			return fmt.Errorf("audit log: rotate: %w", err)
		}
	}
	f, _, err := openAuditFile(a.path)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("audit log: %w", err)
	}
	n, err := a.writeLine(f, line)
	if err == nil && n < len(line) {
		err = io.ErrShortWrite
	}
	if err != nil {
		// Take the partial line back off, so the next entry starts on a
		// line of its own instead of finishing this one's broken JSON.
		terr := f.Truncate(info.Size())
		_ = f.Close()
		if terr != nil {
			return fmt.Errorf("audit log: %w, and the partial line could not be removed: %v", err, terr)
		}
		return fmt.Errorf("audit log: %w", err)
	}
	if sync {
		if err := a.syncFile(f); err != nil {
			_ = f.Close()
			return fmt.Errorf("audit log: sync: %w", err)
		}
	}
	return f.Close()
}

// readable escapes text that would not show as what it is. JSON keeps a
// right-to-left override as the character itself, and a person reading the
// log with cat or less would see the line reordered by it.
//
// Only the characters that would mislead are escaped, so the rest of a
// message in Korean or Persian stays readable: a line break as \n, a tab
// as \t, and any other control, format, separator or blank-looking
// character as its code point, such as \u202e.
func readable(s string) string {
	if displaySafe(s) && !strings.ContainsFunc(s, blankLookalike) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == utf8.RuneError:
			b.WriteString(`\ufffd`)
		case unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) || blankLookalike(r):
			if r > 0xFFFF {
				fmt.Fprintf(&b, `\U%08x`, r)
			} else {
				fmt.Fprintf(&b, `\u%04x`, r)
			}
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// argsJSON is a call's arguments as the audit log records them.
func argsJSON(args map[string]any) json.RawMessage {
	if len(args) == 0 {
		return nil
	}
	b, err := json.Marshal(args)
	if err != nil {
		return nil
	}
	return b
}
