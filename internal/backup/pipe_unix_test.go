//go:build !windows

package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/base64"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/util"
)

// inTime fails a test that hangs, which is what opening a named pipe does.
func inTime(t *testing.T, do func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); do() }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("it hangs, as opening a named pipe does")
	}
}

func mkfifo(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func wantPipe(t *testing.T, path string, mode os.FileMode) os.FileInfo {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode() != fs.ModeNamedPipe|mode {
		t.Errorf("%s is %v, want a pipe with mode %v", path, info.Mode(), mode)
	}
	return info
}

func volumesOf(s site) string {
	return filepath.Join(filepath.Dir(s.dir), "bk", "backup_x", "volumes")
}

// repack makes the site's archive again, after a payload was changed.
func repack(t *testing.T, s *site) {
	t.Helper()
	if _, err := util.RunCmd("tar", "czf", s.archive, "-C", filepath.Join(filepath.Dir(s.dir), "bk"), "backup_x"); err != nil {
		t.Fatal(err)
	}
}

// A pipe in a mount gave a backup that said it was complete, and that no restore
// took. The backup here is a real one, with a real tar.
func TestAFolderWithAPipeIsBackedUpAndRestored(t *testing.T) {
	source := tree(t, filepath.Join(t.TempDir(), "data"), map[string]string{"f": "old", "priv/g": "x"})
	pipe := filepath.Join(source, "priv", "pipe")
	mkfifo(t, pipe, 0o620)
	owner := os.Geteuid()
	if owner == 0 {
		owner = 1234
		if err := os.Lchown(pipe, owner, 4321); err != nil {
			t.Fatal(err)
		}
	}
	then := time.Date(2021, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := os.Chtimes(pipe, then, then); err != nil {
		t.Fatal(err)
	}
	composeDocker(t, nil, composeContainer{project: "p", service: "web", running: true, mounts: []Mount{bind(source, "/data")}})

	inTime(t, func() {
		made, err := Run(t.TempDir(), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if len(made.Warnings) > 0 {
			t.Errorf("the backup warns: %q", made.Warnings)
		}
		if err := os.WriteFile(filepath.Join(source, "f"), []byte("new"), 0o644); err != nil {
			t.Fatal(err)
		}
		execDocker = noDocker
		result, err := Restore(made.Archive, RestoreOptions{AllowBind: []string{source}})
		if err != nil {
			t.Fatal(err)
		}
		if said := strings.Join(result.Warnings, "\n"); strings.Contains(said, "pipe") {
			t.Errorf("the restore warns: %q", said)
		}
	})
	if data, _ := os.ReadFile(filepath.Join(source, "f")); string(data) != "old" {
		t.Errorf("f holds %q", data)
	}
	info := wantPipe(t, pipe, 0o620)
	if uid, _ := ownerOf(info); uid != owner {
		t.Errorf("the pipe belongs to %d, want %d", uid, owner)
	}
	if !info.ModTime().Equal(then) {
		t.Errorf("the pipe is of %v, want %v", info.ModTime(), then)
	}
}

// The archive is made by hand: GNU tar stores such a pipe as two, and other tars as
// one with a link to it.
func TestAPipeWithTwoNamesStaysOne(t *testing.T) {
	archive, dest := filepath.Join(t.TempDir(), "a.tar.gz"), t.TempDir()
	writeTarGz(t, archive, []tarMember{
		{name: "./pipe", typeflag: tar.TypeFifo, mode: 0o620},
		{name: "./same", typeflag: tar.TypeLink, linkname: "./pipe"},
	})
	if _, err := extractTree(context.Background(), archive, dest, extractOptions{noPipe: func(rel string) { t.Errorf("%s is left out", rel) }}); err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(wantPipe(t, filepath.Join(dest, "pipe"), 0o620), wantPipe(t, filepath.Join(dest, "same"), 0o620)) {
		t.Error("it came back as two pipes")
	}
}

// FAT and Windows have no pipes. Everything else is still worth restoring.
func TestAPipeTheFilesystemCannotHoldIsLeftOutAndNamed(t *testing.T) {
	saved := makePipe
	t.Cleanup(func() { makePipe = saved })
	for _, no := range []error{syscall.EPERM, syscall.EOPNOTSUPP, syscall.ENOSYS} {
		makePipe = func(string) error { return no }
		s := oneSite(t)
		target := s.path("data")
		writeTarGz(t, payloadOf(target, volumesOf(s)), []tarMember{
			{name: "./", typeflag: tar.TypeDir, mode: 0o755},
			{name: "./pipe", typeflag: tar.TypeFifo},
			{name: "./same", typeflag: tar.TypeLink, linkname: "./pipe"},
			{name: "./f", typeflag: tar.TypeReg, body: "restored"},
		})
		repack(t, &s)
		result, err := s.restore()
		if err != nil {
			t.Fatalf("%v: %v", no, err)
		}
		wantContents(t, target, "f=restored")
		if said := strings.Join(result.Warnings, "\n"); !strings.Contains(said, filepath.Join(target, "pipe")+", "+filepath.Join(target, "same")) {
			t.Errorf("%v: warnings %q do not name the pipe", no, said)
		}
	}
	makePipe = func(string) error { return syscall.ENOSPC }
	archive := filepath.Join(t.TempDir(), "a.tar.gz")
	writeTarGz(t, archive, []tarMember{{name: "./pipe", typeflag: tar.TypeFifo}})
	if _, err := extractTree(context.Background(), archive, t.TempDir(), extractOptions{noPipe: func(string) { t.Error("a full disk passes for one without pipes") }}); err == nil {
		t.Error("a full disk is no error")
	}
}

// homebutler opens the manifest and the payloads by name. A pipe among them, in an
// archive somebody else made, would keep it waiting for ever.
func TestAPipeForOneOfHomebutlersOwnFilesIsRefused(t *testing.T) {
	for _, name := range []string{"manifest.json", "volumes/data.tar.gz", "compose/p/docker-compose.yml"} {
		archive := filepath.Join(t.TempDir(), "backup_2026-04-05_1200.tar.gz")
		writeTarGz(t, archive, []tarMember{
			{name: "backup_2026-04-05_1200/", typeflag: tar.TypeDir, mode: 0o755},
			{name: "backup_2026-04-05_1200/" + name, typeflag: tar.TypeFifo},
		})
		inTime(t, func() {
			if _, err := Restore(archive, RestoreOptions{}); err == nil || !strings.Contains(err.Error(), "named pipe") {
				t.Errorf("restore with a pipe for %s: %v", name, err)
			}
			if _, _, err := extractAndReadManifest(archive, t.TempDir()); err == nil || !strings.Contains(err.Error(), "named pipe") {
				t.Errorf("drill with a pipe for %s: %v", name, err)
			}
		})
	}
}

func TestADeviceIsStillRefusedBeforeAnythingChanges(t *testing.T) {
	for _, typeflag := range []byte{tar.TypeChar, tar.TypeBlock} {
		s := oneSite(t)
		target := s.path("data")
		before := contents(t, target)
		writeTarGz(t, payloadOf(target, volumesOf(s)), []tarMember{
			{name: "./", typeflag: tar.TypeDir, mode: 0o755},
			{name: "./pipe", typeflag: tar.TypeFifo},
			{name: "./null", typeflag: typeflag},
		})
		repack(t, &s)
		if _, err := s.restore(); err == nil || !strings.Contains(err.Error(), "null") || !strings.Contains(err.Error(), "nothing was changed") {
			t.Errorf("type %c: %v", typeflag, err)
		}
		wantContents(t, target, before)
		wantNothingLeft(t, s.dir)
	}
}

func TestADrillStartsAnAppWithAPipeInItsData(t *testing.T) {
	calls := drillDocker(t, `"image inspect") echo '[]' ;;
"run -d") for a; do case $a in *:/data) ls -l "${a%:/data}/db.sqlite3" >&2 ;; esac; done; exit 1 ;;`)
	dir := t.TempDir()
	data := tree(t, filepath.Join(dir, "data"), map[string]string{"f": "x"})
	mkfifo(t, filepath.Join(data, "db.sqlite3"), 0o600) // named as what a drill looks into
	root := filepath.Join(dir, "backup_2026-04-05_1200")
	writeFile(t, filepath.Join(root, "manifest.json"), `{"services":[{"name":"gitea","image":"gitea/gitea:1","mounts":[{"type":"volume","name":"data","destination":"/data"}]}]}`)
	if err := os.MkdirAll(filepath.Join(root, "volumes"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"czf", filepath.Join(root, "volumes", "data.tar.gz"), "-C", data, "."}, {"czf", root + ".tar.gz", "-C", dir, filepath.Base(root)}} {
		if _, err := util.RunCmd("tar", args...); err != nil {
			t.Fatal(err)
		}
	}
	inTime(t, func() {
		result, err := RunDrill("gitea", DrillOptions{Archive: root + ".tar.gz"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(calls(), "run -d") || !strings.Contains(result.Error, "prw-------") {
			t.Errorf("the app was not started with the pipe: %s", result.Error)
		}
	})
}

// What GNU tar makes of a file of 5 MB of nothing and then "end": the first in its
// own format, the second in that of POSIX.
const (
	sparseGNU = "H4sIAAAAAAAAA+3VQQqDMBBA0ax7ipxATZyYg/QEgbooFBW1969KS9EWXZQg0v82CUlghgyTJKmKLht456ZxsBynuXG5seK9scWw7r01Srv4qSl17/rQaq3auu7Xzm3tH1SSNrdwraLGGAtciKzU387rbzKfe6WzqFk9/Xn9w2nvDLCnJO2a0HZlzBjb/S+L/i9yJ0qfYyb1snv/j8+ffLmR97rMfsofAsjnZlldeAEAAAAAAAAAAAAAADi4B4/1aG0AKAAA"
	sparsePAX = "H4sIAAAAAAAAA+3W0U6DMBQGYK77FDxBOee0pXCxW/XKmBgfoHG9wGxsgZksPr3dphEwE00Ap5zvhqUdacnhP0Umd25/493SV3Uio1FAkGp9vAbdK6CCCI1C0tYipREgKGOjeD/Odtqe652rwlamWOsCUR6vd8XaL9DmNtdpnqZSA2iTWRQKYvd5Eo+TmQi3Pp699befi32PTMZf45Bxa8zZ/B9+t/OPRBjFZvytfeS/2mx2X/2vb777cH+EbPb/7coV5fBr/Lz/oyLD/X8K3P/nTY4V+oa+/ANQJ/9EKnz/TZLJmfd/x0mdtdb5X29dVfvB1+jLP1nbPf+NUnz+T4Eovr59kKfKy7V72lQLFJ3RogyjIChrjpYuHP3y7Z0RCptzlXerunjxC0OaskwL/sy4UDIJZbs/Vu2qWHmJNHwX6Mk/hmJ28m8o1Xz+T4HEKaIgtHgPK3CsZsOXS642Y4wxxhhjjDHG2D/2Cp19ZxIAKAAA"
)

func TestSparseFiles(t *testing.T) {
	for name, encoded := range map[string]string{"gnu": sparseGNU, "pax": sparsePAX} {
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		archive := filepath.Join(t.TempDir(), "a.tar.gz")
		if err := os.WriteFile(archive, data, 0o600); err != nil {
			t.Fatal(err)
		}
		dest := t.TempDir()
		if _, err := extractTree(context.Background(), archive, dest, extractOptions{}); err != nil {
			t.Errorf("%s: a folder: %v", name, err)
		}
		got, _ := os.ReadFile(filepath.Join(dest, "sparse"))
		if len(got) != 5<<20+4 || strings.Trim(string(got), "\x00") != "end\n" {
			t.Errorf("%s: %d bytes that end in %q", name, len(got), got[max(0, len(got)-4):])
		}
		if _, err := checkPayload(context.Background(), archive, func(string) bool { return false }); err == nil || !strings.Contains(err.Error(), "sparse") {
			t.Errorf("%s: a volume, whose tar cannot read it: %v", name, err)
		}
	}
}

// Neither is made by homebutler; an archive packed by hand can have both.
func TestAGlobalHeaderAndAContiguousFileAreNoReasonToRefuse(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "a.tar.gz")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, err := range []error{
		tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": "x"}}),
		tw.WriteHeader(&tar.Header{Typeflag: tar.TypeCont, Name: "./f", Mode: 0o644, Size: 1}),
		func() error { _, err := tw.Write([]byte("x")); return err }(),
		tw.Close(), gz.Close(), f.Close(),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	dest := t.TempDir()
	if err := extractTarGz(archive, dest); err != nil {
		t.Fatal(err)
	}
	wantContents(t, dest, "f=x")
}

// tarOf puts a tar on PATH that archives these members, whatever it is asked for.
// It takes root to make a device for a real one to find.
func tarOf(t *testing.T, members ...tarMember) {
	t.Helper()
	real, err := exec.LookPath("tar")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeTarGz(t, filepath.Join(dir, "members"), members)
	script := `#!/bin/sh
case $1 in
czf) cat "${0%/*}/members" >"$2" ;;
cf) gzip -dc <"${0%/*}/members" >"$2" ;;
*) exec ` + real + ` "$@" ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "tar"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A restore refuses such an archive, or a drill does, and the owner heard of it
// when the data was needed.
func TestABackupNamesADevice(t *testing.T) {
	folder := tarMember{name: "./", typeflag: tar.TypeDir, mode: 0o755}
	one := []tarMember{folder, {name: "./sub/null", typeflag: tar.TypeChar}}
	two := append(one, tarMember{name: "./sda", typeflag: tar.TypeBlock})
	source := tree(t, filepath.Join(t.TempDir(), "data"), map[string]string{"f": "x"})
	for _, tt := range []struct {
		mount   Mount
		members []tarMember
		want    []string // of the one warning, or none
	}{
		{bind(source, "/data"), one, []string{source + " holds sub/null, which is a device", "cannot be restored", "--exclude " + source}},
		{bind(source, "/data"), two, []string{source + " holds 2 devices, such as sub/null", "cannot be restored"}},
		{volume("v", "/data"), one, []string{"v holds sub/null, which is a device", "drill"}},
		{bind(source, "/data"), []tarMember{folder, {name: "./f", typeflag: tar.TypeReg}, {name: "./pipe", typeflag: tar.TypeFifo}}, nil},
	} {
		volumes := composeDocker(t, nil, composeContainer{project: "p", service: "web", running: true, mounts: []Mount{tt.mount}})
		tree(t, filepath.Join(volumes, "v"), map[string]string{"f": "x"})
		tarOf(t, tt.members...)
		for _, opts := range []Options{{}, {NoPause: true}} { // looked at before it is compressed, and after
			result, err := Run(t.TempDir(), opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Warnings) != min(len(tt.want), 1) {
				t.Errorf("%s: warnings %q", mountTarget(tt.mount), result.Warnings)
				continue
			}
			for _, want := range tt.want {
				if !strings.Contains(result.Warnings[0], want) {
					t.Errorf("%s: warning %q does not say %q", mountTarget(tt.mount), result.Warnings[0], want)
				}
			}
		}
	}
}

// The user who runs the backup cannot see it, and only what was archived says that
// it is there.
func TestABackupNamesADeviceInAFolderThisUserCannotOpen(t *testing.T) {
	source := tree(t, filepath.Join(t.TempDir(), "data"), map[string]string{"f": "x", "sec/key": "x"})
	closed(t, filepath.Join(source, "sec"))
	newRootDocker(t, composeContainer{project: "p", service: "web", running: true, mounts: []Mount{bind(source, "/data")}})
	tarOf(t, tarMember{name: "./", typeflag: tar.TypeDir, mode: 0o755}, tarMember{name: "./sec/null", typeflag: tar.TypeChar})
	for _, opts := range []Options{{}, {NoPause: true}} {
		result, err := Run(t.TempDir(), opts)
		if err != nil {
			t.Fatal(err)
		}
		if said := strings.Join(result.Warnings, "\n"); !strings.Contains(said, source+" holds sec/null, which is a device") {
			t.Errorf("warnings %q", said)
		}
	}
}

// With a real device and a real tar, which takes root.
func TestADeviceIsFoundInWhatARealTarMade(t *testing.T) {
	source := tree(t, filepath.Join(t.TempDir(), "data"), map[string]string{"f": "x"})
	if out, err := exec.Command("mknod", filepath.Join(source, "null"), "c", "1", "3").CombinedOutput(); err != nil {
		t.Skipf("this user cannot make a device: %s", out)
	}
	composeDocker(t, nil, composeContainer{project: "p", service: "web", running: true, mounts: []Mount{bind(source, "/data")}})
	result, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if said := strings.Join(result.Warnings, "\n"); !strings.Contains(said, source+" holds null, which is a device") {
		t.Errorf("warnings %q", said)
	}
	if result, err := Run(t.TempDir(), Options{Exclude: []string{source}}); err == nil && len(result.Warnings) > 0 {
		t.Errorf("warnings %q about a folder that was left out", result.Warnings)
	}
}

func TestABackupSaysWhenItsCopyCannotBeReadBack(t *testing.T) {
	source := tree(t, filepath.Join(t.TempDir(), "data"), map[string]string{"f": "x"})
	composeDocker(t, nil, composeContainer{project: "p", service: "web", running: true, mounts: []Mount{bind(source, "/data")}})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tar"), []byte("#!/bin/sh\nhead -c 2000 /dev/urandom >\"$2\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	result, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if said := strings.Join(result.Warnings, "\n"); !strings.Contains(said, source+": the copy in this backup could not be read back") {
		t.Errorf("warnings %q", said)
	}
}

// An app can write in the folder that a restore cannot rename, where a restore
// that was cut off leaves its notes.
func TestAPipeForANoteOfARestoreIsNotRead(t *testing.T) {
	_, b, j := inPlaceSite(t)
	left := filepath.Join(b.path, stagePrefix+"0-0000dead")
	if err := os.MkdirAll(left, 0o755); err != nil {
		t.Fatal(err)
	}
	mkfifo(t, filepath.Join(left, "kept"), 0o600)
	inTime(t, func() {
		if err := b.keep(j); err != nil {
			t.Error(err)
		}
	})
	if _, err := os.Lstat(left); !os.IsNotExist(err) {
		t.Errorf("%s is still there", left)
	}
}
