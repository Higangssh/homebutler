package backup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Higangssh/homebutler/internal/install"
)

// An update moves the app's data and copies it. Neither can go on beside a job
// that reads all of it or replaces it.
func TestAnAppAnotherJobHasIsNotBackedUpOrRestored(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := newSite(t, map[string]map[string]string{"data": {"db": "1"}}, "data")
	list := filepath.Join(install.BaseDir(), "installed.json")
	if err := errors.Join(os.MkdirAll(filepath.Dir(list), 0o755),
		os.WriteFile(list, fmt.Appendf(nil, `{"gitea":{"name":"gitea","path":%q,"port":"3000"}}`, s.dir), 0o644)); err != nil {
		t.Fatal(err)
	}
	lock, err := install.LockApp("gitea", "an update")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()

	if _, err := Restore(s.archive, RestoreOptions{AllowBind: []string{s.dir}}); !errors.Is(err, install.ErrAppBusy) {
		t.Errorf("a restore: %v", err)
	}
	sources := []string{filepath.Join(s.dir, "data")}
	if runtime.GOOS == "darwin" { // as some versions of Docker Desktop have it
		sources = append(sources, "/host_mnt"+sources[0])
	}
	for _, source := range sources {
		composeDocker(t, nil, composeContainer{project: "p", service: "web", running: true, mounts: []Mount{bind(source, "/data")}})
		if _, err := Run(t.TempDir(), "", RetentionConfig{}, nil); !errors.Is(err, install.ErrAppBusy) {
			t.Errorf("a backup of %s: %v", source, err)
		}
	}
}
