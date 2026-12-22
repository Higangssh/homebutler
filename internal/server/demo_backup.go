package server

import (
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
)

// The backup routes in demo mode.
//
// They answer with the real types rather than maps, so a shape the dashboard
// learns here is the shape a real server sends. The folder is held in memory
// for the life of the process: an archive created from the dashboard is in the
// list that follows, which is the thing a person trying the demo checks first.
// Nothing touches the disk.

// demoBackupDir matches the folder the demo's backup settings name.
const demoBackupDir = "~/.homebutler/backups"

// demoBackupKeep is the demo's retention, max_archives in its settings.
const demoBackupKeep = 14

// demoBackupServices are the compose services the demo pretends to archive.
var demoBackupServices = []string{"vaultwarden", "gitea", "uptime-kuma", "grafana", "prometheus"}

// demoDrillApps are the services above that have a health check, which is
// what a drill of every app in the archive runs.
var demoDrillApps = []string{"vaultwarden", "gitea", "uptime-kuma"}

// demoPaused is how long each of the services stood still for the copy.
var demoPaused = []backup.PausedContainer{
	{Container: "vaultwarden", Seconds: 1.2}, {Container: "gitea", Seconds: 8.4}, {Container: "uptime-kuma", Seconds: 2.1},
	{Container: "grafana", Seconds: 1.6}, {Container: "prometheus", Seconds: 21.7},
}

func demoArchive(at time.Time, size string) backup.ListEntry {
	// Local time, as backup.Run names a real one.
	name := "backup_" + at.Format("2006-01-02_150405.000") + ".tar.gz"
	return backup.ListEntry{
		Name:      name,
		Path:      demoBackupDir + "/" + name,
		Size:      size,
		CreatedAt: at.UTC().Format(time.RFC3339),
	}
}

// demoBackupFolder returns the archives, newest first, seeding a week of
// nightly backups the first time it is asked.
func (s *Server) demoBackupFolder() []backup.ListEntry {
	s.demoBackupMu.Lock()
	defer s.demoBackupMu.Unlock()
	last := time.Now().Add(-3 * time.Hour).Truncate(time.Minute)
	if s.demoBackups == nil {
		sizes := []string{"1.8 GB", "1.8 GB", "1.7 GB", "1.7 GB", "1.7 GB", "1.6 GB"}
		for i, size := range sizes {
			s.demoBackups = append(s.demoBackups, demoArchive(last.Add(-time.Duration(i)*24*time.Hour), size))
		}
	}
	if s.demoDrills == nil {
		// A drill run from the CLI the day before, on the archive before the
		// newest, so the tab has something to say before anyone presses Run.
		s.demoDrills = []backup.DrillRecord{{
			App: "gitea", Archive: s.demoBackups[1].Path, Passed: true,
			At: last.Add(-24 * time.Hour).Add(40 * time.Minute).UTC().Format(time.RFC3339),
		}}
	}
	out := make([]backup.ListEntry, len(s.demoBackups))
	copy(out, s.demoBackups)
	return out
}

func (s *Server) demoBackupList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.demoBackupFolder())
}

func (s *Server) demoBackupCreate(w http.ResponseWriter, r *http.Request) {
	s.demoBackupFolder()
	entry := demoArchive(time.Now(), "1.8 GB")

	s.demoBackupMu.Lock()
	s.demoBackups = append([]backup.ListEntry{entry}, s.demoBackups...)
	sort.SliceStable(s.demoBackups, func(i, j int) bool {
		return s.demoBackups[i].CreatedAt > s.demoBackups[j].CreatedAt
	})
	// Retention is on in the demo's settings, so the oldest go the way a real
	// prune takes them.
	pruned := &backup.PruneResult{}
	if len(s.demoBackups) > demoBackupKeep {
		for _, old := range s.demoBackups[demoBackupKeep:] {
			pruned.Removed = append(pruned.Removed, old.Name)
			pruned.Freed += 1800 << 20
		}
		s.demoBackups = s.demoBackups[:demoBackupKeep]
	}
	pruned.Kept = len(s.demoBackups)
	pruned.KeptSum = int64(pruned.Kept) * (1800 << 20)
	s.demoBackupMu.Unlock()

	writeJSON(w, backup.BackupResult{
		Archive:  entry.Path,
		Services: demoBackupServices,
		Volumes:  7,
		Size:     entry.Size,
		Pruned:   pruned,
		Paused:   demoPaused,
	})
}

// demoFindArchive resolves an archive the way the real routes take one: by
// its path, or the newest when none is named.
func (s *Server) demoFindArchive(path string) (backup.ListEntry, error) {
	folder := s.demoBackupFolder()
	if path == "" {
		if len(folder) == 0 {
			return backup.ListEntry{}, fmt.Errorf("no backup archives found in %s", demoBackupDir)
		}
		return folder[0], nil
	}
	for _, e := range folder {
		if e.Path == path {
			return e, nil
		}
	}
	return backup.ListEntry{}, fmt.Errorf("archive not found: %s", path)
}

func demoDrillResult(app string, archive backup.ListEntry, port int) backup.DrillResult {
	return backup.DrillResult{
		App: app, Archive: archive.Path, Size: archive.Size,
		FileCount: 1240, Integrity: true, Booted: true, BootSeconds: 4,
		HealthStatus: 200, HealthPort: fmt.Sprint(port), Passed: true, TotalSeconds: 11,
		DrilledAt: time.Now().UTC().Format(time.RFC3339),
	}
}

func (s *Server) demoBackupLatestDrill(w http.ResponseWriter, r *http.Request) {
	if !localOnly(w, r) {
		return
	}
	s.demoBackupFolder()
	s.demoBackupMu.Lock()
	records := append([]backup.DrillRecord(nil), s.demoDrills...)
	s.demoBackupMu.Unlock()
	writeJSON(w, drillAnswer(records))
}

// demoRecordDrill leaves the records a real drill leaves: one per app, read
// back by the same code the real route uses.
func (s *Server) demoRecordDrill(results ...backup.DrillResult) {
	s.demoBackupMu.Lock()
	defer s.demoBackupMu.Unlock()
	for _, res := range results {
		s.demoDrills = append(s.demoDrills, backup.DrillRecord{App: res.App, Archive: res.Archive, Passed: res.Passed, At: res.DrilledAt})
	}
}

func (s *Server) demoBackupDrill(w http.ResponseWriter, r *http.Request) {
	archive, err := s.demoFindArchive(bodyString(r, "archive"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if app := bodyString(r, "app"); app != "" {
		if _, ok := backup.HealthChecks[app]; !ok {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("no health check defined for %q", app))
			return
		}
		result := demoDrillResult(app, archive, 60405)
		s.demoRecordDrill(result)
		writeJSON(w, result)
		return
	}
	report := backup.DrillReport{}
	for i, app := range demoDrillApps {
		report.Results = append(report.Results, demoDrillResult(app, archive, 60405+i))
	}
	report.Total = len(report.Results)
	report.Passed = report.Total
	s.demoRecordDrill(report.Results...)
	writeJSON(w, report)
}

func (s *Server) demoBackupRestore(w http.ResponseWriter, r *http.Request) {
	archive, err := s.demoFindArchive(bodyString(r, "archive"))
	if err != nil || bodyString(r, "archive") == "" {
		writeError(w, http.StatusInternalServerError, "archive not found: "+bodyString(r, "archive"))
		return
	}
	result := backup.RestoreResult{Archive: archive.Path, Services: demoBackupServices, Status: backup.RestoreComplete}
	for _, m := range [][2]string{
		{"vaultwarden", "vaultwarden_data"},
		{"gitea", "gitea_data"},
		{"gitea", "gitea_config"},
		{"uptime-kuma", "uptime-kuma_data"},
		{"grafana", "grafana_data"},
		{"prometheus", "prometheus_data"},
		{"prometheus", "prometheus_config"},
	} {
		result.Restored = append(result.Restored, backup.RestoredMount{Service: m[0], Type: "volume", Target: m[1]})
	}
	result.Volumes = len(result.Restored)
	writeJSON(w, result)
}
