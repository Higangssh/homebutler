package config

import (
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
	dir := t.TempDir()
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
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "photos-2019.tar.gz"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "backup_20261201-030000.tar.gz"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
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
