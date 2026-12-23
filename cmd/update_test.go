package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/Higangssh/homebutler/internal/update"
)

// runUpdate runs the command against an update that ends as r, and returns what
// it printed and the status the process would leave with.
func runUpdate(t *testing.T, r update.Result, args ...string) (out string, code int, opts update.Options) {
	t.Helper()
	oldRun, oldOut, oldJSON := updateApp, os.Stdout, jsonOutput
	defer func() { updateApp, os.Stdout, jsonOutput = oldRun, oldOut, oldJSON }()
	updateApp = func(_ context.Context, app string, o update.Options) update.Result {
		opts, r.App = o, app
		if o.Begin != nil && r.Status != update.Refused {
			o.Begin()
		}
		return r
	}
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = write
	cmd := newUpdateCmd()
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs(args)
	err = cmd.Execute()
	write.Close()
	data, _ := io.ReadAll(read)
	return string(data), ExitCode(err), opts
}

func TestAnUpdateLeavesWithTheStatusItEndedIn(t *testing.T) {
	for status, want := range map[update.Status]struct {
		code   int
		result ledger.Result
	}{
		update.Unchanged:      {0, ledger.ResultOK},
		update.Updated:        {0, ledger.ResultOK},
		update.Refused:        {2, ""},
		update.NotUpdated:     {3, ledger.ResultFailed},
		update.RolledBack:     {4, ledger.ResultFailed},
		update.RollbackFailed: {5, ledger.ResultFailed},
	} {
		t.Setenv("HOME", t.TempDir())
		_, code, _ := runUpdate(t, update.Result{Status: status, Reason: "why", Next: "do"}, "vaultwarden")
		if code != want.code {
			t.Errorf("%s exits %d, want %d", status, code, want.code)
		}
		h, err := ledger.Read(0)
		if err != nil {
			t.Fatal(err)
		}
		var got ledger.Result
		if len(h.Actions) == 1 && h.Actions[0].Tool == "install_update" && h.Actions[0].Target == "vaultwarden" {
			got = h.Actions[0].Result
		}
		if got != want.result {
			t.Errorf("%s is recorded as %+v, want %q", status, h.Actions, want.result)
		}
	}
	t.Setenv("HOME", t.TempDir())
	_, code, opts := runUpdate(t, update.Result{Status: update.Available}, "vaultwarden", "--dry-run", "--wait", "3m")
	if code != 0 || !opts.DryRun || opts.Wait != 3*time.Minute {
		t.Errorf("exit %d, %+v", code, opts)
	}
	if h, _ := ledger.Read(0); len(h.Actions) != 0 {
		t.Errorf("a dry run is recorded: %+v", h.Actions)
	}
	if _, _, opts = runUpdate(t, update.Result{Status: update.RolledBack}, "vaultwarden", "--undo"); !opts.Undo {
		t.Errorf("--undo is not passed on: %+v", opts)
	}
	for _, args := range [][]string{{}, {"a", "b"}, {"a", "--undo", "--dry-run"}, {"a", "--wait", "-1m"}, {"a", "--nope"}} {
		if _, code, _ := runUpdate(t, update.Result{Status: update.Updated}, args...); code != 1 {
			t.Errorf("%v exits %d, want 1", args, code)
		}
	}
}

// docker's own exit status is in many errors, and is not homebutler's.
func TestOnlyAnExitErrorSetsTheStatus(t *testing.T) {
	err := exec.Command("sh", "-c", "exit 5").Run()
	if got := ExitCode(fmt.Errorf("docker: %w", err)); got != 1 {
		t.Errorf("exit %d", got)
	}
	if got := ExitCode(fmt.Errorf("x: %w", &ExitError{4, errors.New("y")})); got != 4 {
		t.Errorf("exit %d", got)
	}
}

func TestTheUpdateIsSaidInWords(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	service := []update.Image{{Service: "web", Image: "a/web:latest", Before: "sha256:" + strings.Repeat("a", 64), BeforeVersion: "1.0", After: "sha256:" + strings.Repeat("b", 64), AfterVersion: "2.0"}}
	for name, c := range map[string]struct {
		r    update.Result
		want []string
		not  []string
	}{
		"updated": {update.Result{Status: update.Updated, Running: update.New, Services: service, DownSeconds: 75, Snapshot: "/s", SnapshotBytes: 3 << 20},
			[]string{"was updated", "was 1.0 (sha256:aaaaaaaaaaaa)", "now 2.0 (sha256:bbbbbbbbbbbb)", "down for 1m15s", "does not show that everything", "/s"}, []string{"Next:"}},
		"available": {update.Result{Status: update.Available, Running: update.Old, Services: service}, []string{"another image", "runs 1.0", "new  2.0", "homebutler update web", "Nothing was pulled"}, []string{"was updated"}},
		"refused":   {update.Result{Status: update.Refused, Reason: "why", Next: "do that"}, []string{"nothing was changed", "why", "do that"}, nil},
		"left to the person": {update.Result{Status: update.Refused, Running: update.None, Reason: "why", Recovered: "It had not ended."},
			[]string{"It had not ended.", "still to be finished or undone. It is down."}, []string{"nothing was changed", "was not updated"}},
		"not updated": {update.Result{Status: update.NotUpdated, Running: update.Old, Reason: "why", Next: "do that"}, []string{"The version it had runs", "It was not stopped", "do that"}, nil},
		"not updated, and down": {update.Result{Status: update.NotUpdated, Running: update.None, Services: service, Reason: "something else stopped it"},
			[]string{"was not updated. It is down.", "had  1.0"}, []string{"runs", "It was not stopped"}},
		"rolled back": {update.Result{Status: update.RolledBack, Reason: "why", Next: "do that", Kept: "/k", SnapshotAt: at, FailedAt: at.Add(time.Minute), DownSeconds: 9, EarlierKept: []string{"/earlier"}},
			[]string{"The old version runs again", "2026-01-02 03:04:05 to 2026-01-02 03:05:05 is not in the live data", "/k", "/earlier", "away for 9s"}, []string{"did not work"}},
		"failed": {update.Result{Status: update.RollbackFailed, Running: update.None, Services: service, Reason: "why", Next: "do that"}, []string{"needs you. It is down.", "had  1.0", "do that"}, []string{"answers its health check"}},
	} {
		c.r.App = "web"
		text := updateText(c.r, update.Options{DryRun: c.r.Status == update.Available})
		for _, s := range c.want {
			if !strings.Contains(text, s) {
				t.Errorf("%s does not say %q:\n%s", name, s, text)
			}
		}
		for _, s := range c.not {
			if strings.Contains(text, s) {
				t.Errorf("%s says %q:\n%s", name, s, text)
			}
		}
	}
}

func TestTheUpdateAsJSON(t *testing.T) {
	old := jsonOutput
	defer func() { jsonOutput = old }()
	t.Setenv("HOME", t.TempDir())
	jsonOutput = true
	oldRun, oldOut := updateApp, os.Stdout
	defer func() { updateApp, os.Stdout = oldRun, oldOut }()
	out, code, _ := runUpdate(t, update.Result{Status: update.RolledBack, Running: update.Old, Reason: "why"}, "web")
	var got struct {
		App, Status, Running, Reason string
		Services                     []any
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.App != "web" || got.Status != "rolled_back" || got.Services == nil || code != 4 {
		t.Errorf("exit %d, %v: %s", code, err, out)
	}
}

func TestTheProgressSaysWhichWayItGoes(t *testing.T) {
	var b bytes.Buffer
	step := updateProgress(&b)
	for _, s := range []update.State{update.Prepared, update.Stopping, update.Snapshotting, update.Stopping, update.State(update.NotUpdated)} {
		step(s)
	}
	if want := "Pulling the image. The app runs until that is done...\nStopping it...\nCopying its data...\nStarting the old version again...\n"; b.String() != want {
		t.Errorf("%q", b.String())
	}
}

func TestGoingBackAsACommand(t *testing.T) {
	const id = "20261222-123241.865"
	t.Setenv("HOME", t.TempDir())
	back := update.Result{Status: update.RolledBack, Reverted: true, Running: update.Old, Next: "do"}
	for _, args := range [][]string{{"web", "--revert", id}, {"web", "--revert=" + id}, {"--revert", "web", id}} {
		out, code, opts := runUpdate(t, back, args...)
		if code != 0 || opts.Revert != id || !strings.Contains(out, "✅ web went back") {
			t.Errorf("%v: exit %d, %+v\n%s", args, code, opts, out)
		}
	}
	if out, code, opts := runUpdate(t, update.Result{Status: update.Refused, Reason: "why", Next: "do"}, "web", "--revert"); code != 2 || opts.Revert != update.AskRevert || strings.Contains(out, "not updated") {
		t.Errorf("exit %d, %+v\n%s", code, opts, out)
	}
	h, err := ledger.Read(0)
	if err != nil || len(h.Actions) == 0 || h.Actions[0].Tool != ledger.ToolUpdateRevert || h.Actions[0].Target != "web" || h.Actions[0].Args["update"] != id || h.Actions[0].Result != ledger.ResultOK {
		t.Errorf("recorded %+v, %v", h.Actions, err)
	}
	// A cut-off one that an ordinary run finished was not asked for by that run.
	if _, code, _ := runUpdate(t, back, "web"); code != 4 {
		t.Errorf("exit %d", code)
	}
	for _, args := range [][]string{{"web", "--revert", "--undo"}, {"web", "--revert", "--dry-run"}, {"web", "--retry", "--dry-run"}, {"web", id}, {"web", "--revert", "other"}, {"web", "--revert="}} {
		if _, code, opts := runUpdate(t, back, args...); code != 1 || opts.Step != nil {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}
