package cmd

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupListSaysWhereTheBackupsOfProjectsAre(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, config, "backup:\n  dir: "+dir+"\n")
	list := func(args ...string) string {
		t.Helper()
		_, out, err := runHomebutler(t, config, nil, append([]string{"backup", "list"}, args...)...)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return out
	}
	if out := list(); out != "No backups found.\n" {
		t.Errorf("%q", out)
	}
	writeFile(t, filepath.Join(dir, "projects", "passwords", "backup_1.tar.gz"), "x")
	want := "Not listed here: 1 backup made with --project, in " + filepath.Join(dir, "projects")
	if out := list(); !strings.Contains(out, want) {
		t.Errorf("%s", out)
	}
	if out := list("--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("the JSON answer changed: %s", out)
	}
}
