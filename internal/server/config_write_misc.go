package server

import (
	"fmt"
	"net/http"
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
	Revision  string                `json:"revision"`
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
	// backup reads the config each time it runs, from cron or by hand, so
	// nothing waits for a restart.
	s.applySave(w, req.Revision, patch, nil)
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

// proxmoxTrustChanges lists the endpoints a save would have trust a
// certificate they did not trust before: insecure turned on, or a
// fingerprint or CA file that is new. Any of them is a way to have the API
// token accepted by a machine in the middle, so each needs the same
// confirm=true a guest shutdown does. Turning insecure off, or clearing a pin
// so the system's CAs decide again, does not.
func proxmoxTrustChanges(cfg *config.Config, endpoints []proxmoxEndpointInput) []string {
	var out []string
	for _, in := range endpoints {
		if in.Remove {
			continue
		}
		var current config.ProxmoxConfig
		for _, p := range cfg.Proxmox {
			if p.Name == in.Name {
				current = p
			}
		}
		switch {
		case in.Insecure != nil && *in.Insecure && !current.Insecure:
			out = append(out, fmt.Sprintf("%s: insecure: true sends the API token to whatever answers at its address, without checking its certificate", in.Name))
		case in.Fingerprint != nil && *in.Fingerprint != "" && *in.Fingerprint != current.Fingerprint:
			out = append(out, fmt.Sprintf("%s: the new fingerprint makes the API token go to whichever machine holds that certificate", in.Name))
		case in.CAFile != nil && *in.CAFile != "" && *in.CAFile != current.CAFile:
			out = append(out, fmt.Sprintf("%s: the new ca_file makes the API token go to any machine with a certificate that CA signed", in.Name))
		}
	}
	return out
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
