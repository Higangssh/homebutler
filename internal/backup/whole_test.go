package backup

import (
	"archive/tar"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// composeContainer is one line of what the stand-in docker knows.
type composeContainer struct {
	project, service string
	running, oneOff  bool
	mounts           []Mount
	readOnly         []string // names of the mounts it cannot write to
}

// composeDocker puts a docker on PATH that knows these containers. A volume is a
// folder under the returned root, and its helper container is a plain tar.
func composeDocker(t *testing.T, configFiles map[string]string, containers ...composeContainer) (volumes string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as docker")
	}
	root := t.TempDir()
	volumes = filepath.Join(root, "vol")
	if err := os.MkdirAll(volumes, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}

	var projects []ComposeProject
	ids, up := map[string][]string{}, map[string][]string{}
	for i, c := range containers {
		if _, ok := ids[c.project]; !ok {
			projects = append(projects, ComposeProject{Name: c.project, ConfigFile: configFiles[c.project]})
		}
		id := fmt.Sprintf("c%d", i)
		oneOff := map[bool]string{true: "True", false: "False"}[c.oneOff]
		// docker lists the newest first.
		line := fmt.Sprintf("%s-%s-%d|%s|%s", c.project, c.service, i, id, oneOff)
		ids[c.project] = append([]string{line}, ids[c.project]...)
		if c.running {
			up[c.project] = append([]string{line}, up[c.project]...)
		}
		var mounts []map[string]any
		for _, m := range c.mounts {
			mounts = append(mounts, map[string]any{"Type": m.Type, "Name": m.Name, "Source": m.Source, "Destination": m.Destination, "RW": !slices.Contains(c.readOnly, m.Name)})
		}
		status := map[bool]string{true: "running", false: "exited"}[c.running]
		answer, err := json.Marshal([]map[string]any{{
			"Id":    id,
			"Name":  "/" + c.project + "-" + c.service,
			"Image": "sha256:" + c.service,
			"State": map[string]any{"Running": c.running, "Status": status, "StartedAt": "2026-12-01T00:00:00Z"},
			"Config": map[string]any{"Image": "app:1", "Env": []string{"DB_PASSWORD=hunter2"}, "Labels": map[string]string{
				"com.docker.compose.service": c.service,
				"com.docker.compose.oneoff":  oneOff,
			}},
			"Mounts": mounts,
		}})
		if err != nil {
			t.Fatal(err)
		}
		write("inspect-"+id, string(answer), 0o644)
	}
	// As compose does, only what is running unless it is asked for the rest.
	running := slices.DeleteFunc(slices.Clone(projects), func(p ComposeProject) bool { return len(up[p.Name]) == 0 })
	for name, list := range map[string][]ComposeProject{"ls": running, "ls--all": projects} {
		data, err := json.Marshal(list)
		if err != nil {
			t.Fatal(err)
		}
		write(name, string(data), 0o644)
	}
	var allUp []string
	for _, lines := range up {
		for _, line := range lines {
			allUp = append(allUp, strings.Split(line, "|")[1])
		}
	}
	every := ""
	for i, c := range containers {
		every += fmt.Sprintf("c%d|%s\n", i, c.project)
	}
	write("ps---all", every, 0o644) // of no project in particular
	write("ps-q", strings.Join(allUp, "\n")+"\n", 0o644)
	for project := range ids {
		write("ps-"+project, strings.Join(up[project], "\n")+"\n", 0o644)
		write("ps-"+project+"--all", strings.Join(ids[project], "\n")+"\n", 0o644)
	}

	// Real compose warns on stderr beside a good answer, so this one does too. A
	// container with a gone- file goes between being listed and being inspected,
	// once.
	write("docker", `#!/bin/sh
root='`+root+`'
all=; project=
for arg; do case $arg in --all) all=--all ;; label=com.docker.compose.project=*) project=${arg##*=} ;; esac; done
case "$1 $2" in
"compose ls") echo 'level=warning msg="a warning"' >&2; cat "$root/ls$all" ;;
"ps --all") cat "$root/ps-$project$all" ;;
"ps -q") cat "$root/ps-q" ;;
"inspect --type")
	shift 3
	printf '['; sep=
	for id; do printf '%s' "$sep"; sed -e 's/^\[//' -e 's/\]$//' "$root/inspect-$id"; sep=,; done
	printf ']' ;;
"volume inspect") echo '[]' ;;
"context inspect") echo unix:///var/run/docker.sock ;;
"image inspect") echo sha256:helper ;;
"pause "*|"unpause "*) echo "$1 $2 $(ls "$root/runs" 2>/dev/null)" >>"$root/pauses" ;;
"inspect "*)
	if [ -e "$root/gone-$2" ]; then rm "$root/gone-$2"; echo "error: no such object: $2" >&2; exit 1; fi
	if [ -e "$root/broken-$2" ]; then echo '[{"Env":["DB_PASSWORD=hunter2"]}]'; echo "Cannot connect to the Docker daemon" >&2; exit 1; fi
	cat "$root/inspect-$2" ;;
"run --rm")
	measured=
	while [ $# -gt 2 ]; do
		case $1 in
		--name) helper=$2 ;;
		--label) echo "$2" >>"$root/labels" ;;
		-v) case $2 in *:/source:ro) name=${2%%:*} ;; *:/data:ro) measured=${2%%:*} ;; *:/backup) dest=${2%:/backup} ;; esac ;;
		esac
		shift
	done
	if [ -n "$measured" ]; then cat "$root/size-$measured" 2>/dev/null || echo 1024 0; exit; fi
	echo run >>"$root/runs"
	if [ -e "$root/hang" ]; then echo "$helper" >"$root/hanging"; exec sleep 60; fi
	if [ ! -d "$root/vol/$name" ]; then
		echo "docker: Error response from daemon: error while mounting volume '/x': failed to mount local volume: mount //nas/x, data: username=me,pass=hunter2: no such file or directory" >&2
		echo "" >&2
		echo "Run 'docker run --help' for more information" >&2
		exit 125
	fi
	exec tar "$1" "$dest/$2" -C "$root/vol/$name" . ;;
"ps -a") echo "$*" >"$root/listed"; cat "$root/leftovers" ;;
"rm -f")
	ps -o pgid= -p $$ >"$root/rm-group"
	if [ ! -e "$root/hanging" ] && [ ! -e "$root/leftovers" ]; then echo "No such container: $3" >&2; exit 1; fi
	rm -f "$root/hanging"; echo "$3" >>"$root/removed" ;;
*) echo "unexpected: $*" >&2; exit 9 ;;
esac
`, 0o755)
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	saved := execDocker
	execDocker = runDocker
	t.Cleanup(func() { execDocker = saved })
	return volumes
}

func bind(source, dest string) Mount {
	return Mount{Type: "bind", Source: source, Name: source, Destination: dest}
}

func volume(name, dest string) Mount {
	return Mount{Type: "volume", Name: name, Source: "/var/lib/docker/volumes/" + name + "/_data", Destination: dest}
}

func writeFile(t *testing.T, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// unpack extracts an archive and returns its folder and manifest.
func unpack(t *testing.T, archive string) (string, *Manifest) {
	t.Helper()
	manifest, dir, err := extractAndReadManifest(archive, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir, manifest
}

// leftIn lists a backup folder without its lock.
func leftIn(t *testing.T, dir string) []string {
	t.Helper()
	return slices.DeleteFunc(remaining(t, dir), func(n string) bool { return n == lockFileName })
}

func findLeftOut(list []LeftOut, target string) *LeftOut {
	for i := range list {
		if list[i].Target == target {
			return &list[i]
		}
	}
	return nil
}

func TestABackupIsWholeUnderItsNameAndLeavesNothingElse(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	writeFile(t, filepath.Join(data, "f"), "hello")
	composeDocker(t, nil, composeContainer{project: "app", service: "web", running: true, mounts: []Mount{bind(data, "/data")}})

	dir := t.TempDir()
	res, err := Run(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := leftIn(t, dir); len(got) != 1 || got[0] != filepath.Base(res.Archive) {
		t.Fatalf("folder holds %v, want only the archive", got)
	}
	if got := archiveStateOf(res.Archive); got != archiveWhole {
		t.Errorf("state = %v, want whole", got)
	}
	// It holds the compose files, and the passwords in them.
	if info, err := os.Stat(res.Archive); err != nil {
		t.Error(err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("the archive is %04o, want 0600", info.Mode().Perm())
	}
	if !readsThrough(res.Archive) {
		t.Error("the archive does not read to its end")
	}
	// Other programs read it as well, which the length field must not stop.
	for _, args := range [][]string{{"gzip", "-t", res.Archive}, {"tar", "tzf", res.Archive}} {
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Errorf("%v: %v: %s", args, err, out)
		}
	}
	if res.LeftOut != nil {
		t.Errorf("left out = %+v, want none", res.LeftOut)
	}
}

// With sudo the archive goes to the owner of the folder, who would otherwise
// have a backup there that they cannot read.
func TestAnArchiveMadeWithSudoIsTheFolderOwners(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	work, dir := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(work, "manifest.json"), "{}")
	if err := os.Chown(dir, 1001, 1001); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "backup_2026-12-22_1200.tar.gz")
	if err := writeArchive(context.Background(), work, "backup_2026-12-22_1200", archive); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(archive)
	if err != nil {
		t.Fatal(err)
	}
	if uid, _ := ownerOf(info); uid != 1001 || info.Mode().Perm() != 0o600 {
		t.Errorf("the archive is uid %d's with mode %04o", uid, info.Mode().Perm())
	}
}

// A backup that does not finish leaves no archive, no partial and no work
// folder, whichever step it was in.
func TestAFailedBackupLeavesNothing(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	writeFile(t, filepath.Join(data, "f"), "hello")

	t.Run("a mount that cannot be copied", func(t *testing.T) {
		composeDocker(t, nil, composeContainer{project: "app", service: "web", running: true,
			mounts: []Mount{bind(data, "/data"), bind("/nonexistent/gone", "/gone")}})
		dir := t.TempDir()
		if _, err := Run(dir, Options{}); err == nil || !strings.Contains(err.Error(), "--exclude /nonexistent/gone") {
			t.Fatalf("err = %v, want it to say how to get past the mount", err)
		}
		if got := leftIn(t, dir); len(got) != 0 {
			t.Errorf("left %v", got)
		}
	})

	t.Run("interrupted during the last step", func(t *testing.T) {
		work := filepath.Join(t.TempDir(), "work")
		writeFile(t, filepath.Join(work, "manifest.json"), "{}")
		writeFile(t, filepath.Join(work, "volumes", "v.tar.gz"), "data")
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := writeArchive(ctx, work, "backup_x", filepath.Join(dir, "backup_x.tar.gz")); err == nil {
			t.Fatal("a cancelled archive was finished")
		}
		if got := leftIn(t, dir); len(got) != 0 {
			t.Errorf("left %v", got)
		}
	})
}

// Ctrl-C stops homebutler's docker client and not the container it started,
// so the container is removed by name before the folder it writes to is.
func TestAnInterruptedBackupStopsItsHelper(t *testing.T) {
	volumes := composeDocker(t, nil, composeContainer{project: "app", service: "db", running: true, mounts: []Mount{volume("data", "/data")}})
	root := filepath.Dir(volumes)
	writeFile(t, filepath.Join(volumes, "data", "row"), "1")
	writeFile(t, filepath.Join(root, "hang"), "")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for range 1000 {
			if _, err := os.Stat(filepath.Join(root, "hanging")); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	dir := t.TempDir()
	_, err := RunContext(ctx, dir, Options{})
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("err = %v, want it to say it was interrupted", err)
	}
	if got := leftIn(t, dir); len(got) != 0 {
		t.Errorf("left %v", got)
	}
	if removed, _ := os.ReadFile(filepath.Join(root, "removed")); !strings.HasPrefix(string(removed), "homebutler-backup-") {
		t.Errorf("removed = %q, want the helper", removed)
	}
	// A closing terminal can signal its whole group a second time, and that
	// must not reach the docker client doing the removing.
	group, _ := os.ReadFile(filepath.Join(root, "rm-group"))
	ours, err := exec.Command("ps", "-o", "pgid=", "-p", fmt.Sprint(os.Getpid())).Output()
	if err != nil || len(group) == 0 || strings.TrimSpace(string(group)) == strings.TrimSpace(string(ours)) {
		t.Errorf("docker rm ran in group %q, and this process is in %q (%v)", group, ours, err)
	}
}

// What a killed run left goes with the next one, and nothing else does.
func TestTheNextBackupSweepsWhatAKilledOneLeft(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	writeFile(t, filepath.Join(data, "f"), "hello")
	root := filepath.Dir(composeDocker(t, nil, composeContainer{project: "app", service: "web", running: true, mounts: []Mount{bind(data, "/data")}}))

	dir := t.TempDir()
	const stamp = "backup_2026-12-22_101112.345"
	gone := []string{stamp + workSuffix, stamp + partialSuffix}
	writeFile(t, filepath.Join(dir, gone[0], "volumes", "a.tar.gz"), "half")
	writeFile(t, filepath.Join(dir, gone[1]), "half")

	oldFolder := "backup_2026-12-01_1011"
	leftover := "homebutler-backup-0-dead-1"
	writeFile(t, filepath.Join(root, "leftovers"), leftover+"|0|"+dir+"\n")

	kept := []string{oldFolder, stamp, "mine" + workSuffix, "backup_mine" + partialSuffix, stamp + ".partial", "backup_2026-01-01_101112.345"}
	writeFile(t, filepath.Join(dir, oldFolder, "volumes", "a.tar.gz"), "x")
	writeFile(t, filepath.Join(dir, stamp, "volumes", "a.tar.gz"), "x")
	writeFile(t, filepath.Join(dir, kept[2], "x"), "x")
	writeFile(t, filepath.Join(dir, kept[3]), "x")
	writeFile(t, filepath.Join(dir, kept[4]), "x")
	writeFile(t, filepath.Join(dir, kept[5], "holiday.jpg"), "x") // no volumes/, so not ours to mention

	res, err := Run(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	left := leftIn(t, dir)
	for _, name := range gone {
		if slices.Contains(left, name) {
			t.Errorf("%s was not swept", name)
		}
	}
	for _, name := range kept {
		if !slices.Contains(left, name) {
			t.Errorf("%s was removed, and it is not homebutler's to remove", name)
		}
	}
	if removed, _ := os.ReadFile(filepath.Join(root, "removed")); strings.TrimSpace(string(removed)) != leftover {
		t.Errorf("removed containers %q, want the one still copying into the folder", removed)
	}
	// One of a restore may be in the middle of a swap, which it finishes.
	if listed, _ := os.ReadFile(filepath.Join(root, "listed")); !strings.Contains(string(listed), "label="+helperLabel+"=backup ") {
		t.Errorf("looked for helpers with %q, want a backup's only", listed)
	}
	want := []string{filepath.Join(dir, oldFolder), filepath.Join(dir, stamp)}
	if !slices.Equal(res.LeftoverFolders, want) {
		t.Errorf("leftover folders = %v, want %v", res.LeftoverFolders, want)
	}
}

// Docker can make a helper after the backup that asked for it has cleared up, and
// that one had no folder left to be found by.
func TestAHelperIsSweptWithoutAWorkFolder(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	writeFile(t, filepath.Join(data, "f"), "hello")
	root := filepath.Dir(composeDocker(t, nil, composeContainer{project: "app", service: "web", running: true, mounts: []Mount{bind(data, "/data")}}))
	dir := t.TempDir()
	writeFile(t, filepath.Join(root, "leftovers"), "homebutler-backup-0-dead-1|0|"+dir+"\n")
	if _, err := Run(dir, Options{}); err != nil {
		t.Fatal(err)
	}
	if removed, _ := os.ReadFile(filepath.Join(root, "removed")); strings.TrimSpace(string(removed)) != "homebutler-backup-0-dead-1" {
		t.Errorf("removed containers %q", removed)
	}
}

// Without the lock, what looks left behind may be a job that is running.
func TestNothingIsSweptWithoutTheLock(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file this user cannot open")
	}
	data := filepath.Join(t.TempDir(), "data")
	writeFile(t, filepath.Join(data, "f"), "hello")
	composeDocker(t, nil, composeContainer{project: "app", service: "web", running: true, mounts: []Mount{bind(data, "/data")}})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, lockFileName), nil, 0o000); err != nil {
		t.Fatal(err)
	}
	work := "backup_2026-12-22_101112.345" + workSuffix
	writeFile(t, filepath.Join(dir, work, "volumes", "a.tar.gz"), "half")
	if _, err := Run(dir, Options{}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(leftIn(t, dir), work) {
		t.Error("another job's work folder was removed without holding the lock")
	}
}

// Every way an archive is cut short, by the version that recorded its length
// and by the ones that did not.
func TestACutArchiveIsKnown(t *testing.T) {
	work := filepath.Join(t.TempDir(), "work")
	writeFile(t, filepath.Join(work, "manifest.json"), "{}")
	noise := make([]byte, 200_000)
	for i := range noise {
		noise[i] = byte(i * i >> 3 * 7)
	}
	writeFile(t, filepath.Join(work, "volumes", "v.tar.gz"), string(noise))
	dir := t.TempDir()

	ours := filepath.Join(dir, "backup_ours.tar.gz")
	if err := writeArchive(context.Background(), work, "backup_ours", ours); err != nil {
		t.Fatal(err)
	}
	theirs := filepath.Join(dir, "backup_old.tar.gz")
	if out, err := exec.Command("tar", "czf", theirs, "-C", filepath.Dir(work), "work").CombinedOutput(); err != nil {
		t.Skipf("tar: %v: %s", err, out)
	}
	for archive, want := range map[string]archiveState{ours: archiveWhole, theirs: archiveLooksWhole} {
		if got := archiveStateOf(archive); got != want {
			t.Errorf("%s: state = %v, want %v", filepath.Base(archive), got, want)
		}
		all, err := os.ReadFile(archive)
		if err != nil {
			t.Fatal(err)
		}
		cut := filepath.Join(dir, "cut.tar.gz")
		for _, n := range []int{0, 1, 17, 30, len(all) / 2, len(all) - 1} {
			if err := os.WriteFile(cut, all[:n], 0o644); err != nil {
				t.Fatal(err)
			}
			if got := archiveStateOf(cut); got != archiveCut {
				t.Errorf("%s cut to %d of %d bytes: state = %v, want cut", filepath.Base(archive), n, len(all), got)
			}
		}
		// The length reached the disk and the contents did not.
		zeroed := append(append([]byte{}, all[:len(all)/2]...), make([]byte, len(all)-len(all)/2)...)
		if archive == theirs {
			if err := os.WriteFile(cut, zeroed, 0o644); err != nil {
				t.Fatal(err)
			}
			if got := archiveStateOf(cut); got != archiveCut {
				t.Errorf("zero-filled: state = %v, want cut", got)
			}
		}
	}
	if got := archiveStateOf(filepath.Join(dir, "none.tar.gz")); got != archiveUnknown {
		t.Errorf("a missing file: state = %v, want unknown", got)
	}
}

// writeFrontToBack takes a file as rclone's mount does.
type writeFrontToBack struct{ err error }

func (w writeFrontToBack) WriteAt([]byte, int64) (int, error) {
	return 0, &os.PathError{Op: "write", Path: "x", Err: w.err}
}

// An archive on a mount that cannot go back in a file is whole, and does not
// say how long it is.
func TestAnArchiveCanGoWithoutItsLength(t *testing.T) {
	if err := recordLength(writeFrontToBack{syscall.ESPIPE}, 100); err != nil {
		t.Errorf("err = %v: 1.14.1 could back up to this folder", err)
	}
	if err := recordLength(writeFrontToBack{syscall.EIO}, 100); err == nil {
		t.Error("a disk that failed was passed over")
	}

	work := filepath.Join(t.TempDir(), "work")
	writeFile(t, filepath.Join(work, "manifest.json"), "{}")
	archive := filepath.Join(t.TempDir(), "backup_x.tar.gz")
	if err := writeArchive(context.Background(), work, "backup_x", archive); err != nil {
		t.Fatal(err)
	}
	all, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	copy(all[sizeOffset:], make([]byte, 8))
	for n, want := range map[int]archiveState{len(all): archiveLooksWhole, len(all) - 1: archiveCut} {
		if err := os.WriteFile(archive, all[:n], 0o644); err != nil {
			t.Fatal(err)
		}
		if got := archiveStateOf(archive); got != want {
			t.Errorf("%d of %d bytes: state = %v, want %v", n, len(all), got, want)
		}
	}
}

func TestAnArchiveDoesNotReplaceAnother(t *testing.T) {
	work := filepath.Join(t.TempDir(), "work")
	writeFile(t, filepath.Join(work, "manifest.json"), "{}")
	dir := t.TempDir()
	final := filepath.Join(dir, "backup_x.tar.gz")
	writeFile(t, final, "the one before")
	if err := writeArchive(context.Background(), work, "backup_x", final); err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Errorf("err = %v, want a refusal", err)
	}
	if got, _ := os.ReadFile(final); string(got) != "the one before" {
		t.Errorf("the archive that was there now holds %q", got)
	}
	if got := leftIn(t, dir); len(got) != 1 {
		t.Errorf("folder holds %v, want only the archive that was there", got)
	}
}

// #478: the broken archive took a place and the good one was deleted for it.
func TestPrune_ACutArchiveTakesNoPlace(t *testing.T) {
	for name, cfg := range map[string]RetentionConfig{
		"by count": {MaxArchives: 2},
		"by size":  {MaxBytes: "250"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			names := writeArchives(t, dir, []int{100, 100, 100, 100})
			cut := filepath.Join(dir, names[2])
			info, err := os.Stat(cut)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cut, append([]byte{0x1f, 0x8b, 8}, []byte(strings.Repeat("x", 97))...), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(cut, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			res, err := Prune(dir, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(res.Removed, names[:1]) {
				t.Errorf("removed %v, want only the oldest: %s is one of the two whole ones to keep", res.Removed, names[1])
			}
			if !slices.Equal(res.Incomplete, names[2:3]) || res.Kept != 3 || res.KeptSum != 300 {
				t.Errorf("result = %+v, want the cut one named and counted as still there", res)
			}
		})
	}
}

// One in 512 cut archives ends like a whole one. An interrupted 1.14.1 also
// left its folder, so an archive with one beside it is read before anything is
// deleted on its word.
func TestPrune_ReadsTheArchiveThatIsInDoubt(t *testing.T) {
	dir := t.TempDir()
	names := writeArchives(t, dir, []int{100, 100, 100}) // look whole, and are not gzip inside
	res, err := Prune(dir, RetentionConfig{MaxArchives: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 1 {
		t.Fatalf("removed %v, want the oldest", res.Removed)
	}
	dir = t.TempDir()
	writeArchives(t, dir, []int{100, 100, 100})
	if err := os.Mkdir(filepath.Join(dir, strings.TrimSuffix(names[1], ".tar.gz")), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err = Prune(dir, RetentionConfig{MaxArchives: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 0 || !slices.Equal(res.Incomplete, names[1:2]) {
		t.Errorf("result = %+v, want nothing removed and %s found out", res, names[1])
	}
}

func TestListAndLatestKnowACutArchive(t *testing.T) {
	dir := t.TempDir()
	good, bad := filepath.Join(dir, "backup_2026-01-01_1000.tar.gz"), filepath.Join(dir, "backup_2026-01-02_1000.tar.gz")
	if err := os.WriteFile(good, archiveBytes(100), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFile(t, bad, "\x1f\x8b\x08 cut off in the middle")
	entries, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Incomplete || !entries[1].Incomplete {
		t.Errorf("entries = %+v, want both listed and the second marked", entries)
	}
	latest, err := findLatestBackup(dir)
	if err != nil {
		t.Fatal(err)
	}
	if latest != good {
		t.Errorf("latest = %s, want the newest whole one", latest)
	}
}

// #479.
func TestStoppedServicesAreBackedUp(t *testing.T) {
	volumes := composeDocker(t, nil,
		composeContainer{project: "app", service: "db", mounts: []Mount{volume("dbdata", "/db")}},
		composeContainer{project: "app", service: "db", oneOff: true, running: true, mounts: []Mount{volume("oneoff", "/db")}},
		composeContainer{project: "app", service: "web", running: true},
	)
	writeFile(t, filepath.Join(volumes, "dbdata", "row"), "1")
	res, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Services, []string{"web", "db"}) || res.Volumes != 1 || res.LeftOut != nil {
		t.Fatalf("result = %+v, want web and db, one volume, nothing left out", res)
	}
	dir, manifest := unpack(t, res.Archive)
	if !manifest.Services[1].Stopped || manifest.Services[0].Stopped {
		t.Errorf("services = %+v, want only db marked stopped", manifest.Services)
	}
	if _, err := os.Stat(filepath.Join(dir, "volumes", "dbdata.tar.gz")); err != nil {
		t.Error("db's volume is not in the archive")
	}
}

// Old projects whose folders are gone are in `compose ls --all`. A backup that
// passed without them must pass with them, and say what it did not find.
func TestAStaleStoppedProjectDoesNotFailTheBackup(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	writeFile(t, filepath.Join(data, "f"), "hello")
	const gone, compose = "/nonexistent/old/data", "/nonexistent/old/docker-compose.yml"
	stale := composeContainer{project: "old", service: "old", mounts: []Mount{bind(gone, "/d"), volume("nas", "/n")}}
	composeDocker(t, map[string]string{"old": compose},
		stale, composeContainer{project: "app", service: "web", running: true, mounts: []Mount{bind(data, "/data")}})

	res, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Services, []string{"web"}) || res.Volumes != 1 {
		t.Errorf("result = %+v: nothing of old was saved, so it is not in the archive", res)
	}
	for _, target := range []string{gone, "nas", compose} {
		if l := findLeftOut(res.LeftOut, target); l == nil || l.Reason == "" || l.Project != "old" {
			t.Errorf("%s is not reported: %+v", target, res.LeftOut)
		}
	}
	if s := fmt.Sprint(res.LeftOut); strings.Contains(s, "hunter2") {
		t.Errorf("a mount's password is in the result: %s", s)
	}
	_, manifest := unpack(t, res.Archive)
	if len(manifest.LeftOut) != 3 {
		t.Errorf("manifest left_out = %+v, want the same three", manifest.LeftOut)
	}

	// The same thing on a running service is a mount somebody is using.
	stale.running = true
	composeDocker(t, nil, stale)
	if _, err := Run(t.TempDir(), Options{}); err == nil {
		t.Error("a running service's missing folder was passed over")
	}
	// And with nothing else to save there is no archive to call complete.
	stale.running = false
	composeDocker(t, nil, stale)
	dir := t.TempDir()
	if _, err := Run(dir, Options{}); err == nil || len(leftIn(t, dir)) != 0 {
		t.Errorf("err = %v, left %v: want a refusal and nothing left", err, leftIn(t, dir))
	}
}

func TestAStoppedServiceThisUserCannotReadIsReported(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder this user cannot read")
	}
	data := filepath.Join(t.TempDir(), "data")
	writeFile(t, filepath.Join(data, "ssh", "key"), "k")
	if err := os.Chmod(filepath.Join(data, "ssh"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(data, "ssh"), 0o755) })
	composeDocker(t, nil,
		composeContainer{project: "a", service: "web", running: true},
		composeContainer{project: "b", service: "gitea", mounts: []Mount{bind(data, "/data")}})
	res, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if l := findLeftOut(res.LeftOut, data); l == nil || !strings.Contains(l.Reason, "ssh") {
		t.Fatalf("left out = %+v, want the folder that could not be read", res.LeftOut)
	}
	dir, _ := unpack(t, res.Archive)
	if got := remaining(t, filepath.Join(dir, "volumes")); len(got) != 0 {
		t.Errorf("volumes/ holds %v: part of a mount was kept as if it were the mount", got)
	}
}

func TestAnInspectFailureFailsTheBackup(t *testing.T) {
	volumes := composeDocker(t, nil,
		composeContainer{project: "app", service: "web", running: true},
		composeContainer{project: "app", service: "db", running: true})
	writeFile(t, filepath.Join(filepath.Dir(volumes), "broken-c1"), "")
	_, err := Run(t.TempDir(), Options{})
	if err == nil || !strings.Contains(err.Error(), "Cannot connect to the Docker daemon") {
		t.Fatalf("err = %v, want docker's own reason", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("the error carries the container's environment: %v", err)
	}
}

// A container `docker compose run --rm` made is not in a backup, and is gone
// before it can be inspected. Asking about it failed the backup of the project.
func TestAOneOffContainerIsNotAskedAbout(t *testing.T) {
	volumes := composeDocker(t, nil,
		composeContainer{project: "app", service: "web", running: true},
		composeContainer{project: "app", service: "job", running: true, oneOff: true})
	writeFile(t, filepath.Join(filepath.Dir(volumes), "broken-c1"), "")
	res, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Services, []string{"web"}) {
		t.Errorf("services = %v, want only web", res.Services)
	}
}

func TestAContainerReplacedMeanwhileIsReadAgain(t *testing.T) {
	volumes := composeDocker(t, nil,
		composeContainer{project: "app", service: "db", running: true},
		composeContainer{project: "app", service: "web", running: true})
	writeFile(t, filepath.Join(filepath.Dir(volumes), "gone-c1"), "")
	res, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Services, []string{"db", "web"}) {
		t.Errorf("services = %v, want both, by name", res.Services)
	}
}

func TestAMountIsCopiedOnce(t *testing.T) {
	shared := []Mount{volume("data", "/data")}
	own := []Mount{volume("data", "/data"), volume("anon", "/cache")}
	volumes := composeDocker(t, nil,
		composeContainer{project: "app", service: "web", running: true, mounts: shared},
		composeContainer{project: "app", service: "web", running: true, mounts: shared},
		composeContainer{project: "app", service: "web", running: true, mounts: own},
		composeContainer{project: "app", service: "worker", running: true, mounts: shared})
	writeFile(t, filepath.Join(volumes, "data", "f"), "1")
	writeFile(t, filepath.Join(volumes, "anon", "f"), "1")
	res, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	runs, _ := os.ReadFile(filepath.Join(filepath.Dir(volumes), "runs"))
	if got := strings.Count(string(runs), "run"); got != 2 {
		t.Errorf("%d copies for 2 volumes", got)
	}
	// The plain replica repeats the first and is not listed again; the one
	// with a volume of its own is. worker needs its own entry to be restored.
	if !slices.Equal(res.Services, []string{"web", "web", "worker"}) {
		t.Errorf("services = %v", res.Services)
	}
	// One mount in four containers is not a name that is taken twice. Under any
	// other name 1.14.1 would find no data for it.
	_, manifest := unpack(t, res.Archive)
	for _, svc := range manifest.Services {
		for _, m := range svc.Mounts {
			if m.Payload != "" {
				t.Errorf("%s of %s: payload = %q, want its plain name", m.Name, svc.Name, m.Payload)
			}
		}
	}
}

// #481.
func TestASocketIsLeftOutAndTheRestIsBackedUp(t *testing.T) {
	// A socket's path has a limit that a test folder can be over.
	short, err := os.MkdirTemp("", "hb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(short) })
	sock := filepath.Join(short, "s")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("no unix sockets: %v", err)
	}
	defer l.Close()
	data := filepath.Join(t.TempDir(), "data")
	writeFile(t, filepath.Join(data, "f"), "hello")
	composeDocker(t, nil, composeContainer{project: "app", service: "portainer", running: true,
		mounts: []Mount{bind(sock, "/var/run/docker.sock"), bind("/nonexistent/docker.proxy.sock", "/x.sock"), bind(data, "/data")}})

	res, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Volumes != 1 || len(res.LeftOut) != 2 || res.Skipped != nil {
		t.Fatalf("result = %+v, want one mount, two sockets left out and nothing under skipped", res)
	}
	for _, l := range res.LeftOut {
		if !strings.Contains(l.Reason, "socket") {
			t.Errorf("%s: reason = %q, want it called what it is", l.Target, l.Reason)
		}
	}
	_, manifest := unpack(t, res.Archive)
	if m := manifest.Services[0].Mounts[0]; m.LeftOut == "" || m.Type != "bind" {
		t.Errorf("manifest mount = %+v, want the reason on it", m)
	}
}

func TestASingleFileComesBackAsThatFile(t *testing.T) {
	// Resolved, because --allow-bind for a path that is gone is compared as it
	// was typed, and the temporary folder is behind a symlink on macOS.
	src, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(src, "conf", "config.yml")
	writeFile(t, config, "k: v\n")
	if err := os.Chmod(config, 0o640); err != nil {
		t.Fatal(err)
	}
	composeDocker(t, nil, composeContainer{project: "app", service: "web", running: true, mounts: []Mount{bind(config, "/config.yml")}})
	res, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	_, manifest := unpack(t, res.Archive)
	// Not "bind": 1.14.1 restores a bind by making its source a folder. It
	// refuses a type it does not know.
	if got := manifest.Services[0].Mounts[0].Type; got != "file" {
		t.Fatalf("type = %q, want file", got)
	}

	refused, err := Restore(res.Archive, RestoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(refused.Refused) != 1 || refused.Refused[0].Target != config {
		t.Fatalf("refused = %+v, want the file, which nobody permitted", refused.Refused)
	}

	check := func(when string) {
		t.Helper()
		if _, err := Restore(res.Archive, RestoreOptions{AllowBind: []string{config}}); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		info, err := os.Lstat(config)
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("%s: %v, %v: want a regular file", when, info, err)
		}
		if got, _ := os.ReadFile(config); string(got) != "k: v\n" || info.Mode().Perm() != 0o640 {
			t.Errorf("%s: %q mode %v", when, got, info.Mode())
		}
	}
	writeFile(t, config, "changed")
	check("over a changed file")
	if err := os.RemoveAll(filepath.Dir(config)); err != nil {
		t.Fatal(err)
	}
	check("with its folder gone")

	if got := remaining(t, filepath.Dir(config)); len(got) != 1 {
		t.Errorf("with its folder gone: folder holds %v", got)
	}

	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(config, "inside"), "x")
	if _, err := Restore(res.Archive, RestoreOptions{AllowBind: []string{config}}); err == nil || !strings.Contains(err.Error(), "was a file when it was backed up") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("err = %v, want a refusal to replace a folder with a file", err)
	}
}

// Only the file was permitted, so a payload cannot write beside it.
func TestAFilePayloadHoldsOneFile(t *testing.T) {
	dir := t.TempDir()
	for name, members := range map[string][]tarMember{
		"two files": {{name: "config.yml", typeflag: tar.TypeReg, body: "after"}, {name: "evil", typeflag: tar.TypeReg, body: "x"}},
		"a symlink": {{name: "config.yml", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"}},
		"nothing":   {},
	} {
		payload, staged := filepath.Join(dir, "p.tar.gz"), filepath.Join(dir, name, "new")
		writeTarGz(t, payload, members)
		if err := os.Mkdir(filepath.Dir(staged), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := unpackFile(context.Background(), payload, staged, nil, nil, nil); err == nil {
			t.Errorf("%s: unpacked", name)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(staged), "evil")); err == nil {
			t.Errorf("%s: a second file was written", name)
		}
	}
}

func TestMountsThatShareAFileNameEachKeepTheirData(t *testing.T) {
	src := t.TempDir()
	a, b := filepath.Join(src, "shop", "data"), filepath.Join(src, "shop_data")
	writeFile(t, filepath.Join(a, "who"), "a")
	writeFile(t, filepath.Join(b, "who"), "b")
	other := filepath.Join(src, "other")
	writeFile(t, filepath.Join(other, "who"), "other")
	composeDocker(t, nil, composeContainer{project: "app", service: "web", running: true,
		mounts: []Mount{bind(a, "/a"), bind(b, "/b"), bind(other, "/o")}})
	res, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	dir, manifest := unpack(t, res.Archive)
	for _, m := range manifest.Services[0].Mounts {
		if (m.Payload != "") != (m.Source != other) {
			t.Errorf("%s: payload = %q; only a name that is taken twice needs one", m.Source, m.Payload)
		}
		// A version that does not read Payload must find nothing rather than
		// the other mount's data.
		if m.Payload != "" {
			m.Payload = ""
			if mountHasPayload(m, filepath.Join(dir, "volumes")) {
				t.Errorf("%s: 1.14.1 would restore another mount's data to it", m.Source)
			}
		}
	}
	for _, d := range []string{a, b} {
		writeFile(t, filepath.Join(d, "who"), "z")
	}
	if _, err := Restore(res.Archive, RestoreOptions{AllowBind: []string{src}}); err != nil {
		t.Fatal(err)
	}
	for d, want := range map[string]string{a: "a", b: "b"} {
		if got, _ := os.ReadFile(filepath.Join(d, "who")); string(got) != want {
			t.Errorf("%s holds %q, want %q", d, got, want)
		}
	}
}

// 1.14.1 finds a mount's data by its plain name only, so a long one is changed
// where no filesystem would take it and not before.
func TestALongPathKeepsItsPlainNameWhileItFits(t *testing.T) {
	for size, renamed := range map[int]bool{201: false, 255: false, 256: true} {
		source := "/" + strings.Repeat("x", size-len(archiveSuffix))
		m := bind(source, "/data")
		got := planCopies([]container{{ServiceInfo: ServiceInfo{Mounts: []Mount{m}}}})[mountKey(m)].mount
		if (got.Payload != "") != renamed {
			t.Errorf("a name of %d bytes: payload = %q", size, got.Payload)
		}
		if n := len(filepath.Base(mountArchivePath(got, ""))); n > 255 {
			t.Errorf("a name of %d bytes became one of %d, which no filesystem takes", size, n)
		}
	}
}

func TestEveryProjectKeepsItsComposeFiles(t *testing.T) {
	src := t.TempDir()
	files := map[string]string{}
	var containers []composeContainer
	for _, p := range []string{"one", "two", "idle"} {
		files[p] = filepath.Join(src, p, "docker-compose.yml")
		writeFile(t, files[p], "# "+p)
		writeFile(t, filepath.Join(src, p, ".env"), "P="+p)
		containers = append(containers, composeContainer{project: p, service: "web-" + p, running: p != "idle"})
	}
	extra := filepath.Join(src, "extra", "docker-compose.yml")
	writeFile(t, extra, "# extra")
	files["two"] += "," + extra
	composeDocker(t, files, containers...)

	res, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := unpack(t, res.Archive)
	for name, want := range map[string]string{
		"one/docker-compose.yml": "# one", "one/.env": "P=one", "idle/.env": "P=idle",
		"two/docker-compose.yml": "# two", "two/.env": "P=two", "two/docker-compose.yml.2": "# extra",
	} {
		if got, _ := os.ReadFile(filepath.Join(dir, "compose", name)); string(got) != want {
			t.Errorf("compose/%s = %q, want %q", name, got, want)
		}
	}

	res, err = Run(t.TempDir(), Options{Service: "web-one"})
	if err != nil {
		t.Fatal(err)
	}
	dir, _ = unpack(t, res.Archive)
	if got := remaining(t, filepath.Join(dir, "compose")); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("with --service, compose/ holds %v: want the running projects, as before, and not a stopped one's .env", got)
	}
}

func TestARelativeDestination(t *testing.T) {
	volumes := composeDocker(t, nil, composeContainer{project: "app", service: "db", running: true, mounts: []Mount{volume("data", "/data")}})
	writeFile(t, filepath.Join(volumes, "data", "row"), "1")
	t.Chdir(t.TempDir())
	res, err := Run("bk", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(res.Archive) {
		t.Errorf("archive = %s, want an absolute path: docker reads a relative one as a volume", res.Archive)
	}
}

func TestReasonLine(t *testing.T) {
	for name, tt := range map[string]struct{ in, want string }{
		"nothing":        {"", ""},
		"gnu tar":        {"tar: ./ssh: Cannot open: Permission denied\ntar: Exiting with failure status due to previous errors", "tar: ./ssh: Cannot open: Permission denied"},
		"full disk":      {"\ngzip: stdout: No space left on device\ntar: -: Wrote only 2048 of 10240 bytes\ntar: Child returned status 1\ntar: Error is not recoverable: exiting now\n", "gzip: stdout: No space left on device"},
		"busybox":        {"gzip: short write: No space left on device\ntar: write error: Broken pipe", "gzip: short write: No space left on device"},
		"docker":         {"docker: Error response from daemon: no\n\nRun 'docker run --help' for more information", "docker: Error response from daemon: no"},
		"only sign-offs": {"tar: Error is not recoverable: exiting now", "tar: Error is not recoverable: exiting now"},
		"share password": {"mount //nas/x, data: username=me,pass=a.b!c,vers=3: invalid argument", "mount //nas/x, data: username=me,pass=********,vers=3: invalid argument"},
	} {
		if got := reasonLine(tt.in); got != tt.want {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}

// What another app writes to would be put back over its live data.
func TestAProjectLeavesOutWhatItOnlyReadsOfAnother(t *testing.T) {
	volumes := composeDocker(t, nil,
		composeContainer{project: "paper", service: "web", running: true, readOnly: []string{"photos_db", "paper_conf"},
			mounts: []Mount{volume("paper_db", "/data"), volume("photos_db", "/photos"), volume("paper_conf", "/conf")}},
		composeContainer{project: "photos", service: "db", mounts: []Mount{volume("photos_db", "/data")}})
	for _, v := range []string{"paper_db", "photos_db", "paper_conf"} {
		writeFile(t, filepath.Join(volumes, v, "row"), "1")
	}
	res, err := Run(t.TempDir(), Options{Project: "paper"})
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := unpack(t, res.Archive)
	if got := remaining(t, filepath.Join(dir, "volumes")); len(got) != 2 || slices.ContainsFunc(got, func(n string) bool { return strings.HasPrefix(n, "photos") }) {
		t.Errorf("holds %v", got)
	}
	if len(res.LeftOut) != 1 || res.LeftOut[0].Target != "photos_db" || !strings.Contains(res.LeftOut[0].Reason, "db of project photos writes to it") {
		t.Errorf("left out %+v", res.LeftOut)
	}
}

func TestAProjectKeepsWhatIsItsOwn(t *testing.T) {
	root := t.TempDir()
	stack, media := filepath.Join(root, "stacks", "site"), filepath.Join(root, "media")
	writeFile(t, filepath.Join(stack, "compose.yaml"), "#")
	writeFile(t, filepath.Join(stack, "conf", "Caddyfile"), "x")
	writeFile(t, filepath.Join(media, "photos", "db"), "x")
	volumes := composeDocker(t, map[string]string{"site": filepath.Join(stack, "compose.yaml")},
		composeContainer{project: "site", service: "web", running: true, readOnly: []string{"certs", filepath.Join(stack, "conf"), media},
			mounts: []Mount{volume("certs", "/certs"), bind(filepath.Join(stack, "conf"), "/conf"), bind(media, "/media")}},
		composeContainer{project: "site", service: "certbot", oneOff: true, mounts: []Mount{volume("certs", "/certs")}},
		composeContainer{project: "dockge", service: "dockge", running: true, mounts: []Mount{bind(filepath.Join(root, "stacks"), "/stacks")}},
		composeContainer{project: "photos", service: "db", running: true, mounts: []Mount{bind(filepath.Join(media, "photos"), "/data")}})
	writeFile(t, filepath.Join(volumes, "certs", "key"), "1")
	for _, opts := range []Options{{Project: "site"}, {Project: "site", Service: "web"}} {
		res, err := Run(t.TempDir(), opts)
		if err != nil {
			t.Fatal(err)
		}
		// media is the only one of the three that holds another app's data.
		if res.Volumes != 2 || len(res.LeftOut) != 1 || res.LeftOut[0].Target != media {
			t.Errorf("%+v holds %d, left out %+v", opts, res.Volumes, res.LeftOut)
		}
		if slices.ContainsFunc(res.Paused, func(p PausedContainer) bool { return strings.Contains(p.Container, "photos") }) {
			t.Errorf("%+v paused another app: %+v", opts, res.Paused)
		}
	}
}

func TestWhatIsUnderUsrLocalIsData(t *testing.T) {
	for p, want := range map[string]bool{"/usr/local/docker/paper/data": false, "/usr/local/lib/paper": false, "/usr/local/binary": false, "/usr/local/bin": true, "/usr/local/bin/tailscale": true, "/usr/local/sbin/x": true, "/usr/share/zoneinfo": true, "/lib/modules": true, "/etc/localtime": true} {
		if systemFile(p) != want {
			t.Errorf("%s: want %v", p, want)
		}
	}
}

func TestABackupOfOneProjectPrunesNothing(t *testing.T) {
	volumes := composeDocker(t, nil, composeContainer{project: "paper", service: "db", running: true, mounts: []Mount{volume("paper_db", "/data")}})
	writeFile(t, filepath.Join(volumes, "paper_db", "row"), "1")
	dir := t.TempDir()
	keep := RetentionConfig{MaxArchives: 1}
	if _, err := Run(dir, Options{Retention: keep}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	res, err := Run(dir, Options{Project: "paper", Retention: keep})
	if err != nil || res.Pruned != nil {
		t.Fatalf("%+v, %v", res, err)
	}
	if list, _ := List(dir); len(list) != 2 {
		t.Errorf("%d archives left, want both", len(list))
	}
	for _, bad := range []string{"", "..", "../x", "a/b", "-x", "A"} {
		if f, err := ProjectFolder(dir, bad); err == nil {
			t.Errorf("%q goes to %s", bad, f)
		}
	}
}

// A restore puts back everything an archive holds, so one made to take back an
// update of one app must not hold another, whatever its services are called.
func TestOneProjectIsBackedUpAlone(t *testing.T) {
	volumes := composeDocker(t, nil,
		composeContainer{project: "paper", service: "db", running: true, mounts: []Mount{volume("paper_db", "/data")}},
		composeContainer{project: "photos", service: "db", running: true, mounts: []Mount{volume("photos_db", "/data")}})
	writeFile(t, filepath.Join(volumes, "paper_db", "row"), "1")
	writeFile(t, filepath.Join(volumes, "photos_db", "row"), "2")

	for _, opts := range []Options{{Project: "paper"}, {Project: "paper", Service: "db"}} {
		res, err := Run(t.TempDir(), opts)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Services) != 1 || res.Volumes != 1 || len(res.LeftOut) != 0 {
			t.Errorf("%+v holds %+v", opts, res)
		}
		dir, _ := unpack(t, res.Archive)
		if got := remaining(t, filepath.Join(dir, "volumes")); len(got) != 1 || !strings.HasPrefix(got[0], "paper_db") {
			t.Errorf("%+v holds %v", opts, got)
		}
	}
	for want, opts := range map[string]Options{`no docker compose project is called "nosuch"`: {Project: "nosuch"}, `project "paper" has no service "web"`: {Project: "paper", Service: "web"}} {
		if _, err := Run(t.TempDir(), opts); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %s", opts, err, want)
		}
	}
}

// The check after an update has nothing but the manifest to compare with.
func TestTheManifestSaysWhoseAServiceIs(t *testing.T) {
	volumes := composeDocker(t, nil,
		composeContainer{project: "paper", service: "db", running: true, readOnly: []string{"paper_conf"}, mounts: []Mount{volume("paper_db", "/data"), volume("paper_conf", "/conf")}},
		composeContainer{project: "photos", service: "db", running: true, mounts: []Mount{volume("photos_db", "/data")}})
	for _, v := range []string{"paper_db", "paper_conf", "photos_db"} {
		writeFile(t, filepath.Join(volumes, v, "row"), "1")
	}
	res, err := Run(t.TempDir(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	m, err := ReadManifest(res.Archive)
	if err != nil || len(m.Services) != 2 || m.OnlyService != "" {
		t.Fatalf("%+v, %v", m, err)
	}
	for _, s := range m.Services {
		if (s.Project != "paper" || len(s.Mounts) != 2) && s.Project != "photos" {
			t.Errorf("%+v", s)
		}
		for _, mount := range s.Mounts {
			if mount.ReadOnly != (mount.Name == "paper_conf") {
				t.Errorf("%s: read only %v", mount.Name, mount.ReadOnly)
			}
		}
	}
	res, err = Run(t.TempDir(), Options{Project: "paper", Service: "db"})
	if err != nil {
		t.Fatal(err)
	}
	if m, err := ReadManifest(res.Archive); err != nil || m.OnlyService != "db" {
		t.Errorf("%+v, %v", m, err)
	}
}
