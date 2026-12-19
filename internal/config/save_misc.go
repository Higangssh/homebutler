package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"gopkg.in/yaml.v3"
)

// BackupPatch changes where backups go and how many are kept. A nil field is
// not written; an empty string removes the key, which is the default.
type BackupPatch struct {
	Dir         *string
	MaxArchives *int
	MaxBytes    *string
}

// DoctorPatch changes the image update check doctor runs.
type DoctorPatch struct {
	ImageUpdates *bool
	// CacheTTL is a duration; an empty string goes back to the default.
	CacheTTL *string
}

func (p *BackupPatch) isEmpty() bool {
	return p == nil || (p.Dir == nil && p.MaxArchives == nil && p.MaxBytes == nil)
}

func (p *DoctorPatch) isEmpty() bool {
	return p == nil || (p.ImageUpdates == nil && p.CacheTTL == nil)
}

func (p *BackupPatch) validate() error {
	if p.Dir != nil && *p.Dir != "" {
		if !strings.HasPrefix(*p.Dir, "~/") && !filepath.IsAbs(*p.Dir) {
			return fmt.Errorf("backup.dir: %q is not an absolute path; start it with / or ~/", *p.Dir)
		}
	}
	if p.MaxArchives != nil && *p.MaxArchives < 0 {
		return fmt.Errorf("backup.retention.max_archives: %d is not a number of archives; use 0 to keep every one", *p.MaxArchives)
	}
	if p.MaxBytes != nil && *p.MaxBytes != "" {
		if _, err := backup.ParseByteSize(*p.MaxBytes); err != nil {
			return fmt.Errorf("backup.retention.max_bytes: %v; write a number and a unit, like 20GB or 500MB", err)
		}
	}
	return nil
}

func (p *DoctorPatch) validate() error {
	if p.CacheTTL == nil || *p.CacheTTL == "" {
		return nil
	}
	d, err := time.ParseDuration(*p.CacheTTL)
	switch {
	case err != nil || d <= 0:
		return fmt.Errorf(`doctor.image_updates.cache_ttl: %q is not a positive duration; use one such as "6h"`, *p.CacheTTL)
	case d < MinImageUpdatesTTL || d > MaxImageUpdatesTTL:
		// config validate only warns, because doctor still runs on the
		// clamped value. A form that saved a number which then does not take
		// effect would be saying something untrue.
		return fmt.Errorf("doctor.image_updates.cache_ttl: %s is outside 5m to 7 days, and doctor would use %s instead", d, ImageUpdatesConfig{CacheTTL: *p.CacheTTL}.TTL())
	}
	return nil
}

func validateCertificates(entries []string) error {
	for i, entry := range entries {
		if _, _, err := CertificateEndpoint(entry); err != nil {
			return fmt.Errorf("certificates[%d]: %v; write host:port, such as home.example.com:443", i, err)
		}
	}
	return nil
}

// validateProxmoxTLS checks the TLS fields of one endpoint patch the way the
// Proxmox client will read them, so a typo is refused here rather than turning
// into an endpoint that cannot be reached.
func validateProxmoxTLS(p ProxmoxPatch) error {
	field := fmt.Sprintf("proxmox[%s]", p.Name)
	if p.Fingerprint != nil && *p.Fingerprint != "" {
		hex := strings.ReplaceAll(strings.TrimSpace(*p.Fingerprint), ":", "")
		if len(hex) != 64 || strings.Trim(strings.ToLower(hex), "0123456789abcdef") != "" {
			return fmt.Errorf("%s.fingerprint: not a SHA-256 certificate fingerprint; copy it from the node's Certificates page", field)
		}
	}
	if p.CAFile != nil && *p.CAFile != "" {
		path := *p.CAFile
		if !strings.HasPrefix(path, "~/") && !filepath.IsAbs(path) {
			return fmt.Errorf("%s.ca_file: %q is not an absolute path; start it with / or ~/", field, path)
		}
		info, err := os.Stat(expandHome(path))
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("%s.ca_file: %s is not a file on this machine", field, path)
		}
	}
	if p.Timeout != nil && *p.Timeout != "" {
		if d, err := time.ParseDuration(*p.Timeout); err != nil || d <= 0 {
			return fmt.Errorf(`%s.timeout: %q is not a positive duration; use one such as "10s"`, field, *p.Timeout)
		}
	}
	return nil
}

// checkBackupTarget refuses a backup directory that retention would empty of
// files homebutler did not write.
//
// Pruning deletes the oldest .tar.gz files in the directory, whatever wrote
// them. Pointed at ~/Downloads with max_archives: 1, the next backup would
// delete every archive there but the newest. homebutler names its own
// backup_<time>.tar.gz, so anything else is somebody else's.
func checkBackupTarget(current []byte, p *BackupPatch) error {
	if p.Dir == nil && p.MaxArchives == nil && p.MaxBytes == nil {
		return nil
	}
	cfg := newDefaultConfig()
	if err := yaml.Unmarshal(current, cfg); err != nil {
		return fmt.Errorf("failed to parse config: %w", err)
	}
	if p.Dir != nil {
		cfg.Backup.Dir, cfg.BackupDir = *p.Dir, ""
	}
	if p.MaxArchives != nil {
		cfg.Backup.Retention.MaxArchives = *p.MaxArchives
	}
	if p.MaxBytes != nil {
		cfg.Backup.Retention.MaxBytes = *p.MaxBytes
	}
	ret := cfg.Backup.Retention
	if ret.MaxArchives <= 0 && strings.TrimSpace(ret.MaxBytes) == "" {
		return nil // nothing is ever deleted
	}

	dir := expandHome(cfg.ResolveBackupDir())
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil // not there yet, so nothing in it to lose
	}
	var foreign []string
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() && strings.HasSuffix(name, ".tar.gz") && !strings.HasPrefix(name, "backup_") {
			foreign = append(foreign, name)
		}
	}
	if len(foreign) == 0 {
		return nil
	}
	sort.Strings(foreign)
	shown := foreign
	if len(shown) > 3 {
		shown = shown[:3]
	}
	return fmt.Errorf("backup.dir: %s holds %d .tar.gz file(s) homebutler did not write (%s). Retention deletes the oldest .tar.gz files there, not only homebutler's; point backup.dir at a directory of its own",
		dir, len(foreign), strings.Join(shown, ", "))
}

func miscEdits(p Patch) ([]edit, []removal) {
	var edits []edit
	var removals []removal
	set := func(path []step, value *string, write func(string) string) {
		switch {
		case value == nil:
		case *value == "":
			removals = append(removals, removal{path: path})
		default:
			edits = append(edits, edit{path: path, value: write(*value)})
		}
	}

	if b := p.Backup; b != nil {
		set([]step{mapKey("backup"), mapKey("dir")}, b.Dir, quoteIfNeeded)
		if b.Dir != nil {
			// backup_dir is the older spelling. Left beside backup.dir it is
			// ignored, and the moment backup.dir is cleared it would quietly
			// become the destination again.
			removals = append(removals, removal{path: []step{mapKey("backup_dir")}})
		}
		if b.MaxArchives != nil {
			edits = append(edits, edit{path: []step{mapKey("backup"), mapKey("retention"), mapKey("max_archives")}, value: strconv.Itoa(*b.MaxArchives)})
		}
		set([]step{mapKey("backup"), mapKey("retention"), mapKey("max_bytes")}, b.MaxBytes, quoteIfNeeded)
	}

	if d := p.Doctor; d != nil {
		if d.ImageUpdates != nil {
			edits = append(edits, edit{path: []step{mapKey("doctor"), mapKey("image_updates"), mapKey("enabled")}, value: strconv.FormatBool(*d.ImageUpdates)})
		}
		set([]step{mapKey("doctor"), mapKey("image_updates"), mapKey("cache_ttl")}, d.CacheTTL, quoteIfNeeded)
	}

	if p.Certificates != nil {
		edits = append(edits, listEdit([]step{mapKey("certificates")}, *p.Certificates))
	}
	return edits, removals
}

// proxmoxTLSEdits writes the TLS fields of one endpoint. insecure: false is
// written by removing the key, which is what false means.
func proxmoxTLSEdits(e ProxmoxPatch, item func(key, value string) edit) ([]edit, []removal) {
	var edits []edit
	var removals []removal
	at := []step{mapKey("proxmox"), seqItem(e.Name)}
	for _, f := range []struct {
		key   string
		value *string
	}{{"fingerprint", e.Fingerprint}, {"ca_file", e.CAFile}, {"timeout", e.Timeout}} {
		switch {
		case f.value == nil:
		case *f.value == "":
			removals = append(removals, removal{path: append(append([]step{}, at...), mapKey(f.key))})
		default:
			edits = append(edits, item(f.key, quoteIfNeeded(*f.value)))
		}
	}
	if e.Insecure != nil {
		if *e.Insecure {
			edits = append(edits, item("insecure", "true"))
		} else {
			removals = append(removals, removal{path: append(append([]step{}, at...), mapKey("insecure"))})
		}
	}
	return edits, removals
}
