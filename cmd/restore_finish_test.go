package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/Higangssh/homebutler/internal/testhome"
)

// folderArchive is an archive that asks for each of these paths, a folder with
// the file f in it.
func folderArchive(t *testing.T, paths ...string) string {
	t.Helper()
	m := backup.Manifest{Version: "1"}
	files := map[string][]byte{}
	for i, path := range paths {
		payload := fmt.Sprintf("p%d.tar.gz", i)
		m.Services = append(m.Services, backup.ServiceInfo{Name: fmt.Sprintf("s%d", i), Mounts: []backup.Mount{{Type: "bind", Name: path, Source: path, Payload: payload}}})
		files["backup_x/volumes/"+payload] = tarGz(t, map[string][]byte{"f": []byte("old")})
	}
	var err error
	if files["backup_x/manifest.json"], err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(t.TempDir(), "a backup.tar.gz")
	if err := os.WriteFile(archive, tarGz(t, files), 0o600); err != nil {
		t.Fatal(err)
	}
	return archive
}

// finishArgs runs the command at the end of the output through a shell, and
// returns the arguments homebutler gets from it.
func finishArgs(t *testing.T, out string) []string {
	t.Helper()
	_, end, _ := strings.Cut(out, "finish the restore with this one command")
	_, command, _ := strings.Cut(strings.TrimSpace(end), "\n\n    ")
	command, _, _ = strings.Cut(command, "\n") // the error comes after it
	args, err := exec.Command("sh", "-c", `sudo() { "$@"; }; homebutler() { printf '%s\n' "$@"; }; `+command).Output()
	if err != nil || command == "" {
		t.Fatalf("%q: %v\n%s", command, err, out)
	}
	return strings.Split(strings.TrimSpace(string(args)), "\n")
}

// Somebody who copies the last line into a shell gets everything back, whatever
// their folders are called, and allows nothing else. The flag splits its value at
// commas, so a folder's name could otherwise bring in another path.
func TestTheLastLineOfAPartialRestoreFinishesIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(dir, "a")
	odd := []string{filepath.Join(dir, "it's $HOME; b"), filepath.Join(dir, "c,"+dir+"/victim"), filepath.Join(dir, `d"e`)}
	archive := folderArchive(t, append([]string{first}, odd...)...)

	got, out, err := runHomebutler(t, "", nil, "restore", archive, "--allow-bind", first)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.HasPrefix(out, "Partly restored from: ") || !strings.Contains(out, "NOT RESTORED: 3 folders.") {
		t.Errorf("%s", out)
	}
	if len(got) != 1 || got[0].Result != ledger.ResultOK || !got[0].Partial {
		t.Errorf("recorded %+v, want ok and partial", got)
	}
	args := finishArgs(t, out)

	got, out, err = runHomebutler(t, "", nil, args...)
	if err != nil || !strings.HasPrefix(out, "Restore complete from: ") || strings.Contains(out, "NOT RESTORED") {
		t.Fatalf("%q: %v\n%s", args, err, out)
	}
	for _, path := range odd {
		if data, _ := os.ReadFile(filepath.Join(path, "f")); string(data) != "old" {
			t.Errorf("%s was not restored", path)
		}
	}
	if len(got) != 1 || got[0].Partial {
		t.Errorf("recorded %+v, want a whole restore", got)
	}
	// Allowing the odd one must not have allowed the path after its comma.
	if _, out, _ = runHomebutler(t, "", nil, "restore", folderArchive(t, filepath.Join(dir, "victim")), "--allow-bind", `"`+odd[1]+`"`); !strings.Contains(out, "Nothing was restored") {
		t.Errorf("%s", out)
	}
}

// Somebody whose folder of apps is a link to another disk has the link in every
// path of the archive.
func TestARestoreThroughALinkPrintsTheCommandToo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(dir, "my disk")
	real := filepath.Join(disk, "paper", "data")
	writeFile(t, filepath.Join(real, "f"), "damaged")
	apps := filepath.Join(dir, "apps")
	if err := os.Symlink(disk, apps); err != nil {
		t.Fatal(err)
	}
	asked := filepath.Join(apps, "paper", "data")
	_, out, err := runHomebutler(t, "", nil, "restore", folderArchive(t, asked))
	if err == nil || !strings.Contains(out, "NOT RESTORED: 1 folder.") || !strings.Contains(out, "    "+asked+" (service s0)\n      → a link leads to "+real+"\n") {
		t.Errorf("%v\n%s", err, out)
	}
	args := finishArgs(t, out)
	if _, out, err = runHomebutler(t, "", nil, args...); err != nil || !strings.HasPrefix(out, "Restore complete from: ") {
		t.Fatalf("%q: %v\n%s", args, err, out)
	}
	if data, _ := os.ReadFile(filepath.Join(real, "f")); string(data) != "old" {
		t.Errorf("the folder holds %q", data)
	}
	if info, err := os.Lstat(apps); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is gone: %v, %v", info, err)
	}
}

func TestARestoreNamesWhatItsCommandLeavesOut(t *testing.T) {
	v := &backup.RestoreResult{
		Archive: "/b/x.tar.gz", Status: backup.RestorePartial, Services: []string{"web\x1b[2J"},
		Restored:      []backup.RestoredMount{{Service: "db", Type: "volume", Target: "db"}},
		FinishCommand: "homebutler restore /b/x.tar.gz --allow-bind /srv/web",
		Refused: []backup.RefusedMount{
			{Service: "web", Type: "bind", Target: "/srv/web", NeedsAllowBind: true},
			{Service: "job", Type: "bind", Target: "/srv/web", NeedsAllowBind: true},
			{Service: "web", Type: "file", Target: "/srv/web.conf", NeedsAllowBind: true},
			{Service: "x\nRestore complete", Type: "bind", Target: "/etc\r/x", Reason: "part of the system"},
		},
		Kept: []backup.KeptData{{Target: "db", Volume: "db.before"}},
	}
	out := captureOutput(t, v, false)
	if strings.ContainsAny(out, "\x1b\r") || strings.Contains(out, "\nRestore complete") {
		t.Errorf("a name in the archive steers the terminal: %q", out)
	}
	last := -1
	for _, want := range []string{"Partly restored", "Refused:  4, see the end", "docker volume rm db.before", "Refused 1 mount(s) the archive asked for. The command below leaves them out", "/etc?/x", "part of the system",
		"NOT RESTORED: 1 folder and 1 file.", "/srv/web (service web)", "    homebutler restore /b/x.tar.gz --allow-bind /srv/web\n"} {
		at := strings.Index(out, want)
		if at <= last {
			t.Errorf("%q is missing or not in its place:\n%s", want, out)
		}
		last = at
	}
	if strings.Contains(out[strings.Index(out, "NOT RESTORED"):], "/etc") {
		t.Errorf("a path the command does not allow is among those it does:\n%s", out)
	}

	// Without a command to give, it still says what to do.
	v.FinishCommand = ""
	if out := captureOutput(t, v, false); !strings.Contains(out, "again with --allow-bind for each") {
		t.Errorf("%s", out)
	}
}

func TestAnErrorDoesNotPrintControlCharactersOfTheArchive(t *testing.T) {
	archive := folderArchive(t, "/srv/a\x1b[2J")
	_, out, err := runHomebutler(t, "", nil, "restore", archive, "--service", "gone\x1b[2J")
	if err == nil || strings.Contains(out, "\x1b") {
		t.Errorf("%v: %q", err, out)
	}
	// This one quotes the path, because the archive lies in the folder it asks for.
	folder := filepath.Join(t.TempDir(), "a\x1b[2J")
	writeFile(t, filepath.Join(folder, "f"), "now")
	data, err := os.ReadFile(folderArchive(t, folder))
	if err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(folder, "b.tar.gz")
	writeFile(t, inside, string(data))
	if _, out, err = runHomebutler(t, "", nil, "restore", inside, "--allow-bind", folder); err == nil || strings.Contains(out, "\x1b") || !strings.Contains(out, "is inside") {
		t.Errorf("%v: %q", err, out)
	}
	base := fmt.Errorf("replace /srv/a\x1b[2J: %w\nAlso: b", backup.ErrInterrupted)
	if got := shown(base).Error(); got != "replace /srv/a?[2J: "+backup.ErrInterrupted.Error()+"\nAlso: b" {
		t.Errorf("%q", got)
	}
}

func TestABackupSaysThatFoldersNeedLeaveOnARestore(t *testing.T) {
	testhome.OneAppDocker(t)
	config := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, config, "")
	out, err := oneApp(t, config, "backup", "--to", t.TempDir())
	if err != nil || strings.Count(out, "On host:  1 (folders and files outside Docker). A restore writes to one only when you allow it with --allow-bind") != 1 {
		t.Errorf("%v\n%s", err, out)
	}
	if out := captureOutput(t, &backup.BackupResult{Paused: []backup.PausedContainer{{Container: "a"}}}, false); strings.Contains(out, "On host:") || strings.Contains(out, "unhealthy") {
		t.Errorf("said without a reason:\n%s", out)
	}
	if out := captureOutput(t, &backup.BackupResult{Paused: []backup.PausedContainer{{Container: "a"}, {Container: "b", HealthCheck: true}}}, false); !strings.Contains(out, "unhealthy until its next health check") {
		t.Errorf("%s", out)
	}
}
