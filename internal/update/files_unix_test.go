//go:build linux || darwin

package update

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestACopyHasEverythingTheOriginalHas(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "from"), filepath.Join(dir, "to")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	at := func(parts ...string) string { return filepath.Join(append([]string{from}, parts...)...) }
	must(os.MkdirAll(at("sub", "empty"), 0o755))
	must(os.WriteFile(at("plain"), []byte("text"), 0o640))
	must(os.WriteFile(at("read-only"), []byte("key"), 0o400))
	must(os.WriteFile(at("tool"), nil, 0o755))
	must(os.Chmod(at("tool"), 0o4755|fs.ModeSetuid))
	must(os.Link(at("plain"), at("sub", "same")))
	must(os.Symlink("../plain", at("sub", "link")))
	must(os.Symlink("nowhere", at("dangling")))
	must(unix.Mkfifo(at("pipe"), 0o600))
	must(os.Chmod(at("sub"), 0o1777|fs.ModeSticky))

	// 64 MB with a little in the middle and at the end.
	f, err := os.Create(at("holes"))
	must(err)
	_, err = f.WriteAt([]byte("middle"), 32<<20)
	must(err)
	_, err = f.WriteAt([]byte("end"), 64<<20)
	must(err)
	must(f.Truncate(80 << 20))
	must(f.Close())

	xattr := unix.Setxattr(at("plain"), "user.note", []byte("kept"), 0) == nil
	then := time.Date(2020, 2, 3, 4, 5, 6, 789000, time.UTC)
	for _, p := range []string{at("plain"), at("holes"), at("sub", "empty"), at("sub"), from} {
		must(os.Chtimes(p, then, then))
	}

	must(newCopier(context.Background()).copy(from, to))

	names := 0
	must(filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		must(err)
		names++
		rel, _ := filepath.Rel(from, p)
		other := filepath.Join(to, rel)
		a, err := os.Lstat(p)
		must(err)
		b, err := os.Lstat(other)
		must(err)
		if a.Mode() != b.Mode() || !a.ModTime().Equal(b.ModTime()) || statOf(a).Uid != statOf(b).Uid || statOf(a).Gid != statOf(b).Gid || statOf(a).Nlink != statOf(b).Nlink {
			t.Errorf("%s: %v %v, copied as %v %v", rel, a.Mode(), a.ModTime(), b.Mode(), b.ModTime())
		}
		switch {
		case d.Type() == fs.ModeSymlink:
			x, _ := os.Readlink(p)
			if y, _ := os.Readlink(other); x != y {
				t.Errorf("%s leads to %s, copied to %s", rel, x, y)
			}
		case d.Type().IsRegular():
			x, err := os.ReadFile(p)
			must(err)
			if y, err := os.ReadFile(other); err != nil || !bytes.Equal(x, y) {
				t.Errorf("%s: other contents (%v)", rel, err)
			}
		}
		return nil
	}))
	if entries, _ := os.ReadDir(to); names != 11 || len(entries) != 7 {
		t.Errorf("%d names, copied to %d at the top", names, len(entries))
	}
	a, _ := os.Stat(filepath.Join(to, "plain"))
	b, _ := os.Stat(filepath.Join(to, "sub", "same"))
	if !os.SameFile(a, b) {
		t.Error("two names of one file became two files")
	}
	if c, _ := os.Stat(filepath.Join(to, "holes")); statOf(c).Blocks*512 > 20<<20 {
		t.Errorf("the holes were filled: %d bytes on disk", statOf(c).Blocks*512)
	}
	if got, _ := getXattr(filepath.Join(to, "plain"), "user.note"); xattr && string(got) != "kept" {
		t.Errorf("extended attribute = %q", got)
	}

	j := fileJob{Op: opMeasure, Dir: dir, Units: []string{"from"}}
	if size, err := j.do(context.Background()); err != nil || size <= 0 || size > 20<<20 {
		t.Errorf("measured %d, %v", size, err)
	}
}

// A file can have a name in each of two folders the app writes to. Copied one
// folder at a time it came back as two files, and a write to one no longer showed
// in the other.
func TestAFileSharedByTwoFoldersStaysOne(t *testing.T) {
	j := fileJob{Dir: t.TempDir(), ID: "1", Units: []string{"config", "data"}}
	for _, d := range []string{"config", "data", ".update/1/copying"} {
		if err := os.MkdirAll(filepath.Join(j.Dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	one, two := filepath.Join(j.Dir, "config", "key"), filepath.Join(j.Dir, "data", "key")
	if err := errors.Join(os.WriteFile(one, []byte("x"), 0o600), os.Link(one, two)); err != nil {
		t.Fatal(err)
	}
	if err := j.copy(context.Background()); err != nil {
		t.Fatal(err)
	}
	a, errA := os.Stat(j.path(snapshotDir, "config", "key"))
	b, errB := os.Stat(j.path(snapshotDir, "data", "key"))
	if err := errors.Join(errA, errB); err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(a, b) {
		t.Error("one file became two")
	}
}

// Every step on the files can be cut short and done again.
func TestASwapCutShortIsFinished(t *testing.T) {
	for done := range 5 { // renames that were made before the kill
		dir := t.TempDir()
		j := fileJob{Dir: dir, ID: "1", Units: []string{"config", "data"}}
		for _, d := range []string{"config", "data", ".update/1/snapshot/config", ".update/1/snapshot/data", ".update/1/failed"} {
			if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
				t.Fatal(err)
			}
			text := "new"
			if len(d) > 6 {
				text = "old"
			}
			if err := os.WriteFile(filepath.Join(dir, d, "db"), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for _, r := range [][2]string{
			{"config", ".update/1/failed/config"}, {".update/1/snapshot/config", "config"},
			{"data", ".update/1/failed/data"}, {".update/1/snapshot/data", "data"},
		}[:done] {
			if err := os.Rename(filepath.Join(dir, r[0]), filepath.Join(dir, r[1])); err != nil {
				t.Fatal(err)
			}
		}
		if done == 3 { // docker makes a folder it does not find
			if err := os.Mkdir(filepath.Join(dir, "data"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for range 2 {
			if err := j.swap(); err != nil {
				t.Fatal(err)
			}
		}
		for _, u := range j.Units {
			live, _ := os.ReadFile(filepath.Join(dir, u, "db"))
			kept, _ := os.ReadFile(filepath.Join(dir, ".update/1/failed", u, "db"))
			if string(live) != "old" || string(kept) != "new" {
				t.Errorf("after %d renames %s is %q, and %q was kept", done, u, live, kept)
			}
		}
	}
}

func TestAModeIsNotSetThroughALink(t *testing.T) {
	file, link := filepath.Join(t.TempDir(), "f"), filepath.Join(t.TempDir(), "link")
	if err := errors.Join(os.WriteFile(file, nil, 0o600), os.Symlink(file, link)); err != nil {
		t.Fatal(err)
	}
	_ = chmod(link, 0o666)
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", info.Mode(), err)
	}
	if err := chmod(file, 0o640); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(file); err != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("mode %v, %v", info.Mode(), err)
	}
}
