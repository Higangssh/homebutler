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
	// or its process was killed. Neither is known to have failed.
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
	// Remote is that another homebutler sent this action here with --server.
	Remote bool   `json:"remote,omitempty"`
	Result Result `json:"result"`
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
	// Held so a rotation cannot happen between the two files. Opened without
	// creating it: reading writes nothing. Without the lock, in a directory
	// this user cannot lock in, the read goes ahead.
	if release, err := lock(dir, os.O_RDWR); err == nil {
		defer release()
	}
	h := History{Actions: []Record{}}
	at := map[string]int{}
	for _, name := range []string{fileName + ".1", fileName} {
		bad, err := readFile(filepath.Join(dir, name), func(e event) {
			switch e.Event {
			case eventBegin:
				at[e.ID] = len(h.Actions)
				h.Actions = append(h.Actions, Record{
					ID: e.ID, StartedAt: e.Time, Tool: e.Tool, Target: e.Target, Args: e.Args,
					Via: e.Via, ClaimedClient: e.ClaimedClient, Rule: e.Rule, Remote: e.Remote,
					Result: ResultUnfinished,
				})
			case eventEnd:
				// An end whose beginning has been rotated away says nothing on
				// its own.
				if i, ok := at[e.ID]; ok {
					ended := e.Time
					h.Actions[i].EndedAt, h.Actions[i].Result = &ended, e.Result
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

func readFile(path string, each func(event)) (bad int, err error) {
	f, err := appendfile.OpenNoFollow(path, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil {
		return 0, err
	} else if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("%s is not a regular file", path)
	}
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

// Who is an origin in words, with a client's name marked as its own claim.
func (r Record) Who() string { return Who(r.Via, r.ClaimedClient, r.Rule, r.Remote) }

// Who is Record.Who for the parts on their own.
func Who(via Via, claimedClient, rule string, remote bool) string {
	s := string(via)
	if rule != "" {
		s += fmt.Sprintf(" %q", rule)
	}
	if remote {
		s += ", sent from another server"
	}
	if claimedClient != "" {
		s += fmt.Sprintf(" (client says it is %q)", claimedClient)
	}
	return s
}
