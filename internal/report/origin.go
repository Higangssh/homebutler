package report

import (
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/ledger"
)

// Origin is the action homebutler performed that a change came from, and what
// asked for it.
type Origin struct {
	// ActionID is the action's id in `homebutler actions --json`.
	ActionID  string     `json:"action_id"`
	Tool      string     `json:"tool"`
	StartedAt time.Time  `json:"started_at"`
	Via       ledger.Via `json:"via"`
	// ClaimedClient is what the MCP client said it was. Nothing verifies it.
	ClaimedClient string `json:"claimed_client,omitempty"`
	Rule          string `json:"rule,omitempty"`
	Remote        bool   `json:"remote,omitempty"`
}

func (o *Origin) String() string {
	return "by homebutler: " + o.Tool + " via " + ledger.Who(o.Via, o.ClaimedClient, o.Rule, o.Remote)
}

// The two places a run reads from, held so a test can answer for them.
var (
	readLedger = func() ([]ledger.Record, error) {
		h, err := ledger.Read(0)
		return h.Actions, err
	}
	runTimes = docker.ContainerRunTimes
)

// endSkew allows for docker's record of what a command did being stamped a
// moment after the command returned. Nothing is allowed before the start: what
// happened before an action was not done by it.
const endSkew = 500 * time.Millisecond

// addOrigins says which of a report's changes homebutler made itself. until is
// when this run began reading the machine.
//
// An origin is an action that succeeded, started after the snapshot this report
// compares against and ended before this run. It is a change's origin only when
// more than its name says so:
//
//   - state, to running: a docker_restart of that container, and the run going
//     now started while the restart ran.
//   - state, to exited: a docker_stop of it, and the run ended while the stop
//     ran.
//   - new or replaced: an install_app of the app whose container it is, and the
//     container was created while the install ran.
//   - gone: an install_uninstall or install_purge of that app, when it is the
//     only action on the app in the window. The container is not there to ask,
//     so two actions that could both have removed it are left as neither.
//
// The times are docker's own, which is what tells a container an agent
// restarted from one that crashed an hour after and came back by itself. When
// two actions ran at once and both cover the time, neither is named, and one
// that failed or never ended counts there: it may still have done it. A change
// that matches nothing is left without an origin, which says nothing about who
// made it.
func addOrigins(r *Report, prev, snap *Snapshot, until time.Time) {
	if prev == nil || len(r.changes) != len(r.NotableChanges) {
		return
	}
	since, err := time.Parse(time.RFC3339, prev.Timestamp)
	if err != nil {
		return
	}
	about := false
	for _, c := range r.changes {
		about = about || c.noun == nounContainers && c.Kind != kindSkipped
	}
	if !about {
		return
	}
	records, err := readLedger()
	if err != nil {
		r.Warnings = append(r.Warnings, "the action ledger could not be read, so no change says whether homebutler made it: "+err.Error())
		return
	}
	var acted []ledger.Record
	for _, a := range records {
		if a.StartedAt.After(since) && a.StartedAt.Before(until) {
			acted = append(acted, a)
		}
	}
	if len(acted) == 0 {
		return
	}

	containers := indexContainers(snap.Containers)
	candidates := make([][]ledger.Record, len(r.changes))
	var ask []string
	for i, c := range r.changes {
		if c.noun != nounContainers {
			continue
		}
		candidates[i] = candidatesFor(c, containers[c.Subject], acted)
		if len(candidates[i]) > 0 && c.Kind != kindGone {
			ask = append(ask, containers[c.Subject].ID)
		}
	}
	times := map[string]docker.RunTimes{}
	if len(ask) > 0 {
		times = runTimes(ask)
	}
	for i, c := range r.changes {
		var made *ledger.Record
		switch {
		case len(candidates[i]) == 0:
			continue
		case c.Kind == kindGone:
			if len(candidates[i]) == 1 {
				made = &candidates[i][0]
			}
		default:
			made = covering(candidates[i], happenedAt(c, containers[c.Subject], times))
		}
		if made == nil || made.Tool == "install_app" && c.Kind == kindGone ||
			made.Result != ledger.ResultOK || made.EndedAt == nil || made.EndedAt.After(until) {
			continue
		}
		o := &Origin{
			ActionID: made.ID, Tool: made.Tool, StartedAt: made.StartedAt, Via: made.Via,
			ClaimedClient: made.ClaimedClient, Rule: made.Rule, Remote: made.Remote,
		}
		r.changes[i].origin, r.NotableChanges[i].Origin = o, o
	}
}

// candidatesFor is the actions that act on what changed and cause changes of
// its kind. For a container that is gone it is every action on its app, since
// how many there were is what decides.
func candidatesFor(c Change, now docker.Container, acted []ledger.Record) []ledger.Record {
	var out []ledger.Record
	for _, a := range acted {
		match := false
		switch c.Kind {
		case kindState:
			match = namesContainer(a.Target, now) &&
				(a.Tool == "docker_restart" && now.State == "running" || a.Tool == "docker_stop" && now.State == "exited")
		case kindNew, kindReplaced:
			match = a.Tool == "install_app" && appContainer(a.Target) == c.Subject
		case kindGone:
			switch a.Tool {
			case "install_app", "install_uninstall", "install_purge":
				match = appContainer(a.Target) == c.Subject
			}
		}
		if match {
			out = append(out, a)
		}
	}
	return out
}

// namesContainer is whether what an action was given names this container: its
// name, or an ID at least as long as the one docker ps prints.
func namesContainer(target string, c docker.Container) bool {
	return target == c.Name || c.ID != "" && strings.HasPrefix(target, shortID(c.ID))
}

func appContainer(app string) string {
	a, ok := install.Registry[app]
	if !ok {
		return ""
	}
	return a.ContainerName()
}

// happenedAt is when docker says the change took place, or zero when it did
// not say.
func happenedAt(c Change, now docker.Container, times map[string]docker.RunTimes) time.Time {
	t := times[shortID(now.ID)]
	switch {
	case c.Kind != kindState:
		return t.Created
	case now.State == "running":
		return t.Started
	default:
		return t.Finished
	}
}

// covering is the one action that was running at a time; one that never ended
// may have been running at any time since. The allowance after
// an action's end is used only when none was, so an action that began within
// it of the last one's end is not taken for two.
func covering(actions []ledger.Record, at time.Time) *ledger.Record {
	if at.IsZero() {
		return nil
	}
	for _, skew := range []time.Duration{0, endSkew} {
		var found []*ledger.Record
		for i, a := range actions {
			if !at.Before(a.StartedAt) && (a.EndedAt == nil || !at.After(a.EndedAt.Add(skew))) {
				found = append(found, &actions[i])
			}
		}
		if len(found) > 0 {
			if len(found) == 1 {
				return found[0]
			}
			return nil
		}
	}
	return nil
}
