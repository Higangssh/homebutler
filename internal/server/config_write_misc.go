package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/config"
)

// backupSettings is the backup section as the dashboard shows it.
type backupSettings struct {
	// Dir is as written, empty for the default; Path is where archives go.
	// LegacyDir says it came from the older top-level backup_dir, which a
	// save of dir replaces.
	Dir       string                 `json:"dir"`
	Path      string                 `json:"path"`
	LegacyDir bool                   `json:"legacy_dir,omitempty"`
	Retention backupRetentionSetting `json:"retention"`
}

type backupRetentionSetting struct {
	MaxArchives int    `json:"max_archives"`
	MaxBytes    string `json:"max_bytes"`
}

// doctorSettings is what the dashboard can change about doctor's checks.
type doctorSettings struct {
	ImageUpdates imageUpdatesSettings `json:"image_updates"`
	// Certificates are the host:port endpoints whose certificate doctor
	// reads. Proxmox endpoints are checked without being listed.
	Certificates []string `json:"certificates"`
}

type imageUpdatesSettings struct {
	Enabled bool `json:"enabled"`
	// CacheTTL is as written, empty for the default; Effective is what
	// doctor uses.
	CacheTTL  string `json:"cache_ttl"`
	Effective string `json:"cache_ttl_effective"`
}

func backupSettingsOf(cfg *config.Config) backupSettings {
	out := backupSettings{
		Dir:  cfg.Backup.Dir,
		Path: cfg.ResolveBackupDir(),
		Retention: backupRetentionSetting{
			MaxArchives: cfg.Backup.Retention.MaxArchives,
			MaxBytes:    cfg.Backup.Retention.MaxBytes,
		},
	}
	if out.Dir == "" && cfg.BackupDir != "" {
		out.Dir, out.LegacyDir = cfg.BackupDir, true
	}
	return out
}

func doctorSettingsOf(cfg *config.Config) doctorSettings {
	img := cfg.Doctor.ImageUpdates
	certs := cfg.Certificates
	if certs == nil {
		certs = []string{}
	}
	return doctorSettings{
		ImageUpdates: imageUpdatesSettings{Enabled: img.On(), CacheTTL: img.CacheTTL, Effective: shortDuration(img.TTL())},
		Certificates: certs,
	}
}

type backupRequest struct {
	Revision string `json:"revision"`
	// Confirm is needed to move the folder while retention is on.
	Confirm   bool                  `json:"confirm,omitempty"`
	Dir       *string               `json:"dir,omitempty"`
	Retention *backupRetentionInput `json:"retention,omitempty"`
}

type backupRetentionInput struct {
	MaxArchives *int    `json:"max_archives,omitempty"`
	MaxBytes    *string `json:"max_bytes,omitempty"`
}

func (req backupRequest) patch() *config.BackupPatch {
	p := &config.BackupPatch{Dir: req.Dir}
	if r := req.Retention; r != nil {
		p.MaxArchives, p.MaxBytes = r.MaxArchives, r.MaxBytes
	}
	return p
}

type doctorRequest struct {
	Revision     string             `json:"revision"`
	ImageUpdates *imageUpdatesInput `json:"image_updates,omitempty"`
	Certificates *[]string          `json:"certificates,omitempty"`
}

type imageUpdatesInput struct {
	Enabled  *bool   `json:"enabled,omitempty"`
	CacheTTL *string `json:"cache_ttl,omitempty"`
}

func (req doctorRequest) patch() config.Patch {
	p := config.Patch{Certificates: req.Certificates}
	if i := req.ImageUpdates; i != nil {
		p.Doctor = &config.DoctorPatch{ImageUpdates: i.Enabled, CacheTTL: i.CacheTTL}
	}
	return p
}

func (s *Server) handleSaveBackup(w http.ResponseWriter, r *http.Request) {
	var req backupRequest
	if !decodeSave(w, r, &req) {
		return
	}
	patch := config.Patch{Backup: req.patch()}
	if patch.IsEmpty() {
		writeError(w, http.StatusBadRequest, "nothing to change")
		return
	}
	// A folder that is refused outright is said so before anything asks
	// for a confirm that would not help.
	if err := patch.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// A folder of somebody else's archives is refused before anything asks
	// for a confirm, which could not make it acceptable. The save checks it
	// again against the file it writes.
	if current, err := os.ReadFile(s.config().Path); err == nil {
		if err := config.CheckBackupTarget(current, patch.Backup); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	notices, ok := s.confirmAgainstDisk(w, req.Revision, req.Confirm, func(onDisk *config.Config) []string {
		return backupDirMoves(onDisk, patch.Backup)
	})
	if !ok {
		return
	}
	// backup reads the config each time it runs, from cron or by hand, so
	// nothing waits for a restart. Only a watch that looks after the backups
	// goes on looking in the old folder.
	var restart []string
	if after, _ := s.config().BackupAlertAfter(); after > 0 && req.Dir != nil {
		restart = []string{"watch"}
	}
	s.applySave(w, req.Revision, patch, restart, notices...)
}

func (s *Server) handleSaveDoctor(w http.ResponseWriter, r *http.Request) {
	var req doctorRequest
	if !decodeSave(w, r, &req) {
		return
	}
	patch := req.patch()
	if patch.IsEmpty() {
		writeError(w, http.StatusBadRequest, "nothing to change")
		return
	}
	// doctor reads the config on every run, the dashboard's included.
	s.applySave(w, req.Revision, patch, nil)
}

// proxmoxTrustChanges lists what a save would have an endpoint trust that it
// did not trust before, judged on each endpoint as it will be after the save
// against cfg, the file as it is on disk. It gives one reason per change, so
// one confirm never covers a change the question did not name:
//
//   - insecure turned on;
//   - a fingerprint or CA file that is new;
//   - a setting already in the file that starts deciding: the Proxmox client
//     uses a pin, then a CA file, then insecure (internal/proxmox/client.go),
//     so removing a pin hands the decision to a CA file or to insecure that
//     was there all along, and removing a CA file hands it to insecure.
//
// Any of them is a way to have the API token accepted by a machine in the
// middle, so each needs the same confirm=true a guest shutdown does. Turning
// insecure off, or clearing a pin or CA file so the system's CAs decide
// again, does not.
func proxmoxTrustChanges(cfg *config.Config, endpoints []proxmoxEndpointInput) []string {
	var out []string
	for _, in := range endpoints {
		if in.Remove {
			continue
		}
		var before config.ProxmoxConfig
		for _, p := range cfg.Proxmox {
			if p.Name == in.Name {
				before = p
			}
		}
		after := before
		if in.Insecure != nil {
			after.Insecure = *in.Insecure
		}
		if in.Fingerprint != nil {
			after.Fingerprint = *in.Fingerprint
		}
		if in.CAFile != nil {
			after.CAFile = *in.CAFile
		}
		newPin := after.Fingerprint != "" && after.Fingerprint != before.Fingerprint
		newCA := after.CAFile != "" && after.CAFile != before.CAFile
		if after.Insecure && !before.Insecure {
			out = append(out, fmt.Sprintf("%s: insecure: true sends the API token to whatever answers at its address, without checking its certificate", in.Name))
		}
		if newPin {
			out = append(out, fmt.Sprintf("%s: the new fingerprint makes the API token go to whichever machine holds that certificate", in.Name))
		}
		if newCA {
			out = append(out, fmt.Sprintf("%s: the new ca_file makes the API token go to any machine with a certificate that CA signed", in.Name))
		}
		was, now := proxmoxTrustMode(before), proxmoxTrustMode(after)
		if was == now {
			continue
		}
		switch {
		case now == "ca" && !newCA:
			out = append(out, fmt.Sprintf("%s: without the pin, the ca_file %s decides, so the API token goes to any machine with a certificate that CA signed", in.Name, after.CAFile))
		case now == "insecure" && before.Insecure:
			out = append(out, fmt.Sprintf("%s: with insecure: true still set, removing the %s leaves the certificate unchecked, so the API token goes to whatever answers at its address", in.Name, proxmoxTrustWord(was)))
		}
	}
	return out
}

// proxmoxTrustMode is which setting decides, in the order the Proxmox client
// checks them.
func proxmoxTrustMode(p config.ProxmoxConfig) string {
	switch {
	case p.Fingerprint != "":
		return "pin"
	case p.CAFile != "":
		return "ca"
	case p.Insecure:
		return "insecure"
	default:
		return "system"
	}
}

func proxmoxTrustWord(mode string) string {
	if mode == "ca" {
		return "ca_file"
	}
	return "pin"
}

// backupDirMoves says what changing the backup folder means while retention
// is on, judged against the file on disk: the next backup prunes the new
// folder, and archives left in the old one are no longer counted or kept.
func backupDirMoves(onDisk *config.Config, p *config.BackupPatch) []string {
	if p.Dir == nil {
		return nil
	}
	after := *onDisk
	after.Backup.Dir, after.BackupDir = *p.Dir, ""
	if p.MaxArchives != nil {
		after.Backup.Retention.MaxArchives = *p.MaxArchives
	}
	if p.MaxBytes != nil {
		after.Backup.Retention.MaxBytes = *p.MaxBytes
	}
	// A trailing slash or a doubled one is the same folder, not a move.
	if filepath.Clean(after.ResolveBackupDir()) == filepath.Clean(onDisk.ResolveBackupDir()) || after.Backup.Retention.IsZero() {
		return nil
	}
	return []string{fmt.Sprintf("backup.dir: retention is on, so the next backup deletes the oldest archives in %s, and the ones in %s stop being counted", after.ResolveBackupDir(), onDisk.ResolveBackupDir())}
}

func demoBackupSettings() backupSettings {
	return backupSettings{Path: "~/.homebutler/backups", Retention: backupRetentionSetting{MaxArchives: 14, MaxBytes: "20GB"}}
}

func demoDoctorSettings() doctorSettings {
	return doctorSettings{
		ImageUpdates: imageUpdatesSettings{Enabled: true, Effective: "6h"},
		Certificates: []string{"home.example.com:443"},
	}
}

func (s *Server) demoSaveBackup(w http.ResponseWriter, r *http.Request) {
	var req backupRequest
	if !decodeSave(w, r, &req) {
		return
	}
	// The demo folder has retention on, so moving it needs the confirm a
	// real one would.
	if req.Dir != nil && !req.Confirm && req.Revision == demoRevision {
		writeConfirmNeeded(w, []string{"backup.dir: retention is on, so the next backup deletes the oldest archives in the new folder"})
		return
	}
	s.demoValidate(w, req.Revision, config.Patch{Backup: req.patch()})
}

func (s *Server) demoSaveDoctor(w http.ResponseWriter, r *http.Request) {
	var req doctorRequest
	if !decodeSave(w, r, &req) {
		return
	}
	s.demoValidate(w, req.Revision, req.patch())
}

// demoValidate answers a demo save the way a real one would, without a file.
func (s *Server) demoValidate(w http.ResponseWriter, revision string, patch config.Patch) {
	if revision != demoRevision {
		writeError(w, http.StatusConflict, "the config file changed on disk since this page loaded it; reload before saving")
		return
	}
	if patch.IsEmpty() {
		writeError(w, http.StatusBadRequest, "nothing to change")
		return
	}
	if err := patch.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, saveResponse{Saved: true, Revision: demoRevision})
}

// shortDuration writes 6h rather than Go's 6h0m0s.
func shortDuration(d time.Duration) string {
	out := d.String()
	if strings.HasSuffix(out, "m0s") {
		out = strings.TrimSuffix(out, "0s")
	}
	if strings.HasSuffix(out, "h0m") {
		out = strings.TrimSuffix(out, "0m")
	}
	return out
}
