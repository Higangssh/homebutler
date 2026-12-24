package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/update"
)

func fakeOutlook(t *testing.T, all []update.Outlook, err error) *[]string {
	t.Helper()
	asked := &[]string{}
	oldLook, oldUpdate := lookAhead, updateApp
	t.Cleanup(func() { lookAhead, updateApp = oldLook, oldUpdate })
	lookAhead = func(_ context.Context, name string) ([]update.Outlook, error) {
		*asked = append(*asked, name)
		return all, err
	}
	updateApp = func(context.Context, string, update.Options) update.Result {
		t.Error("--check ran an update")
		return update.Result{}
	}
	return asked
}

func runCheck(t *testing.T, args ...string) (string, error) {
	t.Helper()
	oldOut := os.Stdout
	defer func() { os.Stdout = oldOut }()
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
	out, _ := io.ReadAll(read)
	return string(out), err
}

func runCheckJSON(t *testing.T, args ...string) (string, error) {
	t.Helper()
	old := jsonOutput
	defer func() { jsonOutput = old }()
	jsonOutput = true
	return runCheck(t, args...)
}

var paper = update.Outlook{
	Project: "paper", WayBack: update.WithBackup, Files: []string{}, Findings: []update.OutlookFinding{},
	Services: []update.OutlookService{{Name: "web", Image: "ghcr.io/paper/web:latest", NewImage: update.AnotherImage, OldImage: "ghcr.io/paper/web@sha256:aa"}},
	Data:     []update.OutlookData{{Type: "bind", Source: "/srv/paper", Services: []string{"web"}}},
}

func TestUpdateCheckNeverUpdates(t *testing.T) {
	asked := fakeOutlook(t, []update.Outlook{paper}, nil)
	for _, args := range [][]string{{"paper", "--check"}, {"--check", "paper"}, {"--check"}} {
		if _, err := runCheck(t, args...); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
	if got := strings.Join(*asked, ","); got != "paper,paper," {
		t.Errorf("looked at %q", got)
	}
	for _, args := range [][]string{{"--dry-run"}, {"--undo"}, {"--revert"}, {"--revert=x"}, {"--retry"}, {"--wait", "1m"}} {
		if _, err := runCheck(t, append([]string{"paper", "--check"}, args...)...); err == nil {
			t.Errorf("--check with %v is no error", args)
		}
	}
	if len(*asked) != 3 {
		t.Errorf("a wrong command looked: %q", *asked)
	}
}

func TestUpdateCheckOfNoProjectIsRefused(t *testing.T) {
	fakeOutlook(t, nil, fmt.Errorf("%w: gone", update.ErrNoProject))
	_, err := runCheck(t, "gone", "--check")
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != exitRefused {
		t.Errorf("%v", err)
	}
}

func TestUpdateCheckJSONIsOneShape(t *testing.T) {
	fakeOutlook(t, []update.Outlook{}, nil)
	out, err := runCheckJSON(t, "--check")
	if err != nil || strings.TrimSpace(strings.Join(strings.Fields(out), "")) != `{"projects":[]}` {
		t.Errorf("%q, %v", out, err)
	}
	fakeOutlook(t, []update.Outlook{paper}, nil)
	out, err = runCheckJSON(t, "paper", "--check")
	var got update.Outlooks
	if err != nil || json.Unmarshal([]byte(out), &got) != nil || len(got.Projects) != 1 || got.Projects[0].WayBack != update.WithBackup {
		t.Errorf("%q, %v", out, err)
	}
}

func TestUpdateCheckText(t *testing.T) {
	text := outlookText(paper)
	for _, want := range []string{"✅ paper: the next update can be taken back, if you make a backup first.", "runs now: ghcr.io/paper/web@sha256:aa", "folder /srv/paper  (web)", "homebutler backup", "Nothing was changed."} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	bad := paper
	bad.WayBack = update.Gaps
	bad.Findings = []update.OutlookFinding{{Kind: update.FindNoHealth, Text: "no health check"}, {Kind: update.FindDataLeft, Gap: true, Text: "data left", Next: "move it"}}
	text = outlookText(bad)
	if !strings.Contains(text, "In the way of going back\n  • data left\n    Next: move it\n\nGood to know\n  • no health check\n") || strings.Contains(text, "Make a backup first") {
		t.Errorf("%s", text)
	}
	if list := outlooksText([]update.Outlook{paper, {Project: "zed", WayBack: update.Gaps, Findings: bad.Findings}}); strings.Index(list, "zed") > strings.Index(list, "paper") || strings.Contains(list, "no health check") {
		t.Errorf("%s", list)
	}
	unasked := paper
	unasked.Compose = "docker compose -p paper -f /srv/x.yaml"
	unasked.Services = []update.OutlookService{{Name: "web", Image: "x", NewImage: update.ImageNotKnown, Why: "ghcr.io could not be asked: rate limiting"}, {Name: "db", Image: "y", NewImage: update.SameImage}}
	text = outlookText(unasked)
	if strings.Contains(text, "Nothing newer") || !strings.Contains(text, "is not known.") || !strings.Contains(text, "homebutler backup --project paper\n") || !strings.Contains(text, "  docker compose -p paper -f /srv/x.yaml\n") {
		t.Errorf("%s", text)
	}
	installed := paper
	installed.Installed = true
	if text := outlookText(installed); !strings.Contains(text, "homebutler update paper copies the data") {
		t.Errorf("%s", text)
	}
}

// Too early to tell is the most common reason, a minute after a backup, and the
// list has to say so: its headline alone read like a fault of docker.
func TestUpdateCheckSaysWhatIsNotKnown(t *testing.T) {
	early := paper
	early.WayBack = update.NotKnown
	early.Findings = []update.OutlookFinding{
		{Kind: update.FindNotLooked, Text: "container paper-web-1 was started or paused a moment ago", Next: "Look again in a minute"},
		{Kind: update.FindNoHealth, Text: "no health check"},
	}
	list := outlooksText([]update.Outlook{early})
	if !strings.Contains(list, "\n     container paper-web-1 was started or paused a moment ago. Look again in a minute\n") || strings.Contains(list, "no health check") || strings.Contains(list, "docker did not say enough") {
		t.Errorf("%s", list)
	}
	early.WayBack = update.Gaps
	if list := outlooksText([]update.Outlook{early}); strings.Contains(list, "a moment ago") {
		t.Errorf("beside a gap it only distracts:\n%s", list)
	}
}

// Only the tags in use are compared. A person whose tag names a version is told
// that, and how to make the way back before changing it.
func TestUpdateCheckDoesNotCallAnOldVersionTheNewest(t *testing.T) {
	fixed := paper
	fixed.Services = []update.OutlookService{{Name: "web", Image: "vaultwarden/server:1.32.0-alpine", NewImage: update.SameImage, OldImage: "vaultwarden/server@sha256:aa"}}
	text := outlookText(fixed)
	for _, want := range []string{"under another tag was not looked for", "homebutler backup --project paper\n", "homebutler update paper --check --since-backup", "runs now: vaultwarden/server@sha256:aa"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if strings.Contains(text, "Nothing newer") {
		t.Errorf("%s", text)
	}
}
