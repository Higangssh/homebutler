package chat

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Decision is what happened to one request. The words are written to the
// audit log, so they are a vocabulary someone may grep for.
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
	// DecisionApproved ran because the person who asked pressed Approve, or
	// for a destructive call, is the first of its two presses.
	DecisionApproved Decision = "approved"
	DecisionDeclined Decision = "declined"
	// DecisionExpired was proposed and left unanswered past its lifetime.
	DecisionExpired Decision = "expired"
)

// Entry is one line of the audit log.
type Entry struct {
	Time     string          `json:"time"`
	UserID   int64           `json:"user_id"`
	ChatID   int64           `json:"chat_id,omitempty"`
	Command  string          `json:"command,omitempty"`
	Tool     string          `json:"tool,omitempty"`
	Args     json.RawMessage `json:"args,omitempty"`
	Risk     string          `json:"risk,omitempty"`
	Decision Decision        `json:"decision"`
	Approval string          `json:"approval,omitempty"`
	Result   string          `json:"result,omitempty"`
	Error    string          `json:"error,omitempty"`
}

// auditMaxField bounds the free text in one entry. A stranger's message is
// written here too, and an entry is a record of what happened rather than a
// copy of what was said or returned.
const auditMaxField = 300

// audit appends to a JSON lines file only this user can read. Each entry is
// opened, written and closed: an O_APPEND write of one line is atomic for
// lines this short, so two processes sharing the file — watch start and a
// homebutler chat started by hand — interleave whole lines rather than
// pieces of them, and a rotated file is picked up on the next entry.
type audit struct {
	path string
	mu   sync.Mutex
	now  func() time.Time
}

func openAudit(path string, now func() time.Time) (*audit, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("audit log: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("audit log: %w", err)
	}
	defer func() { _ = f.Close() }()
	// A file that already existed keeps its mode through OpenFile. Who asked
	// for what on this server is not for every account on it to read.
	if err := f.Chmod(0o600); err != nil {
		return nil, fmt.Errorf("audit log: %w", err)
	}
	return &audit{path: path, now: now}, nil
}

func (a *audit) write(e Entry) error {
	e.Time = a.now().UTC().Format(time.RFC3339Nano)
	e.Command = clip(e.Command, auditMaxField)
	e.Result = clip(e.Result, auditMaxField)
	e.Error = clip(e.Error, auditMaxField)
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	a.mu.Lock()
	defer a.mu.Unlock()
	f, err := os.OpenFile(a.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(line)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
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
