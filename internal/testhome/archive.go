package testhome

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// PartialArchive makes an archive that a restore over MCP or from the dashboard
// brings back in part: the data folder of an app installed in this HOME, and a
// host folder nobody allowed. HOME has to be the test's own.
func PartialArchive(t *testing.T) (archive, refused string) {
	t.Helper()
	// An app's folder is compared with the links in it followed.
	home, err := filepath.EvalSymlinks(os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	write := func(path string, data []byte) {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, data, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	apps := filepath.Join(home, ".homebutler", "apps")
	app := filepath.Join(apps, "gitea")
	data := filepath.Join(app, "data")
	write(filepath.Join(apps, "installed.json"), fmt.Appendf(nil, `{"gitea":{"name":"gitea","path":%q,"port":"3000"}}`, app))
	write(filepath.Join(app, "docker-compose.yml"), fmt.Appendf(nil, "services:\n  gitea:\n    volumes:\n      - %s:/data\n", data))
	write(filepath.Join(data, "f"), []byte("now"))

	refused = "/nonexistent/data"
	mount := `{"name":%q,"mounts":[{"type":"bind","name":%q,"source":%q,"payload":"p.tar.gz"}]}`
	manifest := fmt.Appendf(nil, `{"services":[`+mount+`,`+mount+`]}`, "gitea", data, data, "notes", refused, refused)
	archive = filepath.Join(t.TempDir(), "b.tar.gz")
	write(archive, tarOf(t, "backup_x/manifest.json", manifest, "backup_x/volumes/p.tar.gz", tarOf(t, "f", []byte("old"))))
	return archive, refused
}

// tarOf is a compressed archive of names and what is in them.
func tarOf(t *testing.T, files ...any) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for i := 0; i < len(files); i += 2 {
		data := files[i+1].([]byte)
		err := tw.WriteHeader(&tar.Header{Name: files[i].(string), Mode: 0o644, Size: int64(len(data))})
		if err == nil {
			_, err = tw.Write(data)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
