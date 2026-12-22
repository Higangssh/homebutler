//go:build !windows

package install

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/Higangssh/homebutler/internal/filelock"
)

// theirApp is gitea as another user installed it. This user's homebutler has no
// such app.
func theirApp(t *testing.T) (dir, lock string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	apps := filepath.Join(t.TempDir(), ".homebutler", "apps")
	dir = filepath.Join(apps, "gitea")
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docker-compose.yml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, filepath.Join(apps, ".gitea.lock")
}

func TestAJobOfAnotherUserHasTheApp(t *testing.T) {
	dir, lock := theirApp(t)
	mine := os.Getenv("HOME")
	theirs := filepath.Dir(filepath.Dir(filepath.Dir(dir)))
	data := []string{filepath.Join(dir, "data")}

	// Their update, and then a backup by this user, such as root.
	t.Setenv("HOME", theirs)
	update, err := LockApp("gitea", "an update")
	if err != nil || update.File() == nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", mine)
	if _, err := LockData(data, "a backup"); !errors.Is(err, ErrAppBusy) || !strings.Contains(err.Error(), "an update (pid ") {
		t.Errorf("a backup during their update: %v", err)
	}
	update.Release()

	// The other way round, also when no job of theirs ever made the file.
	for _, made := range []bool{true, false} {
		if !made {
			if err := os.Remove(lock); err != nil {
				t.Fatal(err)
			}
		}
		before, _ := os.ReadFile(lock)
		old := syscall.Umask(0o077)
		release, err := LockData(append(data, data...), "a backup")
		syscall.Umask(old)
		if err != nil {
			t.Fatal(err)
		}
		if after, _ := os.ReadFile(lock); string(after) != string(before) {
			t.Errorf("wrote %q into their file", after)
		}
		if info, err := os.Stat(lock); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("the lock is not only theirs: %v, %v", info, err)
		}
		t.Setenv("HOME", theirs)
		if _, err := LockApp("gitea", "an update"); !errors.Is(err, ErrAppBusy) {
			t.Errorf("their update during a backup: %v", err)
		}
		t.Setenv("HOME", mine)
		release()
		if l, err := LockApp("gitea", "a purge"); err != nil {
			t.Errorf("after the backup: %v", err)
		} else {
			l.Release()
		}
	}
}

func TestAnUpdateOfAnotherUserThatWasCutOff(t *testing.T) {
	dir, _ := theirApp(t)
	note := filepath.Join(dir, ".update", UpdateNoteName)
	if err := os.Mkdir(filepath.Dir(note), 0o700); err != nil {
		t.Fatal(err)
	}
	data := []string{filepath.Join(dir, "data")}
	for says, want := range map[string]string{
		`{"state":"switching","finished":false}`:       `was cut off ("switching")`,
		`{"state":"\u001b[2Jswitch","finished":false}`: `was cut off ("\x1b[2Jswitch")`,
		`{"state":"upda`:                      "cannot be read",
		`{"state":"updated","finished":true}`: "",
	} {
		if err := os.WriteFile(note, []byte(says), 0o600); err != nil {
			t.Fatal(err)
		}
		release, err := LockData(data, "a restore")
		if (err != nil) != (want != "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", says, err)
		}
		if err == nil {
			release()
		}
	}
	if os.Getuid() == 0 {
		return
	}
	// This user may not look, so there is nothing to go by.
	if err := os.Chmod(filepath.Dir(note), 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Dir(note), 0o700)
	release, err := LockData(data, "a backup")
	if err != nil {
		t.Fatal(err)
	}
	release()
}

// Root opens these files in a folder that somebody else can write to.
func TestAPlantedLockFileIsLeftAlone(t *testing.T) {
	dir, lock := theirApp(t)
	data := []string{filepath.Join(dir, "data")}
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("precious"), 0o640); err != nil {
		t.Fatal(err)
	}
	nowhere := filepath.Join(t.TempDir(), "made")
	for name, plant := range map[string]func() error{
		"a link to a file":    func() error { return os.Symlink(victim, lock) },
		"a link to no file":   func() error { return os.Symlink(nowhere, lock) },
		"a second name of it": func() error { return os.Link(victim, lock) },
		"a pipe":              func() error { return syscall.Mkfifo(lock, 0o644) },
	} {
		if err := plant(); err != nil {
			t.Fatal(err)
		}
		held, err := os.Open(victim)
		if err != nil {
			t.Fatal(err)
		}
		if name == "a link to a file" { // which would block the app
			if err := filelock.Try(held); err != nil {
				t.Fatal(err)
			}
		}
		release, err := LockData(data, "a backup")
		if err != nil {
			t.Errorf("%s: %v", name, err)
		} else {
			release()
		}
		held.Close()
		if got, _ := os.ReadFile(victim); string(got) != "precious" {
			t.Errorf("%s: the file it leads to has %q", name, got)
		}
		if info, _ := os.Stat(victim); info.Mode().Perm() != 0o640 {
			t.Errorf("%s: the file it leads to has mode %v", name, info.Mode())
		}
		if _, err := os.Lstat(nowhere); err == nil {
			t.Errorf("%s: made the file it leads to", name)
		}
		if err := os.Remove(lock); err != nil {
			t.Fatal(err)
		}
	}
	// A note that is a pipe would keep a backup waiting for good.
	if err := os.Mkdir(filepath.Join(dir, ".update"), 0o755); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(dir, ".update", UpdateNoteName)
	if err := syscall.Mkfifo(note, 0o644); err != nil {
		t.Fatal(err)
	}
	writer, err := os.OpenFile(note, os.O_RDWR, 0) // and says nothing
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := LockData(data, "a backup"); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Errorf("a note that is a pipe: %v", err)
	}
}

// Whoever can open the lock file can hold it. A user without docker did, and no
// backup by root was made of any app.
func TestOnlyTheAppsUserCanOpenItsLock(t *testing.T) {
	dir, lock := theirApp(t)
	mine, theirs := os.Getenv("HOME"), filepath.Dir(filepath.Dir(filepath.Dir(dir)))
	jobs := map[string]func() (func(), error){
		"a job of theirs": func() (func(), error) {
			t.Setenv("HOME", theirs)
			l, err := LockApp("gitea", "an update")
			return l.Release, err
		},
		"a backup by root": func() (func(), error) {
			t.Setenv("HOME", mine)
			return LockData([]string{filepath.Join(dir, "data")}, "a backup")
		},
	}
	defer syscall.Umask(syscall.Umask(0))
	for name, job := range jobs {
		for _, before := range []fs.FileMode{0, 0o644, 0o666} { // none, one of 1.16.0
			if err := os.Remove(lock); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			if before != 0 {
				if err := os.WriteFile(lock, nil, before); err != nil {
					t.Fatal(err)
				}
			}
			release, err := job()
			if err != nil {
				t.Fatal(err)
			}
			if info, err := os.Stat(lock); err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("%s, and a file of mode %v: %v, %v", name, before, info.Mode(), err)
			}
			release()
		}
	}
}

// A run with sudo in the user's home makes files of root's, which that user has to
// be able to lock too. What else of root's lies there is not given away.
func TestRootGivesTheLockToTheAppsUser(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	const uid = 1234
	dir, lock := theirApp(t)
	apps := filepath.Dir(dir)
	home := filepath.Dir(filepath.Dir(apps))
	for _, inner := range []int{uid, 0} { // or made with sudo as well
		for _, p := range []string{home, filepath.Dir(apps), apps, dir} {
			who := inner
			if p == home {
				who = uid
			}
			if err := os.Chown(p, who, who); err != nil {
				t.Fatal(err)
			}
		}
		for _, c := range []struct {
			says string
			mode fs.FileMode
			uid  int
			want fs.FileMode
		}{
			{"none", 0, uid, 0o600},
			{"", 0o644, uid, 0o600},
			{"an update (pid 1, since x)", 0o644, uid, 0o600},
			{"secret", 0o600, 0, 0o600},
			{"secret", 0o640, 0, 0o640},
		} {
			for _, own := range []bool{true, false} {
				_ = os.Remove(lock)
				if c.mode != 0 {
					if err := os.WriteFile(lock, []byte(c.says), c.mode); err != nil {
						t.Fatal(err)
					}
				}
				var release func()
				if own { // with sudo, which can keep HOME
					t.Setenv("HOME", home)
					l, err := LockApp("gitea", "a backup")
					if err != nil || l.File() == nil {
						t.Fatal(err)
					}
					release = l.Release
				} else {
					t.Setenv("HOME", t.TempDir())
					var err error
					if release, err = LockData([]string{dir}, "a backup"); err != nil {
						t.Fatal(err)
					}
				}
				info, err := os.Stat(lock)
				if err != nil {
					t.Fatal(err)
				}
				if got, _, _ := fileOwner(info); got != c.uid || info.Mode().Perm() != c.want {
					t.Errorf("inner folders of %d, a file %+v, own %v: now of %d, %v", inner, c, own, got, info.Mode())
				}
				release()
			}
		}
	}
}

// With sudo the file may be in a folder where another user can put a link.
func TestLockAppFollowsNoLink(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(BaseDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(BaseDir(), ".gitea.lock")); err != nil {
		t.Fatal(err)
	}
	l, err := LockApp("gitea", "an update")
	if err != nil {
		t.Fatal(err)
	}
	l.Release()
	info, _ := os.Stat(victim)
	if got, _ := os.ReadFile(victim); string(got) != "precious" || info.Mode().Perm() != 0o644 {
		t.Errorf("the file it leads to has %q and mode %v", got, info.Mode())
	}
}

func TestAppFolderIn(t *testing.T) {
	for path, want := range map[string]string{
		"/home/a/.homebutler/apps/gitea":             "/home/a/.homebutler/apps/gitea",
		"/home/a/.homebutler/apps/gitea/data/x":      "/home/a/.homebutler/apps/gitea",
		"/home/a/.homebutler/apps":                   "",
		"/home/a/.homebutler/watch/apps/gitea":       "",
		"/home/a/apps/gitea/data":                    "",
		"/":                                          "",
		"/srv/.homebutler/apps/gitea/../../../other": "",
	} {
		if got := appFolderIn(path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}
