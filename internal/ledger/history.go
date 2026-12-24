package ledger

import (
	"bufio"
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

	"github.com/Higangssh/homebutler/internal/appendfile"
)

// Result is how an action ended.
type Result string

const (
	// ResultOK is that homebutler's call succeeded. A Proxmox guest action is
	// ok once the task is accepted, and wake once the packet is sent.
	ResultOK     Result = "ok"
	ResultFailed Result = "failed"
	// ResultUnfinished is an action with no end written: it is still running,
	// its process was killed, or its end could not be written. It is not known
	// to have failed.
	ResultUnfinished Result = "unfinished"
)

// Results is every result.
func Results() []Result { return []Result{ResultOK, ResultFailed, ResultUnfinished} }

// Record is one action homebutler performed.
type Record struct {
	ID        string    `json:"id"`
	StartedAt time.Time `json:"started_at"`
	// EndedAt is absent for an unfinished action.
	EndedAt *time.Time `json:"ended_at,omitempty"`
	Tool    string     `json:"tool"`
	Target  string     `json:"target,omitempty"`
	// Args are the arguments known to be safe to write, not every argument.
	Args map[string]string `json:"args,omitempty"`
	Via  Via               `json:"via"`
	// ClaimedClient is what the MCP client said it was. Nothing verifies it.
	ClaimedClient string `json:"claimed_client,omitempty"`
	Rule          string `json:"rule,omitempty"`
	// ApprovedBy is the way a person approved the action before it ran, one
	// of Approvals and never who. When Remote is set it is what the server
	// that sent it said.
	ApprovedBy string `json:"approved_by,omitempty"`
	// Remote is that another homebutler sent this action here with --server.
	Remote bool   `json:"remote,omitempty"`
	Result Result `json:"result"`
	// Partial is that an ok action left a part out, as a restore does that was
	// refused some of the mounts in the archive.
	Partial bool `json:"partial,omitempty"`
	// Containers are the short IDs of the containers there when an action that
	// removes them began. It is for report, which has nothing left to ask
	// docker about once they are gone, and is not part of the answer.
	Containers []string `json:"-"`
}

// Outcome is how it ended, in words for a person.
func (r Record) Outcome() string {
	if r.Partial {
		return string(r.Result) + " (partial)"
	}
	return string(r.Result)
}

// History is what `homebutler actions --json` and actions_history answer with.
type History struct {
	// Actions are newest first.
	Actions []Record `json:"actions"`
	// Total is how many are recorded, before a limit.
	Total int `json:"total"`
	// UnreadableLines counts lines that could not be read as a record, each of
	// which may have been an action missing from the list.
	UnreadableLines int `json:"unreadable_lines,omitempty"`
}

// DefaultLimit is how many actions are shown unless asked for more.
const DefaultLimit = 20

// Read returns the newest limit actions, or all of them when limit is zero or
// less. No ledger yet is an empty history and not an error.
func Read(limit int) (History, error) {
	dir, err := Dir()
	if err != nil {
		return History{}, err
	}
	files, err := openFiles(dir)
	if err != nil {
		return History{}, fmt.Errorf("read the action ledger: %w", explain(dir, err))
	}
	defer closeAll(files)
	h := History{Actions: []Record{}}
	at := map[string]int{}
	for _, f := range files {
		bad, err := readLines(f, func(e event) {
			switch e.Event {
			case eventBegin:
				at[e.ID] = len(h.Actions)
				h.Actions = append(h.Actions, Record{
					ID: e.ID, StartedAt: e.Time, Tool: e.Tool, Target: e.Target, Args: e.Args,
					Via: e.Via, ClaimedClient: e.ClaimedClient, Rule: e.Rule,
					ApprovedBy: approval(e.ApprovedBy), Remote: e.Remote,
					Containers: e.Containers,
					Result:     ResultUnfinished,
				})
			case eventEnd:
				// An end whose beginning has been rotated away says nothing on
				// its own.
				if i, ok := at[e.ID]; ok {
					ended := e.Time
					h.Actions[i].EndedAt, h.Actions[i].Result, h.Actions[i].Partial = &ended, e.Result, e.Partial
				}
			}
		})
		if err != nil {
			return History{}, fmt.Errorf("read the action ledger: %w", err)
		}
		h.UnreadableLines += bad
	}
	// The order lines were written in, not the clock's, which can be set back.
	slices.Reverse(h.Actions)
	h.Total = len(h.Actions)
	if limit > 0 && len(h.Actions) > limit {
		h.Actions = h.Actions[:limit]
	}
	return h, nil
}

// openFiles opens what there is of the ledger, oldest first, each to be read
// as far as it is written now.
//
// The lock is held only for this: it is so that no rotation falls between the
// two opens. Reading ten thousand lines under it would keep an action waiting
// to be recorded, and a file already open is not affected by being renamed.
func openFiles(dir string) (files []*io.SectionReader, err error) {
	// Opened without creating it: reading writes nothing. Without the lock,
	// in a directory this user cannot lock in, the read goes ahead.
	if release, err := lock(dir, os.O_RDWR); err == nil {
		defer release()
	}
	for _, name := range []string{fileName + ".1", fileName} {
		path := filepath.Join(dir, name)
		f, err := appendfile.OpenNoFollow(path, os.O_RDONLY, 0)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			closeAll(files)
			return nil, fmt.Errorf("%s: %w", path, appendfile.OpenError(err, "action ledger"))
		}
		info, err := f.Stat()
		if err == nil && !info.Mode().IsRegular() {
			err = fmt.Errorf("%s is not a regular file", path)
		}
		if err != nil {
			_ = f.Close()
			closeAll(files)
			return nil, err
		}
		files = append(files, io.NewSectionReader(f, 0, info.Size()))
	}
	return files, nil
}

func closeAll(files []*io.SectionReader) {
	for _, s := range files {
		if r, _, _ := s.Outer(); r != nil {
			_ = r.(io.Closer).Close()
		}
	}
}

func readLines(f io.Reader, each func(event)) (bad int, err error) {
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var e event
			if json.Unmarshal(line, &e) != nil || e.ID == "" || e.Time.IsZero() || !valid(e) {
				bad++
			} else {
				each(e)
			}
		}
		if errors.Is(err, io.EOF) {
			return bad, nil
		}
		if err != nil {
			return bad, err
		}
	}
}

func valid(e event) bool {
	switch e.Event {
	case eventBegin:
		return e.Tool != "" && knownVia(e.Via)
	case eventEnd:
		return e.Result == ResultOK || e.Result == ResultFailed
	}
	return false
}

// Who is where an action came from, in words.
func (r Record) Who() string {
	return Origin{Via: r.Via, Client: r.ClaimedClient, Rule: r.Rule, ApprovedBy: r.ApprovedBy, Remote: r.Remote}.Who()
}

// Who is an origin in words, with what a client or another server says marked
// as its own claim, and quoted so that it cannot read as more than one.
func (o Origin) Who() string {
	approved := ""
	switch approval(o.ApprovedBy) {
	case "":
	case ApprovedOnTelegram:
		approved = "approved on telegram"
		if o.Remote {
			approved = `approved on "telegram"`
		}
	default:
		approved = "approved in a way this version does not know"
	}
	s := string(o.Via)
	if o.Rule != "" {
		s += fmt.Sprintf(" %q", o.Rule)
	}
	if o.Remote {
		s += ", sent from another server"
		if approved != "" {
			s += ", which says it was " + approved
		}
	}
	if o.Client != "" {
		s += fmt.Sprintf(" (client says it is %q)", o.Client)
	}
	if approved != "" && !o.Remote {
		s += ", " + approved
	}
	return s
}
