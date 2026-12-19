package backup

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The lock is the operating system's, held per open file, so a second taker
// in this process is refused exactly as another process would be.
func TestOneJobHoldsTheFolder(t *testing.T) {
	dir := t.TempDir()
	release, err := lockFolder(dir, "a backup")
	if err != nil {
		t.Fatal(err)
	}

	_, err = lockFolder(dir, "a restore")
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("second job: err = %v, want ErrBusy", err)
	}
	if !strings.Contains(err.Error(), "a backup (pid ") {
		t.Errorf("refusal %q should name the job holding the folder", err)
	}

	release()
	again, err := lockFolder(dir, "a restore")
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	again()
}

// Every entry point takes it: a drill, a drill of every app and a restore are
// refused while a backup holds the folder, wherever each was started from.
func TestEntryPointsAreRefusedWhileTheFolderIsHeld(t *testing.T) {
	archive := createDrillArchive(t, []ServiceInfo{{Name: "uptime-kuma", Image: "louislam/uptime-kuma:1"}})
	dir := filepath.Dir(archive)
	release, err := lockFolder(dir, "a backup")
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	if _, err := RunDrill("uptime-kuma", DrillOptions{BackupDir: dir, Archive: archive}); !errors.Is(err, ErrBusy) {
		t.Errorf("RunDrill: err = %v, want ErrBusy", err)
	}
	if _, err := RunDrillAll(DrillOptions{BackupDir: dir, Archive: archive}); !errors.Is(err, ErrBusy) {
		t.Errorf("RunDrillAll: err = %v, want ErrBusy", err)
	}
	if _, err := Restore(archive, RestoreOptions{}); !errors.Is(err, ErrBusy) {
		t.Errorf("Restore: err = %v, want ErrBusy", err)
	}
	if _, err := Run(dir, "", RetentionConfig{}, nil); !errors.Is(err, ErrBusy) {
		t.Errorf("Run: err = %v, want ErrBusy", err)
	}
}

// A docker call that never returns used to hold the folder until the process
// was restarted. Each command now has a deadline.
func TestAHungCommandIsStopped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as docker")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	defer func(d time.Duration) { commandTimeout = d }(commandTimeout)
	commandTimeout = 200 * time.Millisecond

	start := time.Now()
	_, err := dockerCmd("inspect", "x")
	if err == nil || !strings.Contains(err.Error(), "did not finish within") {
		t.Fatalf("err = %v, want it stopped at the deadline", err)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Fatalf("took %s to give up", took)
	}
}

// A drill of an app the archive does not hold answers as before, and leaves
// no record: nothing would ever drill that app again to clear it.
func TestADrillOfAnAppNotInTheArchiveIsNotRecorded(t *testing.T) {
	archive := createDrillArchive(t, []ServiceInfo{{Name: "vaultwarden", Image: "vaultwarden/server:1"}})
	dir := t.TempDir()
	result, err := RunDrill("gitea", DrillOptions{BackupDir: dir, Archive: archive})
	if err != nil {
		t.Fatal(err)
	}
	if result.Passed || !strings.Contains(result.Error, "not found in backup") {
		t.Fatalf("result = %+v, want the not-found failure as before", result)
	}
	records, err := ListDrillRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("records = %+v, want none", records)
	}
}

// A record dated a year ahead won "latest" for a year and outlived every
// newer record in the prune.
func TestAFutureDatedRecordIsNotTheLatestAndIsPruned(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	future := DrillRecord{App: "gitea", Passed: false, At: now.AddDate(1, 0, 0).Format(time.RFC3339)}
	real := DrillRecord{App: "gitea", Passed: true, At: now.Add(-time.Hour).Format(time.RFC3339)}
	got := LatestPerApp([]DrillRecord{future, real}, now)
	if len(got) != 1 || !got[0].Passed {
		t.Fatalf("latest = %+v, want the real pass", got)
	}

	dir := t.TempDir()
	recs := []DrillRecord{future,
		{App: "alpha", Passed: true, At: now.Add(-2 * time.Hour).Format(time.RFC3339)},
		{App: "beta", Passed: true, At: now.Add(-time.Hour).Format(time.RFC3339)},
	}
	for i, rec := range recs {
		if err := SaveDrillRecord(dir, rec, 0); err != nil {
			t.Fatal(err)
		}
		// Written in this order: the future-dated one first.
		entries, _ := os.ReadDir(DrillsDir(dir))
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), "-"+safeName(rec.App)+".json") {
				when := now.Add(time.Duration(i) * time.Minute)
				_ = os.Chtimes(filepath.Join(DrillsDir(dir), e.Name()), when, when)
			}
		}
	}
	if err := pruneDrillRecords(DrillsDir(dir), 2); err != nil {
		t.Fatal(err)
	}
	left, err := ListDrillRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range left {
		if rec.At == future.At {
			t.Fatalf("the future-dated record survived the prune: %+v", left)
		}
	}
	if len(left) != 2 {
		t.Fatalf("left %d records, want 2", len(left))
	}
}

func TestArchiveAppsReadsTheManifest(t *testing.T) {
	archive := createDrillArchive(t, []ServiceInfo{{Name: "vaultwarden"}, {Name: "gitea"}})
	apps, err := ArchiveApps(archive)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(apps, ",") != "vaultwarden,gitea" {
		t.Fatalf("apps = %v", apps)
	}
}
