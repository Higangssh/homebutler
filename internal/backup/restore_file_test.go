package backup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/filelock"
)

// fileSite is an archive of one mounted file, conf/app.yml, and a volume, with
// one container on both and the file changed since.
func fileSite(t *testing.T) (site, *fakeDocker, *fakeContainer) {
	t.Helper()
	s := newSite(t, map[string]map[string]string{"conf": {"other": "live"}, "vol": {"f": "old"}}, "conf", "vol")
	conf := s.path("conf/app.yml")
	volumes := filepath.Join(filepath.Dir(s.archive), "backup_x", "volumes")
	if err := os.Rename(payloadOf(s.path("vol"), volumes), payloadOf("v", volumes)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(payloadOf(s.path("conf"), volumes)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, conf, "port: 1")
	if err := os.Chmod(conf, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := packFile(context.Background(), conf, payloadOf(conf, volumes)); err != nil {
		t.Fatal(err)
	}
	s.pack(t, Manifest{Services: []ServiceInfo{{Name: "s", Mounts: []Mount{
		{Type: typeFile, Name: conf, Source: conf},
		{Type: "volume", Name: "v"},
	}}}})
	writeFile(t, conf, "port: 2")
	app := &fakeContainer{id: "c1", name: "app", status: "running", started: "2026-01-01T00:00:00Z",
		mounts: []map[string]any{bindOf(conf, false), volumeOf("v")}}
	d := useDocker(t, app)
	d.volumes = []string{"v"}
	return s, d, app
}

// A container has the file itself mounted, not its name, so one that kept
// running would read the old file until somebody restarted it.
func TestASingleFileIsSwappedWhileItsContainerIsStopped(t *testing.T) {
	s, d, app := fileSite(t)
	conf := s.path("conf/app.yml")
	d.on["stop"] = func([]string) error {
		if data, _ := os.ReadFile(conf); string(data) != "port: 2" {
			t.Errorf("the file was %q before its container stopped", data)
		}
		return nil
	}
	result, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	if len(d.called("stop c1")) != 1 || app.status != "running" || !slices.Equal(result.Started, []string{"app"}) {
		t.Errorf("stopped %v, app now %s", d.called("stop"), app.status)
	}
	kept := ""
	for _, k := range result.Kept {
		if k.Target == conf {
			kept = k.Path
		}
	}
	if !strings.HasPrefix(kept, conf+keptInfix) {
		t.Fatalf("kept = %+v, want the old file named", result.Kept)
	}
	wantContents(t, s.path("conf"), "app.yml"+strings.TrimPrefix(kept, conf)+"=port: 2 app.yml=port: 1 other=live")
	if info, err := os.Stat(conf); err != nil || info.Mode().Perm() != 0o640 && runtime.GOOS != "windows" {
		t.Errorf("restored as %v, %v", info, err)
	}
	wantNothingLeft(t, s.dir)
	if result.Volumes != 2 || len(result.Restored) != 2 || result.Restored[1].Type != typeFile {
		t.Errorf("result = %+v", result)
	}
}

// The folder is swapped after the file, and fails.
func TestAFailedSwapPutsTheFileBack(t *testing.T) {
	s := newSite(t, map[string]map[string]string{"a/b/data": {"f": "1"}}, "a/b/data")
	conf, data := s.path("app.yml"), s.path("a/b/data")
	writeFile(t, conf, "port: 1")
	if err := packFile(context.Background(), conf, payloadOf(conf, filepath.Join(filepath.Dir(s.archive), "backup_x", "volumes"))); err != nil {
		t.Fatal(err)
	}
	s.pack(t, Manifest{Services: []ServiceInfo{{Name: "s", Mounts: []Mount{
		{Type: "bind", Name: data, Source: data},
		{Type: typeFile, Name: conf, Source: conf},
	}}}})
	writeFile(t, conf, "port: 2")
	// Its inode tells the old file from a copy of it.
	before, err := os.Stat(conf)
	if err != nil {
		t.Fatal(err)
	}
	d := useDocker(t, &fakeContainer{id: "c1", name: "app", status: "running", mounts: []map[string]any{bindOf(s.dir, true)}})
	d.on["stop"] = func([]string) error {
		if err := os.Rename(data, data+"-moved"); err != nil {
			t.Error(err)
		}
		return os.Symlink(t.TempDir(), data)
	}
	if _, err := s.restore(); err == nil || !strings.Contains(err.Error(), "changed while the restore ran") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("err = %v", err)
	}
	after, err := os.Stat(conf)
	if err != nil || !os.SameFile(before, after) {
		t.Errorf("%s is not the file it was: %v", conf, err)
	}
	if left := remaining(t, s.dir); len(left) != 2 {
		t.Errorf("left %v", left)
	}
	if d.find("c1").status != "running" {
		t.Error("the app was left stopped")
	}
}

func TestADamagedFilePayloadChangesNothing(t *testing.T) {
	s, d, _ := fileSite(t)
	payload := payloadOf(s.path("conf/app.yml"), filepath.Join(filepath.Dir(s.archive), "backup_x", "volumes"))
	data, err := os.ReadFile(payload)
	if err != nil {
		t.Fatal(err)
	}
	// The last eight bytes of a gzip file are its checksum and length.
	data[len(data)-8] ^= 0xff
	writeFile(t, payload, string(data))
	manifest, err := os.ReadFile(filepath.Join(filepath.Dir(s.archive), "backup_x", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(manifest, &m); err != nil {
		t.Fatal(err)
	}
	s.pack(t, m)
	if _, err := s.restore(); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("err = %v, want the checksum", err)
	}
	wantContents(t, s.path("conf"), "app.yml=port: 2 other=live")
	wantNothingLeft(t, s.dir)
	if stops := d.called("stop"); len(stops) != 0 {
		t.Errorf("stopped %v for an archive that is damaged", stops)
	}
}

// A file mounted over a place inside a mounted folder is part of that folder's
// swap.
func TestAFileInsideARestoredFolder(t *testing.T) {
	s := newSite(t, map[string]map[string]string{"app": {"db": "1", "sub/": ""}}, "app")
	conf := s.path("app/sub/app.yml")
	writeFile(t, conf, "port: 1")
	volumes := filepath.Join(filepath.Dir(s.archive), "backup_x", "volumes")
	if err := packFile(context.Background(), conf, payloadOf(conf, volumes)); err != nil {
		t.Fatal(err)
	}
	s.pack(t, Manifest{Services: []ServiceInfo{{Name: "s", Mounts: []Mount{
		{Type: typeFile, Name: conf, Source: conf},
		{Type: "bind", Name: s.path("app"), Source: s.path("app")},
	}}}})
	s.rewrite(t, "app", map[string]string{"db": "2", "sub/app.yml": "port: 2"})
	result, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	wantContents(t, s.path("app"), "db=1 sub/app.yml=port: 1")
	if len(result.Restored) != 2 || len(result.Kept) != 1 {
		t.Errorf("restored %v, kept %v", result.Restored, result.Kept)
	}
}

func TestWhatTheArchiveDoesNotHoldIsNotCounted(t *testing.T) {
	s := newSite(t, map[string]map[string]string{"data": {"f": "old"}}, "data")
	s.pack(t, Manifest{Services: []ServiceInfo{{Name: "s", Mounts: []Mount{
		{Type: "bind", Name: s.path("data"), Source: s.path("data")},
		{Type: "bind", Name: "/media", Source: "/media", Excluded: true},
		{Type: "bind", Name: "/var/run/docker.sock", Source: "/var/run/docker.sock", LeftOut: noDataSocket},
		{Type: "volume", Name: "nas", LeftOut: "docker cannot mount it"},
	}}}})
	useDocker(t)
	result, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	if result.Volumes != 1 || len(result.Restored) != 1 || result.Status != RestoreComplete {
		t.Errorf("result = %+v, want the one mount that came back counted", result)
	}
	said := strings.Join(result.Warnings, "\n")
	if len(result.Warnings) != 2 || !strings.Contains(said, "/media") || !strings.Contains(said, "docker cannot mount it") {
		t.Errorf("warnings = %q, want the two mounts that had data and nothing about the socket", result.Warnings)
	}
}

// Its files may still be open. Deleted, what the container writes next goes
// nowhere, and nothing is left to compare with.
func TestNoKeepKeepsWhatAContainerMayStillUse(t *testing.T) {
	noKeep := func(s site) (*RestoreResult, error) {
		return Restore(s.archive, RestoreOptions{AllowBind: []string{s.dir}, NoKeep: true})
	}
	for name, stray := range map[string]struct {
		during string
		start  func(d *fakeDocker, app *fakeContainer)
	}{
		"started during the swap": {swapScript, func(d *fakeDocker, app *fakeContainer) {
			c := &fakeContainer{id: "c2", name: "job", autoRemove: true, mounts: app.mounts}
			d.containers = append(d.containers, c)
			d.start(c)
		}},
		"docker stops answering": {swapScript, func(d *fakeDocker, _ *fakeContainer) {
			d.on["ps"] = func([]string) error { return errors.New("no answer") }
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s, d, app := volumeSite(t)
			d.during(stray.during, func() { stray.start(d, app) })
			result, _ := noKeep(s)
			if result == nil {
				t.Fatal("no result")
			}
			if d.ranScript(spareScript) != 1 {
				t.Error("the volume's old data was not kept")
			}
			said := strings.Join(result.Warnings, "\n")
			if !strings.Contains(said, "kept although --no-keep was given") {
				t.Errorf("warnings = %q", result.Warnings)
			}
			kept := ""
			for _, k := range result.Kept {
				if k.Volume != "" {
					t.Errorf("%+v names a volume to delete, and the only one there is live", k)
				}
				if k.Target == s.path("data") {
					kept = k.Path
				}
			}
			if kept == "" {
				t.Fatalf("kept = %+v, want the folder's old data named", result.Kept)
			}
			wantContents(t, kept, "f=new n=new")
		})
	}
}

// inDir runs a helper script on folders of this machine in place of its mounts.
func inDir(t *testing.T, script string, mounts map[string]string, args ...string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("runs a shell script")
	}
	// Process 1 is the script in a container, and the machine here.
	script = strings.ReplaceAll(script, "kill -TERM 1", ":")
	for at, dir := range mounts {
		script = strings.ReplaceAll(script, at, dir)
	}
	cmd := exec.Command("sh", append([]string{"-c", script, "sh"}, args...)...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	// To a file: the watchdog outlives the script here, and would hold a pipe.
	to, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer to.Close()
	cmd.Stdout, cmd.Stderr = to, to
	runErr := cmd.Run()
	out, err := os.ReadFile(to.Name())
	if runErr != nil || err != nil {
		t.Fatalf("%v, %v: %s", runErr, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestAVolumesSparedDataStaysAtItsTop(t *testing.T) {
	const name = insidePrefix + "20270101-000000"
	v := tree(t, t.TempDir(), map[string]string{"f": "old", ".homebutler-restore-1-0000000a/old/f": "new"})
	if out := inDir(t, spareScript, map[string]string{"/target": v}, ".homebutler-restore-1-0000000a", name); out != "spared" {
		t.Errorf("said %q", out)
	}
	wantContents(t, v, name+"/f=new f=old")

	// A volume that was empty has nothing to spare.
	v = tree(t, t.TempDir(), map[string]string{"f": "old", ".homebutler-restore-1-0000000a/old/": ""})
	if out := inDir(t, spareScript, map[string]string{"/target": v}, ".homebutler-restore-1-0000000a", name); out != "" {
		t.Errorf("said %q", out)
	}
	if left := remaining(t, v); len(left) != 1 {
		t.Errorf("left %v", left)
	}
}

// oursAndNot has a folder of each kind a restore leaves, and names of the
// user's that only look like one.
var oursAndNot = map[string]string{
	"f":                                                "1",
	".homebutler-restore-812-0a1b2c3d/new/f":           "x",
	insidePrefix + "20261222-101500/f":                 "x",
	insidePrefix + "20261222-101500-2/f":               "x",
	".homebutler-restore-notes/f":                      "1",
	insidePrefix + "20261222-101500-mine/f":            "1",
	"sub/" + insidePrefix + "20261222-101500/f":        "1",
	".homebutler-restore-9-0a1b2c3e":                   "a file",
	".homebutler-restore-812-0a1b2c3d-copy/f":          "1",
	".homebutler-restore-9x-0a1b2c3d/f":                "1",
	".homebutler-before-restore-20261222-101500.bak/f": "1",
}

const notOurs = ".homebutler-before-restore-20261222-101500-mine/f=1 .homebutler-before-restore-20261222-101500.bak/f=1 " +
	".homebutler-restore-812-0a1b2c3d-copy/f=1 .homebutler-restore-9-0a1b2c3e=a file .homebutler-restore-9x-0a1b2c3d/f=1 .homebutler-restore-notes/f=1 f=1 " +
	"sub/.homebutler-before-restore-20261222-101500/f=1"

func unpacked(t *testing.T, payload string) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("tar", "xzf", payload, "-C", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return dir
}

func TestAVolumeIsCopiedWithoutWhatARestoreLeftInIt(t *testing.T) {
	source, to := tree(t, t.TempDir(), oursAndNot), t.TempDir()
	script := strings.ReplaceAll(copyScript, `--exclude "./`, `--exclude "`+topOfTar(context.Background()))
	run := func(args ...string) string {
		return inDir(t, script, map[string]string{"/source": source, "/backup/": to + "/"}, append([]string{"v.tar.gz"}, args...)...)
	}
	// Not before it knows that the restore whose staging this is has ended.
	if out := run(); !strings.HasSuffix(out, "\nasks") || len(remaining(t, to)) != 0 {
		t.Errorf("began beside a restore's staging, and said %q", out)
	}
	names := ourNames(run(".homebutler-restore-812-0a1b2c3d"))
	slices.Sort(names)
	want := []string{insidePrefix + "20261222-101500", insidePrefix + "20261222-101500-2", ".homebutler-restore-812-0a1b2c3d"}
	if !slices.Equal(names, want) {
		t.Errorf("left out %v, want %v", names, want)
	}
	wantContents(t, unpacked(t, filepath.Join(to, "v.tar.gz")), notOurs)
}

func TestABackupSaysWhichOldCopiesItLeavesOut(t *testing.T) {
	source := tree(t, filepath.Join(t.TempDir(), "data"), oursAndNot)
	composeDocker(t, nil, composeContainer{project: "p", service: "web", running: true, mounts: []Mount{bind(source, "/data")}})
	result, err := Run(t.TempDir(), "", RetentionConfig{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Volumes != 1 || len(result.LeftOut) != 3 {
		t.Fatalf("result = %+v, want one mount and the three folders that are not in it", result)
	}
	for _, l := range result.LeftOut {
		if filepath.Dir(l.Target) != source || l.Reason != whyOurs(filepath.Base(l.Target)) {
			t.Errorf("left out %+v", l)
		}
	}
	files := unpacked(t, result.Archive)
	payloads, _ := filepath.Glob(filepath.Join(files, "*", "volumes", "*.tar.gz"))
	if len(payloads) != 1 {
		t.Fatalf("payloads = %v", payloads)
	}
	wantContents(t, unpacked(t, payloads[0]), notOurs)
}

func TestACutOffRestoreIsReportedUntilItIsRunAgain(t *testing.T) {
	s := oneSite(t)
	folder := filepath.Dir(s.archive)
	app := &fakeContainer{id: fullID("1"), name: "app", status: "running", mounts: []map[string]any{bindOf(s.path("data"), true)}}
	d := useDocker(t, app)
	d.on["stop"] = func([]string) error { panic(killed{}) }
	opts := RestoreOptions{Service: "s0", AllowBind: []string{s.dir}, NoKeep: true}
	func() {
		defer func() { _ = recover() }()
		_, _ = Restore(s.archive, opts)
	}()

	// The process that was killed had another number than this one.
	note, err := readJournal(folder)
	if err != nil || len(note.Restores) != 1 {
		t.Fatalf("note = %+v", note)
	}
	note.Restores[0].Pid = 1 << 30
	writeJournal(folder, note)

	cut := CutOffRestores(folder)
	if len(cut) != 1 || cut[0].Archive != s.archive || !slices.Equal(cut[0].Containers, []string{"app"}) {
		t.Fatalf("cut off = %+v", cut)
	}
	want := "homebutler restore " + s.archive + " --service s0 --allow-bind " + s.dir + " --no-keep"
	if strings.TrimPrefix(cut[0].Command, "sudo ") != want {
		t.Errorf("command = %q, want %q", cut[0].Command, want)
	}

	// A number in use says nothing by itself: a restore that runs has the lock.
	note.Restores[0].Pid = os.Getpid()
	writeJournal(folder, note)
	if len(CutOffRestores(folder)) != 1 {
		t.Error("not reported because its process number is in use again")
	}
	f, err := os.OpenFile(filepath.Join(folder, lockFileName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := filelock.Try(f); err != nil {
		t.Fatal(err)
	}
	if got := CutOffRestores(folder); len(got) != 0 {
		t.Errorf("a restore that is running is reported: %+v", got)
	}
	filelock.Unlock(f)

	d.on["stop"] = nil
	app.status = "exited"
	if _, err := Restore(s.archive, opts); err != nil {
		t.Fatal(err)
	}
	if got := CutOffRestores(folder); len(got) != 0 || app.status != "running" {
		t.Errorf("after running it again: %+v, app %s", got, app.status)
	}
}

// A dashboard request goes on after its restore, to write down how it ended.
func TestWaitIdleWaitsForWhoAskedForIt(t *testing.T) {
	done := KeepAlive()
	idle := make(chan struct{})
	go func() { WaitIdle(); close(idle) }()
	select {
	case <-idle:
		t.Fatal("did not wait")
	case <-time.After(50 * time.Millisecond):
	}
	done()
	<-idle
}
