// Package ledger is the one local record of what homebutler did, whichever way
// it was asked: an agent over MCP, the chat, the dashboard, the command line,
// or an alert rule.
//
// An action is two lines in ~/.homebutler/actions/actions.jsonl, one written
// before it runs and one when it returns. A process killed in between leaves
// the first line alone, and the action reads as unfinished rather than as
// failed or done.
//
// The record is made where the request arrived, not in the docker or backup
// packages, because only the surface knows who asked. Each surface calls Begin
// immediately before the call that changes something, after every check that
// can still refuse it, so a call above --max-risk, without its confirmation or
// with an argument homebutler does not accept leaves nothing: it was not an
// action. One that names something that is not there is an action that failed.
//
// Arguments are copied from a list of names known to be safe, per tool, in
// tools.go. An error's text is never written: docker's output and an SSH
// failure can both quote something that should not be in a second file.
package ledger

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Higangssh/homebutler/internal/appendfile"
	"github.com/Higangssh/homebutler/internal/filelock"
)

const (
	fileName = "actions.jsonl"
	lockName = "actions.lock"
	// lockWait bounds how long an action waits for another process that is
	// writing. A line takes well under a millisecond; this is for a holder
	// that is stopped or on a disk that hangs, and the action it delays may be
	// the restart somebody needs now.
	lockWait = 2 * time.Second
	// maxValue and maxClient bound one argument and the client's name, in
	// characters.
	maxValue  = 200
	maxClient = 80
	// shortID is how much of a container's ID is kept, as docker ps shows it.
	shortID = 12
)

// maxBytes is where the file is rotated to actions.jsonl.1, about ten
// thousand actions. One old file is kept. A variable so a test can rotate.
var maxBytes int64 = 5 << 20

// Dir is where the ledger is kept. A test points it elsewhere.
var Dir = func() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".homebutler", "actions"), nil
}

// Warn is told about a record that could not be written. It goes to stderr,
// which is a log for a service and never part of an MCP or --json answer.
var Warn = func(msg string) { fmt.Fprintln(os.Stderr, "warning: "+msg) }

var now = time.Now

// tryLock is filelock.Try. A test answers for a file that cannot be locked.
var tryLock = filelock.Try

// event is one line of the file.
type event struct {
	ID    string    `json:"id"`
	Event string    `json:"event"` // begin or end
	Time  time.Time `json:"time"`

	// On a begin.
	Tool          string            `json:"tool,omitempty"`
	Target        string            `json:"target,omitempty"`
	Args          map[string]string `json:"args,omitempty"`
	Via           Via               `json:"via,omitempty"`
	ClaimedClient string            `json:"claimed_client,omitempty"`
	Rule          string            `json:"rule,omitempty"`
	ApprovedBy    string            `json:"approved_by,omitempty"`
	Remote        bool              `json:"remote,omitempty"`
	// Containers are the short IDs of the ones there when an action that
	// removes them began.
	Containers []string `json:"containers,omitempty"`

	// On an end.
	Result Result `json:"result,omitempty"`
	// Partial is that an ok one left a part out.
	Partial bool `json:"partial,omitempty"`
}

const (
	eventBegin = "begin"
	eventEnd   = "end"
)

// Action is one action being performed.
type Action struct{ id string }

// maxContainers is more than one app has.
const maxContainers = 32

// Begin records that tool is about to run for origin. args are the call's own;
// only the ones tools.go lists are written. containers are the IDs of the
// containers there now, for an action that removes them: afterwards there is
// nothing to ask, and report has to know that they were there to remove.
//
// A record that cannot be made is a warning and never a reason not to act: a
// full disk is when somebody most needs a restart to work. The chat keeps a
// stricter rule for its own audit log, which is a different file.
func Begin(origin Origin, tool string, args map[string]any, containers ...string) *Action {
	if _, skipped := exempt[tool]; skipped {
		return &Action{}
	}
	origin = origin.clean()
	target, kept := recorded(tool, args)
	var ids []string
	for _, id := range containers[:min(len(containers), maxContainers)] {
		ids = append(ids, id[:min(len(id), shortID)])
	}
	id := newID()
	err := write(event{
		ID: id, Event: eventBegin, Time: now().UTC(),
		Tool: tool, Target: target, Args: kept,
		Via: origin.Via, ClaimedClient: origin.Client, Rule: origin.Rule,
		ApprovedBy: origin.ApprovedBy, Remote: origin.Remote,
		Containers: ids,
	})
	if err != nil {
		Warn(fmt.Sprintf("%s runs without a record in the action ledger: %v", tool, err))
		// No end is written for a beginning that is not there.
		return &Action{}
	}
	return &Action{id: id}
}

// End records how the action came out.
func (a *Action) End(ok bool) { a.EndAs(ok, false) }

// EndAs is End for an action that can do a part of what it was asked for. That
// is still an ok one, as its exit code is.
func (a *Action) EndAs(ok, partial bool) {
	if a == nil || a.id == "" {
		return
	}
	result := ResultFailed
	if ok {
		result = ResultOK
	}
	if err := write(event{ID: a.id, Event: eventEnd, Time: now().UTC(), Result: result, Partial: ok && partial}); err != nil {
		Warn(fmt.Sprintf("the action ledger will show this action as unfinished, because its end could not be written: %v", err))
	}
	a.id = ""
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:]) // never fails since Go 1.24
	return hex.EncodeToString(b[:])
}

// write appends one line under a lock every process takes, so two of them
// rotating at once cannot rename over each other's old file.
func write(e event) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	dir, err := Dir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return explain(dir, err)
	}
	release, err := lock(dir, os.O_RDWR|os.O_CREATE)
	if err != nil {
		return explain(dir, err)
	}
	defer release()
	f := appendfile.File{Path: filepath.Join(dir, fileName), Name: "action ledger", MaxBytes: maxBytes}
	line = append(line, '\n')
	err = f.Append(line, false)
	if errors.Is(err, appendfile.ErrRotate) {
		// Windows does not rename a file somebody is reading. A file a little
		// past its size is better than an action missing from it, and the next
		// one rotates.
		f.MaxBytes = math.MaxInt64
		err = f.Append(line, false)
	}
	return explain(dir, err)
}

// explain adds whose the ledger is, and the command that puts it right, to an
// error about permission. One run with sudo that keeps this HOME is enough to
// leave a directory or a file here that this user cannot open, and every
// action after it would go unrecorded with nothing said about why.
func explain(dir string, err error) error {
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	if hint := remedy(dir); hint != "" {
		return fmt.Errorf("%w; %s", err, hint)
	}
	return err
}

// lock waits for another process that is writing. It does not wait on a file
// that cannot be locked at all: no process holds that one, and every action
// would be delayed for nothing.
func lock(dir string, flag int) (release func(), err error) {
	f, err := appendfile.OpenNoFollow(filepath.Join(dir, lockName), flag, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(lockWait)
	for {
		if err = tryLock(f); err == nil {
			return func() {
				filelock.Unlock(f)
				_ = f.Close()
			}, nil
		}
		if !filelock.Held(err) {
			_ = f.Close()
			return nil, fmt.Errorf("%s cannot be locked: %w", f.Name(), err)
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("another process has held %s for %s: %w", lockName, lockWait, err)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// clean makes s one short printable line: what an agent, a client or a config
// file supplied is shown to a person and to other agents, and must not be able
// to break the line it is on or reorder it.
func clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return '?'
		}
		return r
	}, strings.TrimSpace(s))
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max-1]) + "…"
	}
	return s
}

// text is an argument as the ledger writes it: a string, a number or a
// boolean. Anything else, such as a list or an object, is not written.
func text(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return clean(t, maxValue), t != ""
	case bool:
		return strconv.FormatBool(t), true
	case int:
		return strconv.Itoa(t), true
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	}
	return "", false
}
