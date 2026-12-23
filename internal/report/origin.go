package report

import (
	"slices"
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
	// ApprovedBy is the way a person approved it. With Remote, it is what the
	// server that sent the action said.
	ApprovedBy string `json:"approved_by,omitempty"`
	Remote     bool   `json:"remote,omitempty"`
}

func (o *Origin) String() string {
	who := ledger.Origin{Via: o.Via, Client: o.ClaimedClient, Rule: o.Rule, ApprovedBy: o.ApprovedBy, Remote: o.Remote}
	return "by homebutler: " + o.Tool + " via " + who.Who()
}

// The two places a run reads from, held so a test can answer for them.
var (
	readLedger = func() ([]ledger.Record, error) {
		h, err := ledger.Read(0)
		return h.Actions, err
	}
	runTimes = docker.ContainerRunTimes
)

// addOrigins says which of a report's changes homebutler made itself. until is
// when this run began reading the machine.
//
// An origin is an action that succeeded, started after the snapshot this report
// compares against and ended before this run. It is a change's origin only when
// more than its name says so:
//
//   - state, to running: a docker_restart of that container, the run going now
//     started while the restart ran, and the run before it had ended by then. A
//     run that ended during the restart was going when it arrived, so something
//     else had already brought the container back.
//   - state, to exited: a docker_stop of it, and the run ended while the stop
//     ran.
//   - new or replaced: an install_app of the app whose container it is, and the
//     container was created while the install ran. For replaced, an
//     install_update or update_revert as well.
//   - gone: an install_uninstall or install_purge that found this very
//     container there when it began, by ID. Either succeeds on an app whose
//     container somebody else has already removed, and then finds none.
//
// The times are docker's own, which is what tells a container an agent
// restarted from one that crashed an hour after and came back by itself. They
// are held to the action's own beginning and end with no allowance: docker
// stamps a start, a stop and a create before its command returns, by 29 ms or
// more in the 37 measured, so a stamp after the end is somebody else's.
//
// That is as far as docker's times reach. Somebody who kills a container while
// homebutler's stop is still waiting for it to exit ends it inside the action,
// and the action is named: it had asked for the same thing.
//
// When two actions ran at once and either could have done it, neither is
// named, and one that failed or never ended counts there: it may still have
// done it. A change that matches nothing is left without an origin, which says
// nothing about who made it.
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

	before, containers := indexContainers(prev.Containers), indexContainers(snap.Containers)
	candidates := make([][]ledger.Record, len(r.changes))
	var ask []string
	for i, c := range r.changes {
		if c.noun != nounContainers {
			continue
		}
		candidates[i] = candidatesFor(c, before[c.Subject], containers[c.Subject], acted)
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
			made = lastAlone(candidates[i])
		default:
			t := times[shortID(containers[c.Subject].ID)]
			made = covering(candidates[i], happenedAt(c, containers[c.Subject], t))
			if made != nil && made.Tool == "docker_restart" && t.Finished.After(made.StartedAt) {
				made = nil
			}
		}
		if made == nil || made.Result != ledger.ResultOK || made.EndedAt == nil || made.EndedAt.After(until) {
			continue
		}
		o := &Origin{
			ActionID: made.ID, Tool: made.Tool, StartedAt: made.StartedAt, Via: made.Via,
			ClaimedClient: made.ClaimedClient, Rule: made.Rule, ApprovedBy: made.ApprovedBy, Remote: made.Remote,
		}
		r.changes[i].origin, r.NotableChanges[i].Origin = o, o
	}
}

// candidatesFor is the actions that act on what changed and cause changes of
// its kind.
func candidatesFor(c Change, before, now docker.Container, acted []ledger.Record) []ledger.Record {
	var out []ledger.Record
	for _, a := range acted {
		match := false
		switch c.Kind {
		case kindState:
			match = namesContainer(a.Target, now) &&
				(a.Tool == "docker_restart" && now.State == "running" || a.Tool == "docker_stop" && now.State == "exited")
		case kindNew, kindReplaced:
			match = (a.Tool == "install_app" || (a.Tool == "install_update" || a.Tool == ledger.ToolUpdateRevert) && c.Kind == kindReplaced) && appContainer(a.Target) == c.Subject
		case kindGone:
			match = before.ID != "" && slices.Contains(a.Containers, shortID(before.ID))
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
func happenedAt(c Change, now docker.Container, t docker.RunTimes) time.Time {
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
// may have been running at any time since.
func covering(actions []ledger.Record, at time.Time) *ledger.Record {
	if at.IsZero() {
		return nil
	}
	var found *ledger.Record
	for i, a := range actions {
		if at.Before(a.StartedAt) || a.EndedAt != nil && at.After(*a.EndedAt) {
			continue
		}
		if found != nil {
			return nil
		}
		found = &actions[i]
	}
	return found
}

// lastAlone is the action that removed a container, of those that found it
// there: the last to begin, since it was still there then, unless another was
// running at the same time. actions are newest first, as the ledger reads.
func lastAlone(actions []ledger.Record) *ledger.Record {
	last := &actions[0]
	for _, a := range actions[1:] {
		if a.EndedAt == nil || a.EndedAt.After(last.StartedAt) {
			return nil
		}
	}
	return last
}
