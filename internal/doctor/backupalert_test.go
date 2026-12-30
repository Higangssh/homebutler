package doctor

import (
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/watch"
)

func TestDoctorSaysThatNobodyIsToldAboutBackups(t *testing.T) {
	const title = "A backup that fails or stops gets no message from homebutler"
	one := []backup.ListEntry{{Name: "a.tar.gz", CreatedAt: fixedNow.Add(-time.Hour).Format(time.RFC3339)}}
	for name, tt := range map[string]struct {
		cfg     *config.Config
		age     string
		entries []backup.ListEntry
		says    string
	}{
		"not asked for":     {cfgWithChannel(), "", one, "Add alert_after: 26h under backup: in "},
		"cannot be read":    {cfgWithChannel(), "26", one, "Change it to a number and a unit"},
		"asked for":         {cfgWithChannel(), "26h", one, ""},
		"no channel":        {&config.Config{}, "", one, ""},
		"no backups either": {cfgWithChannel(), "", nil, ""},
		"no config":         {nil, "", one, ""},
	} {
		if tt.cfg != nil {
			tt.cfg.Backup.AlertAfter = tt.age
		}
		r := &Result{}
		checkBackups(r, tt.cfg, func(string) ([]backup.ListEntry, error) { return tt.entries, nil },
			Options{Now: fixedNow, BackupMaxAge: time.Hour * 48, DrillRecordsFn: staticDrills()})
		says := ""
		for _, f := range r.Findings {
			if f.Title == title {
				says = f.Action
				if f.Severity != SeverityInfo { // --strict stays 0
					t.Errorf("%s: %s", name, f.Severity)
				}
			}
		}
		if (says != "") != (tt.says != "") || !strings.HasPrefix(says, tt.says) {
			t.Errorf("%s: says %q, want %q", name, says, tt.says)
		}
	}
}

func TestDoctorWarnsWhenNothingRunsToSendBackupAlerts(t *testing.T) {
	for name, tt := range map[string]struct {
		age                       string
		targets                   []watch.Target
		installed, running, known bool
		command                   string
	}{
		"not installed":             {"26h", nil, false, false, false, "homebutler watch install"},
		"installed and not running": {"26h", nil, true, false, true, "homebutler watch install --force"},
		"running":                   {"26h", nil, true, true, true, ""},
		"cannot be asked":           {"26h", nil, true, false, false, ""},
		"not asked for":             {"", nil, false, false, false, ""},
		"no systemd or launchd":     {"26h", nil, false, false, false, ""},
		// checkWatching says it then.
		"with a watch list": {"26h", []watch.Target{{Container: "web"}}, false, false, false, ""},
	} {
		unit := "/u"
		if name == "no systemd or launchd" {
			unit = "" // service.InstalledUnit
		}
		r := &Result{}
		checkBackupAlerts(r, &config.Config{Backup: config.BackupConfig{AlertAfter: tt.age}}, watchDirWith(t, tt.targets...),
			func() (bool, string) { return tt.installed, unit }, func() (bool, bool) { return tt.running, tt.known })
		command := ""
		for _, f := range findingsFor(r, "backup") {
			command = f.Command
			if f.Severity != SeverityWarn || f.Runner != RunnerCLI {
				t.Errorf("%s: %+v", name, f)
			}
		}
		if command != tt.command {
			t.Errorf("%s: command %q, want %q", name, command, tt.command)
		}
	}
}

func TestDoctorLooksAtBackupAlerts(t *testing.T) {
	fns := doctorFuncs(healthyStatus(), nil, nil, nil, nil)
	fns.WatchDir = t.TempDir()
	fns.WatchServiceFn = func() (bool, string) { return false, "/u" }
	r, err := Run(&config.Config{Backup: config.BackupConfig{AlertAfter: "26h"}}, fns, Options{Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range r.Findings {
		if strings.HasPrefix(f.Title, "Backup alerts are on") {
			return
		}
	}
	t.Errorf("findings %+v", r.Findings)
}
