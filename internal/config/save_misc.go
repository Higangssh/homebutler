package config

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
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
		if err := checkBackupDir(*p.Dir); err != nil {
			return err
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
		// Absolute only: the Proxmox client opens ca_file as written, and a
		// ~/ it does not expand would name a directory called ~.
		if !filepath.IsAbs(path) {
			return fmt.Errorf("%s.ca_file: %q is not an absolute path; start it with /", field, path)
		}
		info, err := os.Stat(path)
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

// CheckBackupTarget is checkBackupTarget for a caller that has to refuse
// before asking for a confirm: current is the config file as it is on disk.
func CheckBackupTarget(current []byte, p *BackupPatch) error {
	if p == nil {
		return nil
	}
	return checkBackupTarget(current, p)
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
		if e.IsDir() || !strings.HasSuffix(name, ".tar.gz") {
			continue
		}
		if !e.Type().IsRegular() || !IsHomebutlerArchive(filepath.Join(dir, name)) {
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
	return fmt.Errorf("backup.dir: %s holds %d .tar.gz file(s) that are not homebutler backups (%s). Retention deletes the oldest .tar.gz files there, not only homebutler's; point backup.dir at a directory of its own",
		dir, len(foreign), strings.Join(shown, ", "))
}

func miscEdits(p Patch) ([]edit, []removal) {
	var edits []edit
	var removals []removal
	set := func(path []step, value *string) {
		switch {
		case value == nil:
		case *value == "":
			removals = append(removals, removal{path: path})
		default:
			edits = append(edits, textEdit(path, *value))
		}
	}

	if b := p.Backup; b != nil {
		set([]step{mapKey("backup"), mapKey("dir")}, b.Dir)
		if b.Dir != nil {
			// backup_dir is the older spelling. Left beside backup.dir it is
			// ignored, and the moment backup.dir is cleared it would quietly
			// become the destination again.
			removals = append(removals, removal{path: []step{mapKey("backup_dir")}})
		}
		if b.MaxArchives != nil {
			edits = append(edits, edit{path: []step{mapKey("backup"), mapKey("retention"), mapKey("max_archives")}, value: strconv.Itoa(*b.MaxArchives)})
		}
		set([]step{mapKey("backup"), mapKey("retention"), mapKey("max_bytes")}, b.MaxBytes)
	}

	if d := p.Doctor; d != nil {
		if d.ImageUpdates != nil {
			edits = append(edits, edit{path: []step{mapKey("doctor"), mapKey("image_updates"), mapKey("enabled")}, value: strconv.FormatBool(*d.ImageUpdates)})
		}
		set([]step{mapKey("doctor"), mapKey("image_updates"), mapKey("cache_ttl")}, d.CacheTTL)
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
			edits = append(edits, textEdit(append(append([]step{}, at...), mapKey(f.key)), *f.value))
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

// forbiddenBackupDirs are where a backup folder does not belong. Retention
// deletes .tar.gz files in it and backup writes into it as whoever runs
// homebutler, often root, so a folder the system owns is refused outright
// rather than left to a confirm.
var forbiddenBackupDirs = []string{
	"/etc", "/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32",
	"/boot", "/dev", "/proc", "/sys", "/run", "/root", "/var",
	"/System", "/Library", "/private/etc", "/private/var",
}

// allowedUnderForbidden are the places inside those that are meant for this.
var allowedUnderForbidden = []string{"/var/backups", "/var/lib/homebutler", "/private/var/backups", "/private/var/lib/homebutler"}

// checkBackupDir refuses a backup folder that is not one.
//
// The path has to be absolute: backup opens it as written and never expands
// a ~/, so ~/backups would have been a folder called ~ in whatever directory
// backup ran from. Beyond that, the root, the system's own directories, the
// home directory itself and the hidden directories in it — ~/.ssh, ~/.config
// — are refused; ~/.homebutler, where the default lives, is not.
func checkBackupDir(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("backup.dir: %q is not an absolute path; start it with /", dir)
	}
	clean := filepath.Clean(dir)
	candidates := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != clean {
		candidates = append(candidates, resolved)
	}
	home, _ := os.UserHomeDir()
	for _, path := range candidates {
		if reason := backupDirProblem(path, home); reason != "" {
			return fmt.Errorf("backup.dir: %s is %s; choose a folder of its own, such as /srv/backups or %s", dir, reason, filepath.Join(home, ".homebutler", "backups"))
		}
	}
	return nil
}

func backupDirProblem(path, home string) string {
	if path == "/" {
		return "the root of the filesystem"
	}
	// The home directory is judged by its own rules before the system's:
	// a home can sit under a directory the system owns — /root, /var/lib
	// for a service account, /var/folders on a Mac — and the default
	// ~/.homebutler/backups is inside it.
	if home != "" && filepath.Clean(home) != "/" {
		home = filepath.Clean(home)
		if resolved, err := filepath.EvalSymlinks(home); err == nil {
			if within(path, resolved) && !within(path, home) {
				home = resolved
			}
		}
		if path == home {
			return "the home directory itself"
		}
		if within(path, home) {
			if within(path, filepath.Join(home, ".homebutler")) {
				return ""
			}
			rel, _ := filepath.Rel(home, path)
			if first := strings.Split(rel, string(filepath.Separator))[0]; strings.HasPrefix(first, ".") {
				return "a hidden directory in the home directory"
			}
			return ""
		}
	}
	for _, ok := range allowedUnderForbidden {
		if within(path, ok) {
			return ""
		}
	}
	for _, sys := range forbiddenBackupDirs {
		if within(path, sys) {
			return "a directory the system owns"
		}
	}
	return ""
}

// within reports whether path is dir or inside it.
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

// archiveName is what backup names an archive: backup_ and its stamp. The
// stamp's layout has changed between versions, so it is not matched exactly:
// the manifest inside is what tells.
var archiveName = regexp.MustCompile(`^backup_[0-9][0-9A-Za-z._-]*\.tar\.gz$`)

// maxArchiveScan bounds how much of an archive is decompressed looking for
// its manifest. tar puts the manifest wherever the directory listing put it,
// so it can follow the volume archives; an archive whose manifest is past
// this is treated as not homebutler's, which only ever refuses a save.
const maxArchiveScan = 256 << 20

// IsHomebutlerArchive reports whether the file at path is one backup wrote:
// named backup_<stamp>.tar.gz, and holding backup_<stamp>/manifest.json. A
// name alone is something anybody can give a file.
func IsHomebutlerArchive(path string) bool {
	name := filepath.Base(path)
	if !archiveName.MatchString(name) {
		return false
	}
	want := strings.TrimSuffix(name, ".tar.gz") + "/manifest.json"
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return false
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, maxArchiveScan))
	for {
		h, err := tr.Next()
		if err != nil {
			return false
		}
		if strings.TrimPrefix(h.Name, "./") == want && h.Typeflag == tar.TypeReg {
			return true
		}
	}
}
