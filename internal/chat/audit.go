package chat

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Higangssh/homebutler/internal/appendfile"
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
	// DecisionWithdrawn is a question an Asker sent whose caller went away
	// before it was answered.
	DecisionWithdrawn Decision = "withdrawn"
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
	// Client is what the MCP client an Asker asked for calls itself.
	Client string `json:"client,omitempty"`
}

// viaModel marks an entry that came from a model rather than a command.
const viaModel = "model"

// auditMaxField bounds the free text in one entry. An entry is a record of
// what happened rather than a copy of what was returned.
const auditMaxField = 300

// defaultAuditMaxBytes is where the file is rotated to audit.jsonl.1. One
// old file is kept, so the log never holds more than about twice this.
const defaultAuditMaxBytes = 10 << 20

// audit is the chat's audit log: a JSON lines file only this user can read,
// written as internal/appendfile writes it.
type audit struct {
	file appendfile.File
	mu   sync.Mutex
	now  func() time.Time
}

func openAudit(path string, now func() time.Time, warn func(string)) (*audit, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("audit log: %w", err)
	}
	f, created, err := appendfile.Open(path, auditName)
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
		file: appendfile.File{Path: path, Name: auditName, MaxBytes: defaultAuditMaxBytes},
		now:  now,
	}, nil
}

// auditName is what an error calls this file.
const auditName = "audit log"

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
	e.Client = readable(clip(e.Client, auditMaxField))
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	a.mu.Lock()
	defer a.mu.Unlock()
	return a.file.Append(line, sync)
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
