package doctor

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/inventory"
	"github.com/Higangssh/homebutler/internal/registry"
	"github.com/Higangssh/homebutler/internal/update"
)

func installedApp(t *testing.T, app, note string) {
	t.Helper()
	dir := install.AppDir(app)
	if err := os.MkdirAll(filepath.Join(dir, ".update"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if note != "" {
		if err := os.WriteFile(filepath.Join(dir, ".update", install.UpdateNoteName), []byte(note), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestACutOffUpdateIsAFailure(t *testing.T) {
	running := &inventory.Inventory{Containers: []docker.Container{{Name: "gitea", State: "running"}}}
	down := &inventory.Inventory{Containers: []docker.Container{{Name: "gitea", State: "exited"}}}
	for name, c := range map[string]struct {
		note string
		inv  *inventory.Inventory
		says string // in the detail or the title; "" for no finding
	}{
		"never updated":             {"", running, ""},
		"updated":                   {`{"state":"updated","finished":true}`, running, ""},
		"rolled back":               {`{"state":"rolled_back","finished":true}`, down, ""},
		"while switching":           {`{"state":"switching","at":"2026-12-22T10:00:00Z"}`, running, "starting the new version"},
		"while copying":             {`{"state":"snapshotting"}`, down, "data was not changed"},
		"unreadable":                {`{"sta`, running, "cannot be read"},
		"of a state there is not":   {`{"state":"sideways"}`, running, "cannot be read"},
		"failed":                    {`{"state":"rollback_failed","finished":true}`, down, "failed and was not undone"},
		"failed, and docker silent": {`{"state":"rollback_failed","finished":true}`, &inventory.Inventory{Failed: []string{"docker"}}, ""},
		"failed, and seen to":       {`{"state":"rollback_failed","finished":true}`, running, ""},
		"failed, with data to put":  {`{"state":"rollback_failed","finished":false}`, running, "failed and was not undone"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			installedApp(t, "gitea", c.note)
			r := &Result{}
			checkCutOffUpdates(r, c.inv)
			if c.says == "" {
				if len(r.Findings) != 0 {
					t.Fatalf("%+v", r.Findings)
				}
				return
			}
			if len(r.Findings) != 1 {
				t.Fatalf("%d findings", len(r.Findings))
			}
			f := r.Findings[0]
			if c.says == "cannot be read" { // homebutler update refuses it too
				if f.Severity != SeverityFail || f.Command != "" || !strings.Contains(f.Action, "move that file away") {
					t.Errorf("%+v", f)
				}
				return
			}
			if f.Severity != SeverityFail || f.Command != "homebutler update gitea" || f.Tool != "install_update" || !strings.Contains(f.Title+f.Detail, c.says) {
				t.Errorf("%+v", f)
			}
			// One that is still at it is not cut off.
			l, err := install.LockApp("gitea", "an update")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Release()
			r = &Result{}
			if checkCutOffUpdates(r, c.inv); len(r.Findings) != 0 {
				t.Errorf("while it runs: %+v", r.Findings)
			}
		})
	}
}

func TestDoctorLooksForCutOffUpdates(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	installedApp(t, "gitea", `{"state":"checking"}`)
	fns := doctorFuncs(healthyStatus(), []docker.Container{{Name: "gitea", State: "running"}}, nil, nil, nil)
	r, err := Run(&config.Config{}, fns, Options{Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(r.Findings, func(f Finding) bool { return f.Title == "An update of gitea was cut off before it finished" }) {
		t.Errorf("%+v", r.Findings)
	}
}

// The states are internal/update's, and one it adds needs its sentence here.
func TestEveryStateOfAnUpdateHasItsSentence(t *testing.T) {
	for _, s := range []update.State{update.Prepared, update.Stopping, update.Snapshotting, update.Switching, update.Checking, update.RollingBack} {
		if cutOffAt[string(s)] == "" {
			t.Errorf("nothing is said about %s", s)
		}
	}
	if string(update.RollbackFailed) != "rollback_failed" {
		t.Error("a rollback that failed is looked for under another name")
	}
}

func TestImageUpdateOfAnInstalledAppNamesTheCommand(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	installedApp(t, "pi-hole", "")
	f := &fakeImages{
		imageIDs:    map[string]string{"c1": configID},
		repoDigests: map[string][]string{configID: {"pihole/pihole@" + older}},
		answers: map[string]registry.Result{
			"docker.io/pihole/pihole:latest": {Outcome: registry.OutcomeDigest, Digest: upstream, CheckedAt: fixedNow.Add(-time.Hour)},
		},
	}
	// The container has another name than the app.
	r := runImageCheck(t, nil, []docker.Container{{ID: "c1", Name: "pihole", Image: "pihole/pihole:latest", State: "running"}}, f)
	got := imageFinding(t, r, "now names a different image")
	if got == nil || got.Command != "homebutler update pi-hole --dry-run" || got.Runner != RunnerMCP || got.Tool != "install_update" {
		t.Fatalf("%+v", r.Findings)
	}
}

// A state the update writes and doctor does not know would read as a broken
// note.
func TestDoctorKnowsEveryStateAnUpdateCanBeCutOffIn(t *testing.T) {
	for _, s := range []update.State{update.Prepared, update.Stopping, update.Snapshotting, update.Switching, update.Checking, update.Reverting, update.RollingBack} {
		if cutOffAt[string(s)] == "" {
			t.Errorf("nothing is said about %s", s)
		}
	}
}
