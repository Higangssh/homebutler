package alerts

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/filelock"
	"github.com/Higangssh/homebutler/internal/ledger"
)

func ruleLedger(t *testing.T) func() []ledger.Record {
	t.Helper()
	dir := t.TempDir()
	old := ledger.Dir
	t.Cleanup(func() { ledger.Dir = old })
	ledger.Dir = func() (string, error) { return dir, nil }
	return func() []ledger.Record {
		t.Helper()
		h, err := ledger.Read(0)
		if err != nil {
			t.Fatal(err)
		}
		return h.Actions
	}
}

// Each target of a restart is its own action with its own outcome, and one
// skipped while flapping was not restarted.
func TestARulesRestartIsRecordedPerTarget(t *testing.T) {
	actions := ruleLedger(t)
	old := statusRunner
	t.Cleanup(func() { statusRunner = old })
	statusRunner = func(_ string, args ...string) (string, error) {
		if strings.Contains(strings.Join(args, " "), "bad") {
			return "", errors.New("Job for bad.service failed")
		}
		return "", nil
	}
	ExecuteAction(Rule{Name: "units", Action: "restart", Kind: "systemd", Watch: []string{"good.service", "bad.service", "loop.service"}},
		fakeFlap{"loop.service": true})

	got := actions()
	if len(got) != 2 {
		t.Fatalf("%d records, want 2: %+v", len(got), got)
	}
	bad, good := got[0], got[1]
	if good.Target != "good.service" || good.Result != ledger.ResultOK || good.Tool != ledger.ToolSystemdRestart ||
		good.Via != ledger.ViaRule || good.Rule != "units" {
		t.Errorf("%+v", good)
	}
	if bad.Target != "bad.service" || bad.Result != ledger.ResultFailed {
		t.Errorf("%+v", bad)
	}
}

func TestARulesContainerRestartIsADockerRestart(t *testing.T) {
	actions := ruleLedger(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	ExecuteAction(Rule{Name: "web down", Action: "restart", Watch: []string{"web"}}, nil)
	if got := actions(); len(got) != 1 || got[0].Tool != "docker_restart" || got[0].Target != "web" || got[0].Rule != "web down" {
		t.Errorf("%+v", got)
	}
}

// A rule's command can hold a token, and its output anything. Neither is
// written.
func TestARulesCommandIsNeverWritten(t *testing.T) {
	actions := ruleLedger(t)
	ExecuteAction(Rule{Name: "hook", Action: "exec", Exec: "echo sekret-output; false # sekret-token"}, nil)
	ExecuteAction(Rule{Name: "refused", Action: "exec", Exec: "rm -rf /"}, nil)
	got := actions()
	if len(got) != 1 || got[0].Tool != ledger.ToolExec || got[0].Rule != "hook" || got[0].Result != ledger.ResultFailed {
		t.Errorf("%+v", got)
	}
	dir, _ := ledger.Dir()
	raw, err := os.ReadFile(filepath.Join(dir, "actions.jsonl"))
	if err != nil || strings.Contains(string(raw), "sekret") {
		t.Errorf("%v\n%s", err, raw)
	}
}

// The time a rule gives its command is the command's. While another process
// held the ledger's lock, a rule with a short timeout spent it all waiting and
// its command never ran.
func TestALedgerThatIsHeldDoesNotUseUpTheCommandsTimeout(t *testing.T) {
	ruleLedger(t)
	dir, _ := ledger.Dir()
	held, err := os.OpenFile(filepath.Join(dir, "actions.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	if err := filelock.Try(held); err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(t.TempDir(), "ran")
	res := ExecuteAction(Rule{Name: "hook", Action: "exec", Exec: "touch " + ran, Timeout: "1s"}, nil)
	if _, err := os.Stat(ran); err != nil || !res.Success {
		t.Errorf("the command did not run: %+v (%v)", res, err)
	}
}
