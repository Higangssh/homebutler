package config

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func miscStr(v string) *string { return &v }
func miscInt(v int) *int       { return &v }
func miscBool(v bool) *bool    { return &v }

func miscSaveErr(t *testing.T, path string, patch Patch) error {
	t.Helper()
	rev, err := ReadRevision(path)
	if err != nil {
		t.Fatal(err)
	}
	return Save(path, rev, patch)
}

const miscFile = `# homelab
backup_dir: /mnt/old   # before backup: existed
doctor:
  image_updates:
    enabled: true
certificates:
  - home.example.com   # the reverse proxy
proxmox:
  - name: pve
    host: 192.168.1.100
    token_id: root@pam!homebutler
    token: secret
    timeout: 10s
experimental:
  something: true
`

func TestBackupDoctorAndCertificatesRoundTrip(t *testing.T) {
	// Clearing backup.dir goes back to ~/.homebutler/backups, which retention
	// then looks at; a real one on this machine is not this test's business.
	t.Setenv("HOME", backupTempDir(t))
	dir := backupTempDir(t)
	path := writeSaveFixture(t, miscFile)
	saveOne(t, path, Patch{
		Backup:       &BackupPatch{Dir: miscStr(dir), MaxArchives: miscInt(14), MaxBytes: miscStr("20GB")},
		Doctor:       &DoctorPatch{ImageUpdates: miscBool(false), CacheTTL: miscStr("12h")},
		Certificates: &[]string{"home.example.com", "nas.lan:8443"},
	})
	got := readFile(t, path)
	for _, want := range []string{"# homelab", "    enabled: false\n", "    cache_ttl: 12h\n", "  - \"nas.lan:8443\"\n", "experimental:\n  something: true\n", "    timeout: 10s\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "backup_dir") {
		t.Errorf("the older backup_dir is still there:\n%s", got)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ResolveBackupDir() != dir || cfg.Backup.Retention.MaxArchives != 14 || cfg.Backup.Retention.MaxBytes != "20GB" ||
		cfg.Doctor.ImageUpdates.On() || len(cfg.Certificates) != 2 {
		t.Fatalf("read back %+v %+v %v", cfg.Backup, cfg.Doctor, cfg.Certificates)
	}

	// Clearing goes back to the defaults by removing the keys.
	saveOne(t, path, Patch{Backup: &BackupPatch{Dir: miscStr(""), MaxBytes: miscStr("")}, Doctor: &DoctorPatch{CacheTTL: miscStr("")}, Certificates: &[]string{}})
	got = readFile(t, path)
	for _, gone := range []string{"dir:", "max_bytes", "cache_ttl", "certificates"} {
		if strings.Contains(got, gone) {
			t.Errorf("%q is still there:\n%s", gone, got)
		}
	}
}

// Retention deletes the oldest .tar.gz files in the directory, whoever wrote
// them.
func TestBackupDirWithSomebodyElsesArchivesIsRefused(t *testing.T) {
	dir := backupTempDir(t)
	if err := os.WriteFile(filepath.Join(dir, "photos-2019.tar.gz"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	writeArchive(t, dir, "backup_2026-12-01_030000.000", true)
	path := writeSaveFixture(t, miscFile)
	err := miscSaveErr(t, path, Patch{Backup: &BackupPatch{Dir: miscStr(dir), MaxArchives: miscInt(3)}})
	if err == nil || !strings.Contains(err.Error(), "photos-2019.tar.gz") {
		t.Fatalf("got %v", err)
	}
	if readFile(t, path) != miscFile {
		t.Fatal("the file changed")
	}
	// Without retention nothing is deleted there, so it is allowed.
	saveOne(t, path, Patch{Backup: &BackupPatch{Dir: miscStr(dir)}})
	// And turning retention on later, from the dashboard, is checked too.
	if err := miscSaveErr(t, path, Patch{Backup: &BackupPatch{MaxBytes: miscStr("1GB")}}); err == nil {
		t.Fatal("retention was turned on over somebody else's archives")
	}
}

func TestProxmoxTLSFieldsRoundTrip(t *testing.T) {
	ca := filepath.Join(t.TempDir(), "pve-root.pem")
	if err := os.WriteFile(ca, []byte("-----BEGIN CERTIFICATE-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fp := strings.Repeat("AB:", 31) + "AB"
	path := writeSaveFixture(t, miscFile)
	saveOne(t, path, Patch{Proxmox: []ProxmoxPatch{{Name: "pve", Fingerprint: miscStr(fp), CAFile: miscStr(ca), Insecure: miscBool(true), Timeout: miscStr("")}}})
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Proxmox[0]
	if p.Fingerprint != fp || p.CAFile != ca || !p.Insecure || p.Timeout != "" || p.Token != "secret" {
		t.Fatalf("read back %+v", p)
	}
	saveOne(t, path, Patch{Proxmox: []ProxmoxPatch{{Name: "pve", Insecure: miscBool(false), Fingerprint: miscStr("")}}})
	if got := readFile(t, path); strings.Contains(got, "insecure") || strings.Contains(got, "fingerprint") {
		t.Fatalf("insecure: false and an empty fingerprint should remove the keys:\n%s", got)
	}
}

func TestMiscPatchRefusesWhatValidateWould(t *testing.T) {
	for _, tc := range []struct {
		patch Patch
		field string
	}{
		{Patch{Backup: &BackupPatch{Dir: miscStr("backups")}}, "backup.dir"},
		{Patch{Backup: &BackupPatch{Dir: miscStr("~/backups")}}, "backup.dir"},
		{Patch{Proxmox: []ProxmoxPatch{{Name: "pve", CAFile: miscStr("~/ca.pem")}}}, "proxmox[pve].ca_file"},
		{Patch{Certificates: &[]string{"169.254.169.254:80"}}, "certificates[0]"},
		{Patch{Certificates: &[]string{"[fe80::1]:443"}}, "certificates[0]"},
		{Patch{Certificates: &[]string{"[fd00:ec2::254]:80"}}, "certificates[0]"},
		{Patch{Certificates: &[]string{"metadata.google.internal"}}, "certificates[0]"},
		{Patch{Backup: &BackupPatch{MaxArchives: miscInt(-1)}}, "backup.retention.max_archives"},
		{Patch{Backup: &BackupPatch{MaxBytes: miscStr("NaNGB")}}, "backup.retention.max_bytes"},
		{Patch{Backup: &BackupPatch{MaxBytes: miscStr("9EiB")}}, "backup.retention.max_bytes"},
		{Patch{Backup: &BackupPatch{MaxBytes: miscStr("lots")}}, "backup.retention.max_bytes"},
		{Patch{Doctor: &DoctorPatch{CacheTTL: miscStr("1m")}}, "doctor.image_updates.cache_ttl"},
		{Patch{Doctor: &DoctorPatch{CacheTTL: miscStr("weekly")}}, "doctor.image_updates.cache_ttl"},
		{Patch{Certificates: &[]string{"https://home.example.com"}}, "certificates[0]"},
		{Patch{Proxmox: []ProxmoxPatch{{Name: "pve", Fingerprint: miscStr("AB:CD")}}}, "proxmox[pve].fingerprint"},
		{Patch{Proxmox: []ProxmoxPatch{{Name: "pve", CAFile: miscStr("/nonexistent/ca.pem")}}}, "proxmox[pve].ca_file"},
		{Patch{Proxmox: []ProxmoxPatch{{Name: "pve", Timeout: miscStr("0s")}}}, "proxmox[pve].timeout"},
	} {
		path := writeSaveFixture(t, miscFile)
		err := miscSaveErr(t, path, tc.patch)
		if err == nil || !strings.HasPrefix(err.Error(), tc.field) {
			t.Errorf("%s: got %v", tc.field, err)
		}
		if readFile(t, path) != miscFile {
			t.Errorf("%s: the file changed", tc.field)
		}
	}
}

// backupTempDir is a folder backup.dir accepts on every platform: t.TempDir
// is under /var on macOS, which is refused.
func backupTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "homebutler-backup-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// writeArchive lays an archive out the way backup.Run does: a directory named
// after the archive, tarred and gzipped, with manifest.json inside it after
// the volume archives.
func writeArchive(t *testing.T, dir, name string, manifest bool) {
	t.Helper()
	f, err := os.Create(filepath.Join(dir, name+".tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	files := map[string]string{name + "/web/data.tar.gz": "volume"}
	order := []string{name + "/web/data.tar.gz"}
	if manifest {
		files[name+"/manifest.json"] = `{"version":"1"}`
		order = append(order, name+"/manifest.json")
	}
	for _, p := range order {
		if err := tw.WriteHeader(&tar.Header{Name: p, Mode: 0o644, Size: int64(len(files[p])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(files[p])); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
}

// A name is something anybody can give a file. Only an archive with backup's
// manifest in it is taken for one of backup's.
func TestRetentionTrustsOnlyArchivesWithAManifest(t *testing.T) {
	dir := backupTempDir(t)
	writeArchive(t, dir, "backup_2026-12-01_030000.000", true)
	writeArchive(t, dir, "backup_2026-04-04_1711", true) // an older stamp layout
	path := writeSaveFixture(t, miscFile)
	saveOne(t, path, Patch{Backup: &BackupPatch{Dir: miscStr(dir), MaxArchives: miscInt(3)}})

	writeArchive(t, dir, "backup_2026-12-02_030000.000", false)
	if err := os.WriteFile(filepath.Join(dir, "backup_photos.tar.gz"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := miscSaveErr(t, path, Patch{Backup: &BackupPatch{MaxArchives: miscInt(2)}})
	if err == nil || !strings.Contains(err.Error(), "backup_2026-12-02_030000.000.tar.gz") || !strings.Contains(err.Error(), "backup_photos.tar.gz") {
		t.Fatalf("got %v", err)
	}
}

func TestBackupDirRefusesWhatIsNotABackupFolder(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	for _, dir := range []string{"/", "/etc", "/etc/homebutler", "/usr/local/backups", "/var", "/var/lib", "/root", "/boot",
		"/proc", "/System/Library", home, filepath.Join(home, ".ssh"), filepath.Join(home, ".config", "backups"), "/tmp/../etc"} {
		if err := checkBackupDir(dir); err == nil {
			t.Errorf("%s was accepted", dir)
		}
	}
	for _, dir := range []string{"/srv/backups", "/mnt/nas/homebutler", "/var/backups", "/var/backups/homebutler", "/var/lib/homebutler/backups",
		filepath.Join(home, ".homebutler", "backups"), filepath.Join(home, "backups")} {
		if err := checkBackupDir(dir); err != nil {
			t.Errorf("%s was refused: %v", dir, err)
		}
	}
}

func TestMetadataHostsAreRefusedAndLANIsNot(t *testing.T) {
	for _, entry := range []string{"169.254.169.254", "169.254.0.1:443", "[fe80::1]:443", "[fd00:ec2::254]:80", "metadata.google.internal:80", "METADATA.google.internal."} {
		if _, _, err := CertificateEndpoint(entry); err == nil {
			t.Errorf("%s was accepted", entry)
		}
	}
	for _, entry := range []string{"127.0.0.1:443", "localhost:8443", "192.168.1.10:443", "10.0.0.2", "[::1]:443", "home.example.com"} {
		if _, _, err := CertificateEndpoint(entry); err != nil {
			t.Errorf("%s was refused: %v", entry, err)
		}
	}
}
