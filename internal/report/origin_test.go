package report

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/ledger"
)

var noon = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

// at is a moment so many seconds after the previous snapshot, which is noon.
// The run that reports is at 100.
func at(seconds float64) time.Time {
	return noon.Add(time.Duration(seconds * float64(time.Second)))
}

func acted(id, tool, target string, from, to float64) ledger.Record {
	end := at(to)
	return ledger.Record{ID: id, Tool: tool, Target: target, StartedAt: at(from), EndedAt: &end, Via: ledger.ViaMCP, ClaimedClient: "agent 1", Result: ledger.ResultOK}
}

// removing is an uninstall that found these containers when it began.
func removing(id string, from, to float64, containers ...string) ledger.Record {
	a := acted(id, "install_uninstall", "uptime-kuma", from, to)
	a.Containers = containers
	return a
}

func altered(a ledger.Record, change func(*ledger.Record)) ledger.Record {
	change(&a)
	return a
}

const webID = "7d4a91f0aa11"

func web(state string) docker.Container {
	return docker.Container{ID: webID, Name: "web", Image: "nginx:1", State: state}
}

// kuma is the container install_app uptime-kuma makes.
func kuma(id string) docker.Container {
	return docker.Container{ID: id, Name: "uptime-kuma", Image: "louislam/uptime-kuma:1", State: "running"}
}

func list(c ...docker.Container) []docker.Container { return c }

func TestAChangeIsAttributedOnlyWhenTheActionReallyMadeIt(t *testing.T) {
	stopped, running := list(web("exited")), list(web("running"))
	started := func(s float64) docker.RunTimes { return docker.RunTimes{Started: at(s)} }
	finished := func(s float64) docker.RunTimes { return docker.RunTimes{Finished: at(s)} }
	created := func(s float64) docker.RunTimes { return docker.RunTimes{Created: at(s)} }
	restart := acted("r", "docker_restart", "web", 10, 12)

	for name, c := range map[string]struct {
		prev, now []docker.Container
		times     docker.RunTimes
		actions   []ledger.Record
		want      string
	}{
		"a restart that started it":      {stopped, running, started(11), []ledger.Record{restart}, "r"},
		"a restart given its ID":         {stopped, running, started(11), []ledger.Record{acted("r", "docker_restart", webID+"ff00", 10, 12)}, "r"},
		"a stop that stopped it":         {running, stopped, finished(11), []ledger.Record{acted("s", "docker_stop", "web", 10, 12)}, "s"},
		"a restart of one never started": {list(web("created")), running, started(11), []ledger.Record{restart}, "r"},
		"one that had ended long before": {stopped, running, docker.RunTimes{Finished: at(-50), Started: at(11)}, []ledger.Record{restart}, "r"},
		"an install that made it":        {nil, list(kuma("aaaaaaaaaaaa")), created(11), []ledger.Record{acted("i", "install_app", "uptime-kuma", 10, 30)}, "i"},
		"going back from an update":      {list(kuma("aaaaaaaaaaaa")), list(kuma("bbbbbbbbbbbb")), created(20), []ledger.Record{acted("u", "update_revert", "uptime-kuma", 10, 70)}, "u"},
		"an update that replaced it":     {list(kuma("aaaaaaaaaaaa")), list(kuma("bbbbbbbbbbbb")), created(20), []ledger.Record{acted("u", "install_update", "uptime-kuma", 10, 70)}, "u"},
		"an install that replaced it":    {list(kuma("aaaaaaaaaaaa")), list(kuma("bbbbbbbbbbbb")), created(11), []ledger.Record{acted("i", "install_app", "uptime-kuma", 10, 30)}, "i"},
		"an uninstall that removed it":   {list(kuma("aaaaaaaaaaaa")), nil, docker.RunTimes{}, []ledger.Record{removing("u", 10, 12, "aaaaaaaaaaaa")}, "u"},
		"an uninstall that failed, then one that worked": {list(kuma("aaaaaaaaaaaa")), nil, docker.RunTimes{}, []ledger.Record{
			removing("u2", 20, 22, "aaaaaaaaaaaa"),
			altered(removing("u", 10, 12, "aaaaaaaaaaaa"), func(a *ledger.Record) { a.Result = ledger.ResultFailed }),
		}, "u2"},
		"of two restarts, the one that covers": {stopped, running, started(41), []ledger.Record{acted("later", "docker_restart", "web", 40, 42), restart}, "later"},

		"started again by something else later": {stopped, running, started(60), []ledger.Record{restart}, ""},
		"started just after the command ended":  {stopped, running, started(12.03), []ledger.Record{restart}, ""},
		"stopped just after the command ended":  {running, stopped, finished(12.03), []ledger.Record{acted("s", "docker_stop", "web", 10, 12)}, ""},
		"already running when restarted":        {stopped, running, docker.RunTimes{Finished: at(10.5), Started: at(11)}, []ledger.Record{restart}, ""},
		"started before the action":             {stopped, running, started(9.9), []ledger.Record{restart}, ""},
		"docker does not say when":              {stopped, running, docker.RunTimes{}, []ledger.Record{restart}, ""},
		"another container":                     {stopped, running, started(11), []ledger.Record{acted("r", "docker_restart", "web2", 10, 12)}, ""},
		"the wrong kind of action":              {stopped, running, started(11), []ledger.Record{acted("s", "docker_stop", "web", 10, 12)}, ""},
		"stopped, and only ever restarted":      {running, stopped, finished(11), []ledger.Record{restart}, ""},
		"before the previous snapshot":          {stopped, running, started(-4), []ledger.Record{acted("r", "docker_restart", "web", -5, -3)}, ""},
		"still running when this run began":     {stopped, running, started(99.5), []ledger.Record{acted("r", "docker_restart", "web", 99, 101)}, ""},
		"it failed":                             {stopped, running, started(11), []ledger.Record{altered(restart, func(a *ledger.Record) { a.Result = ledger.ResultFailed })}, ""},
		"it never ended": {stopped, running, started(11), []ledger.Record{altered(restart, func(a *ledger.Record) {
			a.Result, a.EndedAt = ledger.ResultUnfinished, nil
		})}, ""},
		"two at once": {stopped, running, started(11), []ledger.Record{restart, acted("r2", "docker_restart", "web", 10.5, 12.5)}, ""},
		"one at once that never ended": {stopped, running, started(11), []ledger.Record{restart, altered(acted("r2", "docker_restart", "web", 5, 6), func(a *ledger.Record) {
			a.Result, a.EndedAt = ledger.ResultUnfinished, nil
		})}, ""},
		"already gone when the purge ran":   {list(kuma("aaaaaaaaaaaa")), nil, docker.RunTimes{}, []ledger.Record{removing("u", 10, 12)}, ""},
		"the purge found another container": {list(kuma("aaaaaaaaaaaa")), nil, docker.RunTimes{}, []ledger.Record{removing("u", 10, 12, "bbbbbbbbbbbb")}, ""},
		"two uninstalls at once": {list(kuma("aaaaaaaaaaaa")), nil, docker.RunTimes{}, []ledger.Record{
			removing("u2", 11, 13, "aaaaaaaaaaaa"), removing("u", 10, 12, "aaaaaaaaaaaa")}, ""},
		"gone after an install":   {list(kuma("aaaaaaaaaaaa")), nil, docker.RunTimes{}, []ledger.Record{acted("i", "install_app", "uptime-kuma", 10, 12)}, ""},
		"gone after only a stop":  {list(web("running")), nil, docker.RunTimes{}, []ledger.Record{acted("s", "docker_stop", "web", 10, 12)}, ""},
		"recreated after restart": {list(web("running")), list(docker.Container{ID: "bbbbbbbbbbbb", Name: "web", Image: "nginx:1", State: "running"}), created(11), []ledger.Record{restart}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := reportWith(t, c.prev, c.now, c.times, c.actions, nil)
			if len(r.NotableChanges) != 1 {
				t.Fatalf("changes %+v", r.NotableChanges)
			}
			got := ""
			if o := r.NotableChanges[0].Origin; o != nil {
				got = o.ActionID
			}
			if got != c.want {
				t.Errorf("origin %q, want %q", got, c.want)
			}
		})
	}
}

// reportWith is what Run makes of the two states, with a ledger and a docker
// that answer as given.
func reportWith(t *testing.T, prev, now []docker.Container, times docker.RunTimes, actions []ledger.Record, ledgerErr error) *Report {
	t.Helper()
	oldLedger, oldTimes := readLedger, runTimes
	t.Cleanup(func() { readLedger, runTimes = oldLedger, oldTimes })
	readLedger = func() ([]ledger.Record, error) { return actions, ledgerErr }
	runTimes = func(ids []string) map[string]docker.RunTimes {
		out := map[string]docker.RunTimes{}
		for _, id := range ids {
			out[shortID(id)] = times
		}
		return out
	}
	before, after := snapshotWith(prev, nil), snapshotWith(now, nil)
	before.Timestamp, after.Timestamp = noon.Format(time.RFC3339), at(100).Format(time.RFC3339)
	r := buildReport(after, before)
	addOrigins(r, before, after, at(100))
	return r
}

// The origin is beside the text, never in it, and a client's name is marked as
// its own claim.
func TestTheOriginIsAFieldOfItsOwn(t *testing.T) {
	actions := []ledger.Record{acted("r", "docker_restart", "web", 10, 12)}
	r := reportWith(t, list(web("exited")), list(web("running")), docker.RunTimes{Started: at(11)}, actions, nil)
	bare := reportWith(t, list(web("exited")), list(web("running")), docker.RunTimes{}, nil, nil)
	if r.NotableChanges[0].Text != bare.NotableChanges[0].Text {
		t.Errorf("the text moved: %q, was %q", r.NotableChanges[0].Text, bare.NotableChanges[0].Text)
	}
	b, _ := json.Marshal(r.NotableChanges[0])
	want := `"origin":{"action_id":"r","tool":"docker_restart","started_at":"2026-12-22T12:00:10Z","via":"mcp","claimed_client":"agent 1"}`
	if !strings.Contains(string(b), want) {
		t.Errorf("%s\nwant %s", b, want)
	}
	if b, _ := json.Marshal(bare.NotableChanges[0]); strings.Contains(string(b), "origin") {
		t.Errorf("a change with no origin says %s", b)
	}
	if s := FormatHuman(r); !strings.Contains(s, `(by homebutler: docker_restart via mcp (client says it is "agent 1"))`) {
		t.Errorf("the printed report does not say it:\n%s", s)
	}
}

func TestTheOriginSaysHowTheActionWasApproved(t *testing.T) {
	action := acted("r", "docker_restart", "web", 10, 12)
	action.ApprovedBy = "telegram"
	r := reportWith(t, list(web("exited")), list(web("running")), docker.RunTimes{Started: at(11)}, []ledger.Record{action}, nil)
	if o := r.NotableChanges[0].Origin; o == nil || o.ApprovedBy != "telegram" {
		t.Errorf("origin %+v", o)
	}
	if s := FormatHuman(r); !strings.Contains(s, `(by homebutler: docker_restart via mcp (client says it is "agent 1"), approved on telegram)`) {
		t.Errorf("the printed report does not say it:\n%s", s)
	}
}

func TestALedgerThatCannotBeReadIsAWarning(t *testing.T) {
	r := reportWith(t, list(web("exited")), list(web("running")), docker.RunTimes{Started: at(11)}, nil, errors.New("permission denied"))
	if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "action ledger") || r.NotableChanges[0].Origin != nil {
		t.Errorf("%q %+v", r.Warnings, r.NotableChanges)
	}
}

// Through Run, with snapshots on disk: the first is written by an earlier
// release as far as this knows, since a snapshot says nothing about actions.
func TestRunAttributesAgainstTheSavedSnapshot(t *testing.T) {
	dir := t.TempDir()
	if _, err := Run(nil, fakeFuncs(list(web("exited")), nil), Options{SnapshotDir: dir, Keep: 5}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // the snapshot is stamped to the second
	start := time.Now()
	end := start.Add(time.Millisecond)
	oldLedger, oldTimes := readLedger, runTimes
	t.Cleanup(func() { readLedger, runTimes = oldLedger, oldTimes })
	readLedger = func() ([]ledger.Record, error) {
		return []ledger.Record{{ID: "r", Tool: "docker_restart", Target: "web", StartedAt: start, EndedAt: &end, Via: ledger.ViaCLI, Result: ledger.ResultOK}}, nil
	}
	runTimes = func([]string) map[string]docker.RunTimes {
		return map[string]docker.RunTimes{webID: {Started: start}}
	}
	time.Sleep(5 * time.Millisecond)
	r, err := Run(nil, fakeFuncs(list(web("running")), nil), Options{SnapshotDir: dir, Keep: 5})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range r.NotableChanges {
		if c.Target == "web" && c.Origin != nil && c.Origin.ActionID == "r" {
			return
		}
	}
	t.Errorf("no origin in %+v", r.NotableChanges)
}
