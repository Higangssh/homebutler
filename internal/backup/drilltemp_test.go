package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/filelock"
)

// A drill clears the temporary folder of what earlier ones left. That of whoever
// runs the tests is none of its business.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "homebutler-test-")
	if err != nil {
		panic(err)
	}
	os.Setenv("TMPDIR", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestADrillRemovesWhatEarlierOnesLeftInTheTemporaryFolder(t *testing.T) {
	for _, dockerWorks := range []bool{true, false} {
		tmp := t.TempDir()
		t.Setenv("TMPDIR", tmp)
		mounts, fails := "/data,"+tmp+"/homebutler-drill-mounts-111/data", ""
		if !dockerWorks {
			fails = "; exit 1"
		}
		drillDocker(t, `"ps --all") echo '`+mounts+`'`+fails+` ;;
"network create") exit 1 ;;`)

		dir := func(name string, mode os.FileMode, age time.Duration) string {
			path := filepath.Join(tmp, name)
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(path, "data", "db"), "x")
			when := time.Now().Add(-age)
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, when, when); err != nil {
				t.Fatal(err)
			}
			return name
		}
		const gone, days = 1 << 30, 48 * time.Hour
		leftovers := []string{
			dir("homebutler-drill-3692854608", 0o700, days),
			dir("homebutler-drill-mounts-3226129951", 0o700, days),
			dir("homebutler-drill-manifest-3226129952", 0o700, days),
			dir(fmt.Sprintf("homebutler-drill-mounts-%d-0123abcd-1", gone), 0o700, 0),
			dir(fmt.Sprintf("homebutler-drill-sqlite-%d-0123abcd-1", os.Getpid()), 0o755, 0),
		}
		stay := []string{
			dir("homebutler-drill-mounts-111", 0o700, days),   // a container still has it
			dir("homebutler-drill-mounts-222", 0o700, 0),      // its drill may be running
			dir("homebutler-drill-mounts-333", 0o755, days),   // no drill made it like that
			dir("homebutler-drill-mounts-notes", 0o700, days), // nor this
			dir("homebutler-drill-notes", 0o700, days),
			dir(fmt.Sprintf("homebutler-drill-mounts-%d-0123abcd-1", os.Getppid()), 0o700, days),
			dir(fmt.Sprintf("homebutler-drill-mounts-%d-0123abcd-2", gone), 0o700, days),
			"homebutler-drill-mounts-444", "homebutler-drill-mounts-555",
		}
		// The drill of another container, whose process has no number here.
		held, err := os.Open(filepath.Join(tmp, stay[6]))
		if err != nil {
			t.Fatal(err)
		}
		if err := filelock.Try(held); err != nil {
			t.Fatal(err)
		}
		file, precious := filepath.Join(tmp, stay[7]), t.TempDir()
		writeFile(t, file, "a file")
		writeFile(t, filepath.Join(precious, "f"), "x")
		for path, mode := range map[string]os.FileMode{file: 0o600, precious: 0o700} {
			when := time.Now().Add(-days)
			if err := errors.Join(os.Chmod(path, mode), os.Chtimes(path, when, when)); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(precious, filepath.Join(tmp, stay[8])); err != nil {
			t.Fatal(err)
		}
		// One this process has under way, for another backup folder.
		running, remove, err := newJob(context.Background(), "drill", "/elsewhere").temp("mounts")
		if err != nil {
			t.Fatal(err)
		}
		stay = append(stay, filepath.Base(running))

		if _, err := RunDrill("gitea", DrillOptions{Archive: createDrillArchive(t, []ServiceInfo{{Name: "gitea", Image: "g"}})}); err != nil {
			t.Fatal(err)
		}
		held.Close()
		if !dockerWorks { // it cannot say what is in use
			stay = append(stay, leftovers...)
		}
		var names []string
		entries, _ := os.ReadDir(tmp)
		for _, e := range entries {
			names = append(names, e.Name())
		}
		slices.Sort(stay)
		if !slices.Equal(names, stay) {
			t.Errorf("docker works: %v\nleft %q\nwant %q", dockerWorks, names, stay)
		}
		if _, err := os.Stat(filepath.Join(precious, "f")); err != nil {
			t.Error(err)
		}
		if err := remove(); err != nil {
			t.Error(err)
		}
	}
}

// The temporary folder is everybody's, and root may remove anything in it.
func TestADrillLeavesTheTemporaryFoldersOfOtherUsers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a file has no uid there")
	}
	dir := filepath.Join(t.TempDir(), "homebutler-drill-mounts-3226129951")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(dir, when, when); err != nil {
		t.Fatal(err)
	}
	if !isLeftoverTemp(dir) {
		t.Fatal("not taken for a leftover of this user")
	}
	saved := effectiveUser
	effectiveUser = func() int { return os.Geteuid() + 1 }
	t.Cleanup(func() { effectiveUser = saved })
	if isLeftoverTemp(dir) {
		t.Error("taken for a leftover, and it is another user's")
	}
}
