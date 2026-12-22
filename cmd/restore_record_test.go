package cmd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/ledger"
)

func tarGz(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// What is recorded about a restore is what its exit code says: a mount that was
// refused beside one that came back does not make it a failure, and one with
// everything refused is.
func TestARestoreIsRecordedAsItsExitCodeSays(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := backup.Manifest{Version: "1"}
	files := map[string][]byte{}
	for _, name := range []string{"a", "b"} {
		path := filepath.Join(dir, name)
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		m.Services = append(m.Services, backup.ServiceInfo{Name: name, Mounts: []backup.Mount{{Type: "bind", Name: path, Source: path, Payload: name + ".tar.gz"}}})
		files["backup_x/volumes/"+name+".tar.gz"] = tarGz(t, map[string][]byte{"f": []byte("old")})
	}
	if files["backup_x/manifest.json"], err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "b.tar.gz")
	if err := os.WriteFile(archive, tarGz(t, files), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name string
		args []string
		want ledger.Result
	}{
		{"some refused", []string{"--allow-bind", filepath.Join(dir, "a")}, ledger.ResultOK},
		{"all refused", nil, ledger.ResultFailed},
	} {
		got, out, err := runHomebutler(t, "", nil, append([]string{"restore", archive}, tt.args...)...)
		if len(got) != 1 || got[0].Tool != "backup_restore" || got[0].Result != tt.want {
			t.Errorf("%s: recorded %+v, want %s\n%s", tt.name, got, tt.want, out)
		}
		if (err == nil) != (tt.want == ledger.ResultOK) {
			t.Errorf("%s: the command returned %v\n%s", tt.name, err, out)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "a", "f")); string(data) != "old" {
		t.Errorf("a was not restored: %q", data)
	}
}
