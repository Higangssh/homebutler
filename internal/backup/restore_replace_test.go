package backup

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/util"
)

// No test in this package reaches a real daemon through a restore. Without a
// fake it is told that Docker is not running, which is the case in which a
// folder can still be restored. The watcher's records go to a folder that is
// not the developer's own.
func init() {
	execDocker = noDocker
	restoreLocks = os.TempDir()
	startResumer = func([]string) (func(string), func()) { return func(string) {}, func() {} }
	tellAll = func(context.Context, string, []string) (func(), error) { return func() {}, nil }
	deliberate.SharedHolds = func() ([]deliberate.SharedHold, error) { return nil, nil }
	deliberate.Dir = func() (string, error) {
		return filepath.Join(os.TempDir(), "homebutler-test-deliberate"), nil
	}
}

func noDocker(context.Context, io.Reader, ...string) (string, error) {
	return "", errors.New("Cannot connect to the Docker daemon at unix:///nowhere. Is the docker daemon running?")
}

type fakeContainer struct {
	id, name, status string
	started          string
	mounts           []map[string]any
	autoRemove       bool
	network          string
	labels           map[string]string
	healthCheck      bool

	published, address, alias string
}

func volumeOf(name string) map[string]any {
	return map[string]any{"Type": "volume", "Name": name, "RW": true}
}

func bindOf(source string, rw bool) map[string]any {
	return map[string]any{"Type": "bind", "Source": source, "RW": rw}
}

// fullID is a container id of the form docker gives. The note a restore leaves
// takes no other.
func fullID(digit string) string { return strings.Repeat(digit, 64) }

// fakeDocker answers the commands a restore gives.
type fakeDocker struct {
	t          *testing.T
	mu         sync.Mutex
	containers []*fakeContainer
	volumes    []string
	leftovers  string // what `ps -a --filter label=` lists
	calls      []string
	runs       int
	// on is asked first, by the command's first words; it may return an error.
	on map[string]func(args []string) error
	// says is what a command with no answer of its own prints.
	says func(args []string) string
}

func useDocker(t *testing.T, containers ...*fakeContainer) *fakeDocker {
	t.Helper()
	f := &fakeDocker{t: t, containers: containers, on: map[string]func([]string) error{}}
	saved, savedDir, records := execDocker, deliberate.Dir, t.TempDir()
	execDocker = f.exec
	deliberate.Dir = func() (string, error) { return records, nil }
	t.Cleanup(func() { execDocker, deliberate.Dir = saved, savedDir })
	return f
}

func (f *fakeDocker) find(id string) *fakeContainer {
	for _, c := range f.containers {
		if c.id == id {
			return c
		}
	}
	return nil
}

func (f *fakeDocker) exec(_ context.Context, _ io.Reader, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, strings.Join(args, " "))
	if on := f.on[args[0]]; on != nil {
		if err := on(args); err != nil {
			return "", err
		}
	}
	switch args[0] {
	case "ps":
		if args[1] == "-a" {
			return f.leftovers, nil
		}
		var ids []string
		for _, c := range f.containers {
			if args[1] == "--all" || c.status == "running" || c.status == "paused" || c.status == "restarting" {
				ids = append(ids, c.id)
			}
		}
		return strings.Join(ids, "\n"), nil
	case "pause", "unpause":
		return "", f.pause(args[0], f.find(args[1]))
	case "context", "events", "image", "pull":
	case "inspect":
		if at := slices.Index(args, "--format"); at > 0 {
			c := f.find(args[len(args)-1])
			for _, named := range f.containers {
				if named.name == args[len(args)-1] {
					c = named
				}
			}
			if c == nil {
				return "", errors.New("exit status 1: Error: No such container: " + args[len(args)-1])
			}
			return strings.NewReplacer("{{.Id}}", c.id, "{{.State.Status}}", c.status, "{{.State.StartedAt}}", c.started).Replace(args[at+1]), nil
		}
		out := []map[string]any{}
		for _, id := range args[3:] {
			if c := f.find(id); c != nil {
				state := map[string]any{"Status": c.status, "StartedAt": c.started}
				if c.healthCheck {
					state["Health"] = map[string]any{"Status": "healthy"}
				}
				out = append(out, map[string]any{
					"Id": c.id, "Name": "/" + c.name, "Mounts": c.mounts,
					"State":      state,
					"Config":     map[string]any{"Labels": c.labels},
					"HostConfig": map[string]any{"AutoRemove": c.autoRemove, "NetworkMode": c.network},
					"NetworkSettings": map[string]any{
						"Ports":    map[string]any{"2375/tcp": []map[string]string{{"HostPort": c.published}}},
						"Networks": map[string]any{"net": map[string]any{"IPAddress": c.address, "Aliases": []string{c.alias}}},
					},
				})
			}
		}
		data, err := json.Marshal(out)
		return string(data), err
	case "stop":
		f.find(args[1]).status = "exited"
	case "start":
		if c := f.find(args[1]); c.status != "running" {
			f.start(c)
		}
	case "rm", "run":
	case "info":
		return "/var/lib/docker", nil
	case "volume":
		switch args[1] {
		case "ls":
			if name, ok := strings.CutPrefix(args[len(args)-1], "name="); ok && slices.Contains(f.volumes, name) {
				return name, nil
			}
		case "create":
			f.volumes = append(f.volumes, args[len(args)-1])
		case "rm":
			f.volumes = slices.DeleteFunc(f.volumes, func(v string) bool { return v == args[2] })
		case "inspect":
			return "[]", nil
		}
	default:
		f.t.Errorf("unexpected docker %s", strings.Join(args, " "))
	}
	if f.says != nil {
		return f.says(args), nil
	}
	return "", nil
}

// start is a container starting, whoever asked for it. Every run begins at
// another time, which is how one is told from the next.
func (f *fakeDocker) start(c *fakeContainer) {
	f.runs++
	c.status = "running"
	c.started = time.Date(2027, 1, 1, 0, 0, f.runs, 0, time.UTC).Format(time.RFC3339Nano)
}

// pause pauses or resumes a container, with docker's words when it cannot.
func (f *fakeDocker) pause(how string, c *fakeContainer) error {
	from, to := "running", "paused"
	if how == "unpause" {
		from, to = to, from
	}
	switch {
	case c.status == from:
		c.status = to
		return nil
	case c.status == "paused":
		return fmt.Errorf("exit status 1: Error response from daemon: container %s is already paused", c.id)
	case how == "unpause" && c.status == "running":
		return fmt.Errorf("exit status 1: Error response from daemon: Container %s is not paused", c.id)
	}
	return fmt.Errorf("exit status 1: Error response from daemon: Container %s is not running", c.id)
}

func (f *fakeDocker) called(prefix string) []string {
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// tree writes files under dir; a name ending in / is a folder.
func tree(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if strings.HasSuffix(name, "/") {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// contents lists the files under dir as name=content, sorted.
func contents(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		data, _ := os.ReadFile(p)
		out = append(out, rel+"="+string(data))
		return nil
	})
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func wantContents(t *testing.T, dir, want string) {
	t.Helper()
	if got := contents(t, dir); got != want {
		t.Errorf("%s holds %q, want %q", filepath.Base(dir), got, want)
	}
}

// wantNothingLeft fails when a restore left staging, a note or its unpacked
// archive behind.
func wantNothingLeft(t *testing.T, dir string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if err == nil && (strings.Contains(filepath.Base(p), stagePrefix) || filepath.Base(p) == journalName) {
			t.Errorf("left behind: %s", p)
		}
		return nil
	})
}

// site is a machine with an archive of folders and the same folders changed
// since. dir is resolved, as targets are.
type site struct {
	dir     string
	archive string
}

// newSite archives each named folder under dir and then runs changed. The
// services are s0, s1 and on, one per folder.
func newSite(t *testing.T, folders map[string]map[string]string, order ...string) site {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := site{dir: filepath.Join(base, "srv")}
	root := filepath.Join(base, "bk", "backup_x")
	volumes := tree(t, filepath.Join(root, "volumes"), nil)
	m := Manifest{Version: "1"}
	for i, name := range order {
		path := tree(t, filepath.Join(s.dir, name), folders[name])
		if _, err := util.RunCmd("tar", "czf", payloadOf(path, volumes), "-C", path, "."); err != nil {
			t.Skipf("tar not available: %v", err)
		}
		m.Services = append(m.Services, ServiceInfo{Name: fmt.Sprintf("s%d", i), Mounts: []Mount{{Type: "bind", Name: path, Source: path}}})
	}
	s.pack(t, m)
	return s
}

// pack writes the manifest and makes the archive from what is in backup_x.
func (s *site) pack(t *testing.T, m Manifest) {
	t.Helper()
	bk := filepath.Join(filepath.Dir(s.dir), "bk")
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bk, "backup_x", "manifest.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	s.archive = filepath.Join(bk, "a.tar.gz")
	if _, err := util.RunCmd("tar", "czf", s.archive, "-C", bk, "backup_x"); err != nil {
		t.Fatal(err)
	}
}

// payloadOf is where a mount of this name has its data.
func payloadOf(name, volumes string) string { return mountArchivePath(Mount{Name: name}, volumes) }

func (s *site) path(name string) string { return filepath.Join(s.dir, name) }

func (s *site) rewrite(t *testing.T, name string, files map[string]string) {
	t.Helper()
	if err := os.RemoveAll(s.path(name)); err != nil {
		t.Fatal(err)
	}
	tree(t, s.path(name), files)
}

func (s *site) restore() (*RestoreResult, error) {
	return Restore(s.archive, RestoreOptions{AllowBind: []string{s.dir}})
}

// oneSite is the case of #477: a database closed cleanly when it was backed up,
// and an unclean log beside it now.
func oneSite(t *testing.T) site {
	s := newSite(t, map[string]map[string]string{"data": {"app.db": "old", "sub/f": "1"}}, "data")
	s.rewrite(t, "data", map[string]string{"app.db": "new", "app.db-wal": "log", "sub/f": "2", "sub/g": "2"})
	return s
}

const (
	oneOld = "app.db=old sub/f=1"
	oneNew = "app.db-wal=log app.db=new sub/f=2 sub/g=2"
)

func TestRestoreLeavesNothingNewerThanTheBackup(t *testing.T) {
	s := oneSite(t)
	result, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	wantContents(t, s.path("data"), oneOld)
	wantNothingLeft(t, s.dir)
	if result.Status != RestoreComplete || len(result.Restored) != 1 || result.Restored[0].Target != s.path("data") {
		t.Errorf("result = %+v", result)
	}
	if len(result.Kept) != 1 || result.Kept[0].Earlier {
		t.Fatalf("kept = %+v, want the replaced data", result.Kept)
	}
	wantContents(t, result.Kept[0].Path, oneNew)
	if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "Docker is not running") {
		t.Errorf("warnings = %q, want one saying the containers were not checked", result.Warnings)
	}
}

// Running it again must not put the restored data where the original is kept.
func TestRestoringTwiceKeepsTheOriginal(t *testing.T) {
	s := oneSite(t)
	first, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	original := first.Kept[0].Path
	wantContents(t, original, oneNew)
	if len(second.Kept) != 2 || second.Kept[0].Path == original || second.Kept[1].Path != original || !second.Kept[1].Earlier {
		t.Errorf("kept = %+v, want a new copy and the original named as an earlier one", second.Kept)
	}
}

func TestRestoreTargetTakesTheArchivedMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no modes")
	}
	s := newSite(t, map[string]map[string]string{"deep/data": {"f": "1"}}, "deep/data")
	if err := os.Chmod(s.path("deep/data"), 0o710); err != nil {
		t.Fatal(err)
	}
	payload := payloadOf(s.path("deep/data"), filepath.Join(filepath.Dir(s.archive), "backup_x", "volumes"))
	if _, err := util.RunCmd("tar", "czf", payload, "-C", s.path("deep/data"), "."); err != nil {
		t.Fatal(err)
	}
	s.pack(t, Manifest{Services: []ServiceInfo{{Name: "s", Mounts: []Mount{{Type: "bind", Name: s.path("deep/data"), Source: s.path("deep/data")}}}}})

	// The folder and the one above it are gone, as on a new machine.
	if err := os.RemoveAll(s.path("deep")); err != nil {
		t.Fatal(err)
	}
	result, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(s.path("deep/data"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o710 {
		t.Errorf("mode = %o, want the archive's 710", info.Mode().Perm())
	}
	if len(result.Kept) != 0 {
		t.Errorf("kept = %+v with nothing there before", result.Kept)
	}
}

// damage flips bytes in one payload in a way only the checksum shows.
func (s *site) damage(t *testing.T, name string) {
	t.Helper()
	payload := payloadOf(s.path(name), filepath.Join(filepath.Dir(s.archive), "backup_x", "volumes"))
	data, err := os.ReadFile(payload)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-6] ^= 0xff // the CRC, eight bytes from the end
	if err := os.WriteFile(payload, data, 0o644); err != nil {
		t.Fatal(err)
	}
	var m Manifest
	raw, _ := os.ReadFile(filepath.Join(filepath.Dir(s.archive), "backup_x", "manifest.json"))
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	s.pack(t, m)
}

func twoSites(t *testing.T) site {
	s := newSite(t, map[string]map[string]string{"a": {"f": "a1"}, "b": {"f": "b1"}}, "a", "b")
	s.rewrite(t, "a", map[string]string{"f": "a2", "n": "a2"})
	s.rewrite(t, "b", map[string]string{"f": "b2", "n": "b2"})
	return s
}

func TestADamagedPayloadChangesNothingAnywhere(t *testing.T) {
	s := twoSites(t)
	s.damage(t, "b")
	d := useDocker(t, &fakeContainer{id: "c1", name: "app", status: "running", mounts: []map[string]any{bindOf(s.path("a"), true)}})

	_, err := s.restore()
	if err == nil || !strings.Contains(err.Error(), "nothing was changed") || !strings.Contains(err.Error(), s.path("b")) {
		t.Fatalf("err = %v, want it to name the mount and say nothing was changed", err)
	}
	wantContents(t, s.path("a"), "f=a2 n=a2")
	wantContents(t, s.path("b"), "f=b2 n=b2")
	wantNothingLeft(t, s.dir)
	if stops := d.called("stop"); len(stops) != 0 {
		t.Errorf("stopped %v for a restore that could not go ahead", stops)
	}
}

// The second swap fails because its path was turned into a link while the
// container was being stopped, which is also the check that a target is still
// where it was when it was cleared.
func TestAFailedSwapPutsEveryMountBack(t *testing.T) {
	s := twoSites(t)
	outside := tree(t, filepath.Join(filepath.Dir(s.dir), "outside"), map[string]string{"canary": "ORIGINAL"})
	d := useDocker(t, &fakeContainer{id: "c1", name: "app", status: "running", mounts: []map[string]any{bindOf(s.dir, true)}})
	d.on["stop"] = func([]string) error {
		if err := os.Rename(s.path("b"), s.path("b-moved")); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(outside, s.path("b")); err != nil {
			t.Error(err)
		}
		return nil
	}
	_, err := s.restore()
	if err == nil || !strings.Contains(err.Error(), "changed while the restore ran") || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("err = %v", err)
	}
	wantContents(t, s.path("a"), "f=a2 n=a2")
	wantContents(t, outside, "canary=ORIGINAL")
	wantNothingLeft(t, s.dir)
	if entries, _ := filepath.Glob(s.path("a" + keptInfix + "*")); len(entries) != 0 {
		t.Errorf("the undone swap left %v", entries)
	}
	if d.find("c1").status != "running" {
		t.Error("the container was not started again after the failure")
	}
}

func TestContainersUsingTheDataAreStoppedForTheSwapOnly(t *testing.T) {
	s := oneSite(t)
	old, recent := "2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z"
	d := useDocker(t,
		&fakeContainer{id: "db", name: "db", status: "running", started: old, mounts: []map[string]any{bindOf(s.path("data"), true)}},
		&fakeContainer{id: "above", name: "above", status: "running", started: recent, mounts: []map[string]any{bindOf(s.dir, true)}},
		&fakeContainer{id: "inside", name: "inside", status: "restarting", mounts: []map[string]any{bindOf(s.path("data/sub"), false)}},
		&fakeContainer{id: "watcher", name: "node-exporter", status: "running", mounts: []map[string]any{bindOf("/", false)}},
		&fakeContainer{id: "other", name: "other", status: "running", mounts: []map[string]any{bindOf(s.path("data-other"), true)}},
		&fakeContainer{id: "off", name: "off", status: "exited", mounts: []map[string]any{bindOf(s.path("data"), true)}},
	)
	var stopped, started []string
	d.on["stop"] = func(args []string) error {
		wantContents(t, s.path("data"), oneNew)
		if staged, _ := filepath.Glob(s.path(".data" + stagePrefix + "*")); len(staged) != 1 {
			t.Errorf("a container was stopped with %d staged folders ready, want 1", len(staged))
		}
		stopped = append(stopped, args[1])
		return nil
	}
	d.on["start"] = func(args []string) error {
		wantContents(t, s.path("data"), oneOld)
		started = append(started, args[1])
		return nil
	}

	result, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	// Newest first, and the reverse on the way back: what starts later may
	// need what started earlier.
	if want := []string{"above", "db", "inside"}; !slices.Equal(stopped, want) {
		t.Errorf("stopped %v, want %v", stopped, want)
	}
	if want := []string{"inside", "db", "above"}; !slices.Equal(started, want) {
		t.Errorf("started %v, want %v", started, want)
	}
	if len(result.Stopped) != 3 || len(result.Started) != 3 {
		t.Errorf("result names stopped %v and started %v", result.Stopped, result.Started)
	}
	if d.find("off").status != "exited" {
		t.Error("started a container its user had stopped")
	}

	// The watcher asks about the death as a stop, and `watch check` about the
	// new run as a restart of the old one.
	run, _ := time.Parse(time.RFC3339, old)
	if _, ok := deliberate.Stopped("db", run, time.Now()); !ok {
		t.Error("the watcher would record the stop as a crash")
	}
	if _, ok := deliberate.Started("db", run, time.Now()); !ok {
		t.Error("watch check would record the new run as a crash")
	}
}

func TestAContainerThatCannotBeStoppedStopsTheRestore(t *testing.T) {
	cases := map[string]func(*fakeContainer, *fakeDocker){
		"was started with --rm": func(c *fakeContainer, _ *fakeDocker) { c.autoRemove = true },
		"is paused":             func(c *fakeContainer, _ *fakeDocker) { c.status = "paused" },
		"wait for it to finish": func(c *fakeContainer, _ *fakeDocker) {
			c.status, c.started = "paused", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
			deliberate.HoldPaused(c.name, "backup", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
		},
		"a homebutler backup is copying": func(c *fakeContainer, _ *fakeDocker) { // another user's
			c.status = "paused"
			deliberate.SharedHolds = func() ([]deliberate.SharedHold, error) {
				return []deliberate.SharedHold{{By: "backup", Containers: []string{c.name}}}, nil
			}
		},
		"swarm service": func(c *fakeContainer, _ *fakeDocker) {
			c.labels = map[string]string{"com.docker.swarm.service.name": "x"}
		},
		"another homebutler restore": func(c *fakeContainer, _ *fakeDocker) {
			c.name, c.labels = "homebutler-restore-77-0000000a-2", map[string]string{helperLabel: "restore"}
		},
		"permission to stop": func(_ *fakeContainer, d *fakeDocker) {
			d.on["stop"] = func(args []string) error {
				if args[1] == "c2" {
					return errors.New("no permission to stop")
				}
				return nil
			}
		},
	}
	nobody := deliberate.SharedHolds
	for want, set := range cases {
		t.Run(want, func(t *testing.T) {
			t.Cleanup(func() { deliberate.SharedHolds = nobody })
			s := oneSite(t)
			mounts := []map[string]any{bindOf(s.path("data"), true)}
			c := &fakeContainer{id: "c2", name: "two", status: "running", mounts: mounts}
			d := useDocker(t, &fakeContainer{id: "c1", name: "one", status: "running", started: "2026-01-01T00:00:00Z", mounts: mounts}, c)
			set(c, d)
			_, err := s.restore()
			if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "nothing was changed") {
				t.Fatalf("err = %v, want it to say %q and that nothing was changed", err, want)
			}
			wantContents(t, s.path("data"), oneNew)
			wantNothingLeft(t, filepath.Dir(s.dir))
			if d.find("c1").status != "running" {
				t.Error("the other container was left stopped")
			}
		})
	}
}

func TestAContainerThatComesBackStopsTheSwap(t *testing.T) {
	s := oneSite(t)
	d := useDocker(t, &fakeContainer{id: "c1", name: "app", status: "running", mounts: []map[string]any{bindOf(s.path("data"), true)}})
	d.on["stop"] = func([]string) error {
		d.containers = append(d.containers, &fakeContainer{id: "c2", name: "again", status: "running", mounts: d.containers[0].mounts})
		return nil
	}
	if _, err := s.restore(); err == nil || !strings.Contains(err.Error(), "again started using the data") {
		t.Fatalf("err = %v", err)
	}
	wantContents(t, s.path("data"), oneNew)
}

func TestAContainerThatDoesNotStartAgainIsAnErrorWithTheResult(t *testing.T) {
	s := oneSite(t)
	d := useDocker(t, &fakeContainer{id: "c1", name: "app", status: "running", mounts: []map[string]any{bindOf(s.path("data"), true)}})
	d.on["start"] = func([]string) error { return errors.New("port is already allocated") }
	result, err := s.restore()
	if err == nil || result == nil {
		t.Fatalf("result = %v, err = %v; want both", result, err)
	}
	for _, want := range []string{"the data was restored", "container app", "port is already allocated", result.Kept[0].Path} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want %q in it", err, want)
		}
	}
	wantContents(t, s.path("data"), oneOld)
}

// A restore that was killed cannot start what it stopped. It leaves a note,
// and the next one does.
func TestAContainerAKilledRestoreLeftStoppedIsStarted(t *testing.T) {
	c1, c2 := fullID("1"), fullID("2")
	s := oneSite(t)
	d := useDocker(t,
		&fakeContainer{id: c1, name: "app", status: "exited", mounts: []map[string]any{bindOf(s.path("data"), true)}},
		&fakeContainer{id: c2, name: "unrelated", status: "exited", mounts: []map[string]any{bindOf("/elsewhere", true)}},
	)
	folder := filepath.Dir(s.archive)
	other := journalEntry{Archive: "other.tar.gz", Stopped: []dataUser{{ID: c1, Name: "app"}, {ID: c2, Name: "unrelated"}, {ID: fullID("3"), Name: "gone"}}}
	writeJournal(folder, journal{Restores: []journalEntry{other}})
	noted := func() []string {
		var out []string
		for _, c := range CutOffRestores(folder) {
			out = append(out, c.Command+": "+strings.Join(c.Containers, ","))
		}
		return out
	}

	// A failure leaves both where they are, still noted.
	s.damage(t, "data")
	if _, err := s.restore(); err == nil {
		t.Fatal("restored a damaged archive")
	}
	if n := noted(); len(n) != 1 || d.find(c1).status != "exited" {
		t.Fatalf("after a failure: note = %q, app %s", n, d.find(c1).status)
	}

	s.damage(t, "data") // flips the same byte back
	result, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.Started, []string{"app"}) || d.find(c2).status != "exited" {
		t.Errorf("started %v, want only the container of this data", result.Started)
	}
	// The other one needs the restore that stopped it, not this one.
	if n := noted(); !slices.Equal(n, []string{"homebutler restore " + filepath.Join(folder, "other.tar.gz") + ": unrelated"}) {
		t.Errorf("note = %q, want the other container still in it, with its own restore", n)
	}
}

func TestRestoreStatusSaysHowMuchCameBack(t *testing.T) {
	s := twoSites(t)
	cases := []struct {
		allow   []string
		status  RestoreStatus
		nothing bool
	}{
		{[]string{s.dir}, RestoreComplete, false},
		{[]string{s.path("a")}, RestorePartial, false},
		{nil, RestoreNone, true},
	}
	for _, c := range cases {
		r, err := Restore(s.archive, RestoreOptions{AllowBind: c.allow})
		if err != nil {
			t.Fatal(err)
		}
		if r.Status != c.status || r.NothingRestored() != c.nothing || len(r.Restored)+len(r.Refused) != 2 {
			t.Errorf("allowing %v: status %s, nothing restored %v, restored %v, refused %v", c.allow, r.Status, r.NothingRestored(), r.Restored, r.Refused)
		}
	}

	// An archive with nothing in it is not a refusal.
	empty := createDrillArchive(t, []ServiceInfo{{Name: "it-tools"}})
	r, err := Restore(empty, RestoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != RestoreNone || r.NothingRestored() {
		t.Errorf("an archive with no data: status %s, refused %v", r.Status, r.NothingRestored())
	}
}

// An installed app's data folder is permitted, exactly. The folder above holds
// docker-compose.yml, and what an archive could put there the next
// `docker compose up` would run.
func TestOnlyTheAppsOwnFolderIsPermittedByItself(t *testing.T) {
	s := newSite(t, map[string]map[string]string{"app/data": {"f": "1", "sub/g": "1"}}, "app/data")
	data := s.path("app/data")
	allowed := func(target string, folders ...string) bool {
		_, err := refuseMount(Mount{Type: "bind", Source: target}, RestoreOptions{AppData: folders})
		return err == nil
	}
	if !allowed(data, data) {
		t.Error("the app's own data folder was refused")
	}
	for _, target := range []string{s.path("app"), s.dir, s.path("app/data/sub"), s.path("app/data/../docker-compose.yml"), s.path("other/data")} {
		if allowed(target, data) {
			t.Errorf("%s was permitted by %s", target, data)
		}
	}

	link := s.path("link")
	if err := os.Symlink(data, link); err != nil {
		t.Skip(err)
	}
	if !allowed(link, link) {
		t.Error("an app whose data folder is a link to another disk was refused")
	}

	r, err := Restore(s.archive, RestoreOptions{AppData: []string{data}})
	if err != nil || r.Status != RestoreComplete {
		t.Errorf("result = %+v, err = %v", r, err)
	}
}

// Two mounts of one archive, one inside the other.
func TestANestedMountIsRestoredInsideTheOuterOne(t *testing.T) {
	s := newSite(t, map[string]map[string]string{
		"app":    {"conf": "1", "db/stale": "from the outer payload"},
		"app/db": {"table": "1"},
	}, "app", "app/db")
	// The outer payload was made before the inner folder had its file.
	s.rewrite(t, "app", map[string]string{"conf": "2", "new": "2", "db/table": "2", "db/wal": "2"})
	r, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	wantContents(t, s.path("app"), "conf=1 db/stale=from the outer payload db/table=1")
	if len(r.Restored) != 2 || len(r.Kept) != 1 {
		t.Errorf("restored %v, kept %v", r.Restored, r.Kept)
	}
	wantContents(t, r.Kept[0].Path, "conf=2 db/table=2 db/wal=2 new=2")
}

func TestStagedPlaceStopsAtASymlinkAnywhereOnTheWay(t *testing.T) {
	root := tree(t, t.TempDir(), map[string]string{"real/f": ""})
	if err := os.Symlink("/etc", filepath.Join(root, "hop")); err != nil {
		t.Skip(err)
	}
	for rel, ok := range map[string]bool{"real": true, "real/new/deeper": true, "hop": false, "hop/cron.d": false, "../x": false} {
		if _, reason := stagedPlace(root, rel); (reason == "") != ok {
			t.Errorf("%s: reason %q, want allowed %v", rel, reason, ok)
		}
	}
}

func TestTheArchiveIsNotMovedAwayWithItsTarget(t *testing.T) {
	s := oneSite(t)
	inside := filepath.Join(s.path("data"), "bk")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(s.archive, filepath.Join(inside, "a.tar.gz")); err != nil {
		t.Fatal(err)
	}
	s.archive = filepath.Join(inside, "a.tar.gz")
	if _, err := s.restore(); err == nil || !strings.Contains(err.Error(), "the backup folder") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(s.archive); err != nil {
		t.Error(err)
	}
}

// A folder whose parent cannot be written to is swapped from the inside.
func inPlaceSite(t *testing.T) (site, *bindTarget, *job) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a user that permissions apply to")
	}
	s := oneSite(t)
	if err := os.Chmod(s.dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(s.dir, 0o755) })
	j := startJob("restore", filepath.Dir(s.archive))
	t.Cleanup(j.end)
	b := &bindTarget{
		path:    s.path("data"),
		payload: payloadOf(s.path("data"), filepath.Join(filepath.Dir(s.archive), "backup_x", "volumes")),
		asRoot:  func(op string, cause error) error { return fmt.Errorf("%s: %w", op, cause) },
	}
	return s, b, j
}

func TestAFolderThatCannotBeRenamedIsSwappedInPlace(t *testing.T) {
	s, b, j := inPlaceSite(t)
	for _, step := range []func(*job) error{b.prepare, b.stage, b.keep, b.swap} {
		if err := step(j); err != nil {
			t.Fatal(err)
		}
	}
	if !b.inPlace {
		t.Fatal("did not choose the in-place swap")
	}
	// Taken back, it is as it was; done again, it is restored.
	if err := b.undo(j); err != nil {
		t.Fatal(err)
	}
	if err := b.discard(j); err != nil {
		t.Fatal(err)
	}
	wantContents(t, s.path("data"), oneNew)
	wantNothingLeft(t, s.dir)

	r, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Kept) != 1 || filepath.Dir(r.Kept[0].Path) != s.path("data") {
		t.Fatalf("kept = %+v, want a folder inside the target", r.Kept)
	}
	wantContents(t, r.Kept[0].Path, oneNew)
	if err := os.RemoveAll(r.Kept[0].Path); err != nil {
		t.Fatal(err)
	}
	wantContents(t, s.path("data"), oneOld)
	if len(r.Warnings) != 2 || !strings.Contains(r.Warnings[1], "hidden folder inside it") {
		t.Errorf("warnings = %q", r.Warnings)
	}
}

// A kill while the old files are being moved out leaves them in two places.
// The next restore puts them together before it keeps them.
func TestAHalfMovedFolderIsPutTogetherAgain(t *testing.T) {
	s, _, _ := inPlaceSite(t)
	kept := insidePrefix + "20260101-000000"
	tree(t, s.path("data"), map[string]string{kept + "/app.db": "new", stagePrefix + "0-0000dead/kept": kept})
	if err := os.Remove(s.path("data/app.db")); err != nil {
		t.Fatal(err)
	}
	r, err := s.restore()
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Kept) != 1 {
		t.Fatalf("kept = %+v", r.Kept)
	}
	wantContents(t, r.Kept[0].Path, oneNew)
	wantNothingLeft(t, s.dir)
}

func TestLeftoverStagingIsRemovedOnlyWhenItsOwnerIsGone(t *testing.T) {
	s := oneSite(t)
	dead := tree(t, s.path(".data"+stagePrefix+"0-0000dead"), map[string]string{"f": ""})
	live := tree(t, s.path(fmt.Sprintf(".data%s%d-0a0a0a0a", stagePrefix, os.Getppid())), map[string]string{"f": ""})
	if _, err := s.restore(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Error("staging of a run that is gone was left")
	}
	if _, err := os.Stat(live); err != nil {
		t.Error("staging of a run that is still going was removed")
	}
}

func TestCheckPayloadRefusesWhatLeavesTheVolume(t *testing.T) {
	dir := t.TempDir()
	file := func(members ...tarMember) string {
		p := filepath.Join(dir, "p.tar.gz")
		writeTarGz(t, p, members)
		return p
	}
	check := func(name string, wantErr bool, members ...tarMember) {
		t.Helper()
		if _, err := checkPayload(context.Background(), file(members...), func(string) bool { return false }); (err != nil) != wantErr {
			t.Errorf("%s: err = %v, want an error: %v", name, err, wantErr)
		}
	}
	reg := func(name string) tarMember { return tarMember{name: name, typeflag: tar.TypeReg, body: "x"} }
	link := func(name, to string) tarMember {
		return tarMember{name: name, typeflag: tar.TypeSymlink, linkname: to}
	}
	check("absolute", true, reg("/etc/x"))
	check("climbing", true, reg("../db"))
	check("through a link", true, link("up", ".."), reg("up/db"))
	check("onto a link", true, link("up", "../db"), reg("up"))
	check("hard link from above", true, tarMember{name: "h", typeflag: tar.TypeLink, linkname: "../db"})
	check("ordinary", false, reg("./a"), link("./l", "/etc"), reg("./b"))

	p := file(reg("a"))
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data[:len(data)-9], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := checkPayload(context.Background(), p, func(string) bool { return false }); err == nil {
		t.Error("a payload cut short was accepted")
	}
}

func TestPathInside(t *testing.T) {
	for _, c := range []struct {
		parent, child, rel string
		ok                 bool
	}{
		{"/srv/a", "/srv/a", ".", true},
		{"/srv/a", "/srv/a/b/c", "b/c", true},
		{"/", "/srv/a", "srv/a", true},
		{"/srv/a", "/srv/ab", "", false},
		{"/srv/a/b", "/srv/a", "", false},
	} {
		if rel, ok := pathInside(c.parent, c.child); ok != c.ok || rel != c.rel {
			t.Errorf("pathInside(%s, %s) = %q, %v", c.parent, c.child, rel, ok)
		}
	}
	real := tree(t, filepath.Join(t.TempDir(), "real"), map[string]string{"sub/": ""})
	link := filepath.Join(filepath.Dir(real), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	if rel, ok := pathInside(real, filepath.Join(link, "sub")); !ok || rel != "sub" {
		t.Errorf("a path through a link was not recognised: %q, %v", rel, ok)
	}
}
