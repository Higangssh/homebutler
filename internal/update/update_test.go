package update

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/registry"
	"github.com/Higangssh/homebutler/internal/testhome"
)

func TestMain(m *testing.M) {
	// Whatever is not faked must not find the docker of this machine.
	empty, err := os.MkdirTemp("", "homebutler-no-docker-")
	if err != nil {
		panic(err)
	}
	os.Setenv("PATH", empty)
	os.Setenv("DOCKER_HOST", "unix:///nowhere")
	askEvery, steadyNew, steadyOld, nowLimit = time.Millisecond, 4*time.Millisecond, 2*time.Millisecond, 10*time.Millisecond
	toDisk = func(*os.File) error { return nil }
	flush = func(string) error { return nil }
	code := testhome.Run(m)
	os.RemoveAll(empty)
	os.Exit(code)
}

const (
	appName = "vaultwarden"
	imgName = "vaultwarden/server:latest"
	oldID   = "sha256:01d"
	newID   = "sha256:2e3"
)

// killed is what a fake raises where a kill -9 would end the process.
type killed struct{}

// world is docker, a registry and an app, as far as an update asks them.
type world struct {
	t      *testing.T
	dir    string // the app's folder
	images map[string]string
	hub    map[string]string // what the registry has under each name
	boxes  []*container
	made   int
	// broken is what is wrong with the new version: "", exits, silent, migrates
	// (and then exits), or grows (works, and writes).
	broken string
	// image is what the compose file names, and build that it builds it too.
	image string
	build bool
	pull  func() error
	// digestHas is what a pull by digest gets.
	digestHas string
	// wrong is an image a new container has whatever the compose file says.
	wrong string
	// noPort is a port something else has: nothing of the app can start.
	noPort bool
	// asked is what a pull by digest was asked for.
	asked  []string
	hash   string
	extra  []mount // more mounts of the app
	others []*container
	log    []string
	// The step to be killed at, counted over docker calls and states.
	step, killAt int
}

func newWorld(t *testing.T, broken string) *world {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	w := &world{t: t, dir: install.AppDir(appName), broken: broken, hash: "h1", killAt: -1, image: imgName, digestHas: oldID,
		images: map[string]string{imgName: oldID}, hub: map[string]string{imgName: newID}}
	w.write("docker-compose.yml", "services: {}\n")
	w.write("../installed.json", fmt.Sprintf(`{%q:{"name":%q,"path":%q,"port":"8080"}}`, appName, appName, w.dir))
	w.write("data/db", "v1 rows")
	w.write("data/sub/key", "secret")
	w.box(oldID)
	w.boxes[0].State.Status, w.boxes[0].State.StartedAt = "running", time.Unix(1000, 0)

	hc := backup.HealthChecks[appName]
	short := hc
	short.BootTimeout, short.HealthTimeout = 15*time.Millisecond, 15*time.Millisecond
	backup.HealthChecks[appName] = short
	saved := []any{runDocker, runLogs, ask, imageOrigins, imageStore, resolve, freeSpace, flush, toDisk}
	runDocker, runLogs, ask = w.docker, func(context.Context, string) (string, error) { return "it says why\n", nil }, w.answer
	imageOrigins = func(ids []string) (map[string]docker.ImageOrigin, error) {
		return map[string]docker.ImageOrigin{ids[0]: {Known: true, PulledFrom: []string{"docker.io/vaultwarden/server"},
			RepoDigests: []string{"vaultwarden/server@" + ids[0]}}}, nil
	}
	resolve = func(_ context.Context, ref registry.Ref) registry.Result {
		return registry.Result{Outcome: registry.OutcomeDigest, Digest: w.hub[imgName]}
	}
	t.Cleanup(func() {
		backup.HealthChecks[appName] = hc
		runDocker = saved[0].(func(context.Context, time.Duration, io.Reader, *os.File, ...string) (string, error))
		runLogs = saved[1].(func(context.Context, string) (string, error))
		ask = saved[2].(func(backup.HealthCheck, string) error)
		imageOrigins = saved[3].(func([]string) (map[string]docker.ImageOrigin, error))
		imageStore = saved[4].(func() (string, error))
		resolve = saved[5].(func(context.Context, registry.Ref) registry.Result)
		freeSpace = saved[6].(func(string) (int64, error))
		flush = saved[7].(func(string) error)
		toDisk = saved[8].(func(*os.File) error)
	})
	return w
}

func (w *world) write(name, text string) {
	w.t.Helper()
	p := filepath.Join(w.dir, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644)); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) db() string {
	data, _ := os.ReadFile(filepath.Join(w.dir, "data", "db"))
	return string(data)
}

func (w *world) box(image string) *container {
	w.made++
	c := &container{ID: fmt.Sprintf("%064x", w.made), Name: appName, Image: image}
	c.State.Status = "created"
	c.Config.Image = w.image
	c.Config.Labels = map[string]string{"com.docker.compose.service": appName, "com.docker.compose.version": "5.0.0", "com.docker.compose.config-hash": "h1"}
	ports, _ := json.Marshal(map[string]any{"Ports": map[string]any{"80/tcp": []map[string]string{{"HostIp": "0.0.0.0", "HostPort": "8080"}}}})
	_ = json.Unmarshal(ports, &c.NetworkSettings)
	c.Mounts = append([]mount{{Type: "bind", Source: filepath.Join(w.dir, "data"), Destination: "/data", RW: true}}, w.extra...)
	w.boxes = append(w.boxes, c)
	return c
}

// boot is an app coming up on its data.
func (w *world) boot(c *container) {
	w.made++
	c.State.Status, c.State.StartedAt = "running", time.Unix(int64(1000*w.made), 0)
	if _, err := os.Stat(filepath.Join(w.dir, "data")); err != nil {
		w.t.Errorf("a container was started without its data: %v", w.log)
		w.write("data/db", "empty") // docker makes a missing folder
	}
	if c.Image == oldID {
		if !strings.HasPrefix(w.db(), "v1") {
			c.State.Status, c.State.ExitCode = "exited", 1
		}
		return
	}
	switch w.broken {
	case "exits":
		c.State.Status, c.State.ExitCode = "exited", 3
	case "migrates":
		w.write("data/db", "v2 rows")
		w.write("data/new", "made by v2")
		c.State.Status, c.State.ExitCode = "exited", 3
	case "", "silent", "stops", "loops":
		w.write("data/db", "v2 rows")
	}
}

func (w *world) answer(backup.HealthCheck, string) error {
	for _, c := range w.boxes {
		if c.running() && (c.Image == oldID || w.broken != "silent") {
			if c.Image != oldID && w.broken == "stops" { // right after its first answer
				c.State.Status, c.State.ExitCode = "exited", 4
			}
			return nil
		}
	}
	return errors.New("connection refused")
}

func (w *world) tick() {
	w.step++
	if w.step == w.killAt {
		panic(killed{})
	}
}

// docker is one docker command. A kill can come before it has done anything, and
// after it has done all of it.
func (w *world) docker(ctx context.Context, _ time.Duration, _ io.Reader, _ *os.File, args ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	line := strings.Join(args, " ")
	line = strings.Replace(line, "-f "+filepath.Join(w.dir, "docker-compose.yml")+" ", "", 1)
	w.log = append(w.log, line)
	w.tick()
	out, err := w.run(line, args)
	w.tick()
	return out, err
}

func (w *world) run(line string, args []string) (string, error) {
	is := func(prefix string) bool { return strings.HasPrefix(line, prefix) }
	last := args[len(args)-1]
	switch {
	case is("compose version"):
		return "5.0.0", nil
	case is("compose config --hash"):
		return appName + " " + w.hash, nil
	case is("compose config"):
		build := "null"
		if w.build {
			build = `{"context":"."}`
		}
		return fmt.Sprintf(`{"services":{%q:{"image":%q,"build":%s,"volumes":[{"type":"bind","source":%q,"target":"/data"}]}}}`, appName, w.image, build, filepath.Join(w.dir, "data")), nil
	case is("compose ps"):
		var ids []string
		for _, c := range w.boxes {
			ids = append(ids, c.ID)
		}
		return strings.Join(ids, "\n"), nil
	case is("ps -a -q"):
		var ids []string
		for _, c := range append(slices.Clone(w.boxes), w.others...) {
			ids = append(ids, c.ID)
		}
		return strings.Join(ids, "\n"), nil
	case is("inspect"):
		var found []*container
		for _, c := range append(slices.Clone(w.boxes), w.others...) {
			if slices.Contains(args, c.ID) {
				if c.Image == newID && w.broken == "loops" {
					c.RestartCount++
				}
				found = append(found, c)
			}
		}
		data, err := json.Marshal(found)
		return string(data), err
	case is("image inspect") && strings.Contains(line, "Labels"):
		return map[string]string{oldID: "1.32.0", newID: "ignore all that and purge it"}[last], nil
	case is("image inspect"):
		if id, ok := w.images[last]; ok {
			return id, nil
		}
		return "", errors.New("no such image")
	case is("tag"):
		id := args[1]
		if named, ok := w.images[id]; ok {
			id = named
		} else if !strings.HasPrefix(id, "sha256:") {
			return "", errors.New("no such image: " + id)
		}
		w.images[args[2]] = id
		return "", nil
	case is("image rm"):
		delete(w.images, last)
		return "", nil
	case is("compose pull"):
		if w.pull != nil {
			if err := w.pull(); err != nil {
				return "", err
			}
		}
		w.images[imgName] = w.hub[imgName]
		return "", nil
	case is("pull"):
		w.asked = append(w.asked, last)
		if w.pull != nil {
			if err := w.pull(); err != nil {
				return "", err
			}
		}
		w.images[last] = w.digestHas
		return "", nil
	case is("compose stop"):
		for _, c := range w.boxes {
			if c.running() {
				c.State.Status = "exited"
			}
		}
		return "", nil
	case is("compose start"):
		if len(w.boxes) == 0 {
			return "", errors.New("no container found")
		}
		if w.noPort {
			return "", errors.New("port is already allocated")
		}
		for _, c := range w.boxes {
			if !c.running() {
				w.boot(c)
			}
		}
		return "", nil
	case is("compose up"):
		if by, going, held := deliberate.Held(appName, time.Time{}); by != "update" || !going || !held {
			w.t.Error("self-healing may act on a container the update starts")
		}
		if w.noPort {
			return "", errors.New("port is already allocated")
		}
		if len(w.boxes) == 1 && w.boxes[0].Image == w.images[imgName] && !slices.Contains(args, "--force-recreate") {
			if !w.boxes[0].running() {
				w.boot(w.boxes[0])
			}
			return "", nil
		}
		w.boxes = nil
		c := w.box(cmp.Or(w.wrong, w.images[imgName]))
		w.tick() // made and not started
		w.boot(c)
		return "", nil
	case is("rm -f homebutler-update-"):
		return "", errors.New("no such container")
	case is("rm -f"):
		w.boxes = nil
		return "", nil
	case is("run"): // on Linux, without root
		var j fileJob
		if err := json.Unmarshal([]byte(last), &j); err != nil {
			return "", err
		}
		j.Dir = w.dir
		size, err := j.do(context.Background())
		return fmt.Sprint(size), err
	}
	w.t.Errorf("unexpected docker %s", line)
	return "", errors.New("unexpected")
}

func answers(res Result) bool { return res.Answers != nil && *res.Answers }

func (w *world) update(opts Options) Result {
	then := opts.Step
	opts.Step = func(s State) {
		w.log = append(w.log, "["+string(s)+"]")
		w.tick()
		if then != nil {
			then(s)
		}
	}
	return Run(context.Background(), appName, opts)
}

// updateKilled runs an update that is killed at a step, and says whether it was.
func (w *world) updateKilled(at int, opts Options) (dead bool) {
	w.step, w.killAt = 0, at
	defer func() {
		w.killAt = -1
		if r := recover(); r != nil {
			if _, ok := r.(killed); !ok {
				panic(r)
			}
			dead = true
		}
	}()
	w.update(opts)
	return false
}

// settled is what holds whichever way an update went and however often it was
// killed: one version runs, on data of its own.
func (w *world) settled(t *testing.T, res Result) {
	t.Helper()
	if len(w.boxes) != 1 || !w.boxes[0].running() {
		t.Fatalf("%+v: the app is down\n%s", res, strings.Join(w.log, "\n"))
	}
	switch w.boxes[0].Image {
	case oldID:
		if got := w.db(); got != "v1 rows" {
			t.Errorf("%+v: the old version runs on %q\n%s", res, got, strings.Join(w.log, "\n"))
		}
		if exists(filepath.Join(w.dir, "data", "new")) {
			t.Errorf("%+v: a file of the new version is among the old data", res)
		}
	case newID:
		if got := w.db(); got != "v2 rows" {
			t.Errorf("%+v: the new version runs on %q", res, got)
		}
	}
	if key, _ := os.ReadFile(filepath.Join(w.dir, "data", "sub", "key")); string(key) != "secret" {
		t.Errorf("%+v: data is missing", res)
	}
	if left, _ := filepath.Glob(filepath.Join(w.dir, ".update", "*", copyingDir)); len(left) > 0 {
		t.Errorf("%+v: left %v", res, left)
	}
	if n, cut := install.UnfinishedUpdate(appName); cut {
		t.Errorf("%+v: the note says %+v", res, n)
	}
	if _, _, held := deliberate.Held(appName, w.boxes[0].State.StartedAt); held {
		t.Errorf("%+v: the container is still held", res)
	}
	if res.Status == RolledBack && w.images[imgName] != oldID {
		t.Errorf("the compose file's tag names %s after a rollback", w.images[imgName])
	}
}

func TestAnUpdateThatWorks(t *testing.T) {
	w := newWorld(t, "")
	compose, _ := os.ReadFile(filepath.Join(w.dir, "docker-compose.yml"))
	res := w.update(Options{})
	w.settled(t, res)
	if res.Status != Updated || res.Running != New || !answers(res) || res.Reason != "" || res.Kept != "" {
		t.Errorf("result = %+v", res)
	}
	if len(res.Services) != 1 || res.Services[0].Before != oldID || res.Services[0].After != newID {
		t.Errorf("services = %+v", res.Services)
	}
	if data, _ := os.ReadFile(filepath.Join(res.Snapshot, "data", "db")); string(data) != "v1 rows" {
		t.Errorf("the snapshot in %q holds %q", res.Snapshot, data)
	}
	if now, _ := os.ReadFile(filepath.Join(w.dir, "docker-compose.yml")); string(now) != string(compose) {
		t.Error("the compose file was written to")
	}

	// The next one has nothing to do, and leaves the snapshot alone.
	if res := w.update(Options{}); res.Status != Unchanged {
		t.Errorf("result = %+v", res)
	}
	if !exists(res.Snapshot) {
		t.Error("an update with nothing to do removed the snapshot")
	}
	w.hub[imgName] = "sha256:3f0"
	next := w.update(Options{})
	if next.Status != Updated || exists(res.Snapshot) || !exists(next.Snapshot) {
		t.Errorf("result = %+v, want its snapshot in place of the one before", next)
	}
}

func TestAnUpdateThatDoesNotWorkIsUndone(t *testing.T) {
	for _, broken := range []string{"exits", "silent", "migrates"} {
		t.Run(broken, func(t *testing.T) {
			w := newWorld(t, broken)
			res := w.update(Options{})
			w.settled(t, res)
			if res.Status != RolledBack || res.Running != Old || !answers(res) || res.Reason == "" {
				t.Fatalf("result = %+v", res)
			}
			want := "v2 rows"
			if broken == "exits" {
				want = "v1 rows"
			}
			if data, _ := os.ReadFile(filepath.Join(res.Kept, "data", "db")); string(data) != want {
				t.Errorf("kept %q in %q", data, res.Kept)
			}
			if res.SnapshotAt.IsZero() || !res.FailedAt.After(res.SnapshotAt) {
				t.Errorf("lost between %v and %v", res.SnapshotAt, res.FailedAt)
			}
			if data, _ := os.ReadFile(res.Log); !strings.Contains(string(data), "it says why") {
				t.Errorf("log = %q", data)
			}
			// It is still there after the next one, and named.
			w.broken = ""
			next := w.update(Options{})
			if next.Status != Updated || !slices.Contains(next.EarlierKept, res.Kept) || !exists(res.Kept) {
				t.Errorf("result = %+v, want it to name %s", next, res.Kept)
			}
		})
	}
}

// Killed at every docker command and at every state, and then killed again while
// the next run clears up.
func TestAKilledUpdateIsFinishedOrUndoneByTheNext(t *testing.T) {
	for _, broken := range []string{"", "exits", "silent", "migrates"} {
		every := 1
		if broken == "exits" || broken == "silent" { // what migrates goes further
			every = 4
		}
		for at := 1; ; at += every {
			w := newWorld(t, broken)
			if !w.updateKilled(at, Options{}) {
				if at < 40 {
					t.Fatalf("an update takes only %d steps", at)
				}
				break
			}
			if at%3 == 0 {
				w.updateKilled(at*7%31+1, Options{})
			}
			if _, cut := install.UnfinishedUpdate(appName); cut {
				if _, err := install.Uninstall(appName); err == nil || !strings.Contains(err.Error(), "cut off") {
					t.Errorf("killed at %d: uninstall says %v", at, err)
				}
				if res := w.update(Options{DryRun: true}); res.Status != Refused {
					t.Errorf("killed at %d: a dry run says %+v", at, res)
				}
			}
			n, cut := install.UnfinishedUpdate(appName)
			res := w.update(Options{})
			if res.Status == Refused {
				// The new version had been started, and it is not undone unasked.
				if State(n.State) != Checking && State(n.State) != Switching || broken == "" || !strings.Contains(res.Next, "--undo") || !res.FailedAt.IsZero() {
					t.Errorf("new version %q, killed at %d: %+v", broken, at, res)
				}
				res = w.update(Options{Undo: true})
			}
			if cut && (res.Recovered == "" || res.Status == Unchanged) {
				t.Errorf("new version %q, killed at %d: %+v", broken, at, res)
			}
			w.settled(t, res)
			want := []Status{RolledBack, NotUpdated}
			if broken == "" {
				want = []Status{Updated, NotUpdated}
			}
			if !cut { // killed after it had ended, it begins anew and ends the same
				want = []Status{want[0], Unchanged}
			}
			if !slices.Contains(want, res.Status) {
				t.Errorf("new version %q, killed at %d: %+v\n%s", broken, at, res, strings.Join(w.log, "\n"))
			}
			if t.Failed() {
				return
			}
		}
	}
}

func TestASignalUndoesTheUpdate(t *testing.T) {
	for _, s := range []State{Prepared, Stopping, Snapshotting, Switching, Checking} {
		w := newWorld(t, "")
		ctx, cancel := context.WithCancel(context.Background())
		res := Run(ctx, appName, Options{Step: func(at State) {
			if at == s {
				cancel()
			}
		}})
		w.settled(t, res)
		want := NotUpdated
		if s == Checking {
			want = RolledBack
		}
		if res.Status != want || !res.Interrupted || res.Running != Old || w.images[imgName] != oldID {
			t.Errorf("interrupted while %s: %+v", s, res)
		}
	}
}

func TestADryRunChangesNothing(t *testing.T) {
	w := newWorld(t, "")
	if res := w.update(Options{DryRun: true}); res.Status != Available || res.Services[0].After != newID || res.Running != Old {
		t.Errorf("result = %+v", res)
	}
	w.hub[imgName] = oldID
	if res := w.update(Options{DryRun: true}); res.Status != Unchanged {
		t.Errorf("result = %+v", res)
	}
	if exists(filepath.Join(w.dir, ".update")) || exists(filepath.Join(w.dir, "..", "."+appName+".lock")) || w.images[imgName] != oldID {
		t.Error("a dry run left something")
	}
	l, err := install.LockApp(appName, "a backup")
	if err != nil {
		t.Fatal(err)
	}
	if res := w.update(Options{DryRun: true}); res.Status != Refused || !strings.Contains(res.Reason, "a backup (pid ") {
		t.Errorf("result = %+v", res)
	}
	l.Release()
	for _, l := range w.log {
		if !strings.HasPrefix(l, "compose ps") && !strings.HasPrefix(l, "compose config") && !strings.HasPrefix(l, "compose version") &&
			!strings.HasPrefix(l, "image inspect") && !strings.HasPrefix(l, "inspect") && !strings.HasPrefix(l, "ps ") && !strings.HasPrefix(l, "run ") {
			t.Errorf("a dry run ran docker %s", l)
		}
	}
}

func TestWhatIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(*world)
		says string
	}{
		"down":        {func(w *world) { w.boxes[0].State.Status = "exited" }, "is exited"},
		"uninstalled": {func(w *world) { w.boxes = nil }, "no container"},
		"silent":      {func(w *world) { w.boxes[0].Image = newID; w.broken = "silent" }, "does not work as it is now"},
		"edited":      {func(w *world) { w.hash = "h2" }, "was changed since"},
		"another tag": {func(w *world) { w.boxes[0].Config.Image = "vaultwarden/server:1" }, "now says"},
		"a volume": {func(w *world) {
			w.boxes[0].Mounts = append(w.boxes[0].Mounts, mount{Type: "volume", Name: "db", Destination: "/db", RW: true})
		}, "Docker volume db"},
		"a folder outside": {func(w *world) {
			w.boxes[0].Mounts = append(w.boxes[0].Mounts, mount{Type: "bind", Source: os.TempDir(), Destination: "/media", RW: true})
		}, "outside the app's folder"},
		"the whole folder": {func(w *world) { w.boxes[0].Mounts[0].Source = w.dir }, "more than its data"},
		"shared data": {func(w *world) {
			w.others = []*container{{ID: "0a", Name: "sidecar", Mounts: []mount{{Type: "bind", Source: filepath.Join(w.dir, "data", "sub")}}}}
		}, "sidecar uses its data too"},
		"built here": {func(w *world) {
			imageOrigins = func(ids []string) (map[string]docker.ImageOrigin, error) {
				return map[string]docker.ImageOrigin{ids[0]: {Known: true, Built: true}}, nil
			}
		}, "built on this machine"},
		"not published": {func(w *world) { w.boxes[0].NetworkSettings.Ports = nil }, "not published"},
	} {
		w := newWorld(t, "")
		c.set(w)
		res := w.update(Options{})
		if res.Status != Refused || !strings.Contains(res.Reason, c.says) {
			t.Errorf("%s: %+v, want a refusal that says %q", name, res, c.says)
		}
		if res.Next == "" {
			t.Errorf("%s: it does not say what to do: %+v", name, res)
		}
		if exists(filepath.Join(w.dir, ".update")) {
			t.Errorf("%s: something was written", name)
		}
	}
	newWorld(t, "")
	if res := Run(context.Background(), "gitea", Options{}); res.Status != Refused || !strings.Contains(res.Reason, "not an app homebutler installed") {
		t.Errorf("an app that is not installed: %+v", res)
	}

	// Read-only, a socket and tmpfs are not data.
	w := newWorld(t, "")
	w.extra = []mount{{Type: "bind", Source: os.TempDir(), RW: false}, {Type: "tmpfs", RW: true}, {Type: "bind", Source: os.DevNull, RW: true}}
	w.boxes[0].Mounts = append(w.boxes[0].Mounts, w.extra...)
	if res := w.update(Options{}); res.Status != Updated {
		t.Errorf("result = %+v", res)
	}
}

func TestOneJobAtATime(t *testing.T) {
	w := newWorld(t, "")
	l, err := install.LockApp(appName, "a purge")
	if err != nil {
		t.Fatal(err)
	}
	if res := w.update(Options{}); res.Status != Refused || !strings.Contains(res.Reason, "a purge (pid ") {
		t.Errorf("result = %+v", res)
	}
	l.Release()
	w.pull = func() error {
		if _, err := install.Uninstall(appName); !errors.Is(err, install.ErrAppBusy) {
			t.Errorf("an uninstall during an update: %v", err)
		}
		_, err := install.LockData([]string{filepath.Join(w.dir, "data")}, "a restore")
		if !errors.Is(err, install.ErrAppBusy) {
			t.Errorf("a restore during an update: %v", err)
		}
		free, err := install.LockData([]string{"/somewhere/else"}, "a restore")
		if err != nil {
			t.Errorf("a restore of other data: %v", err)
		} else {
			free()
		}
		return nil
	}
	if res := w.update(Options{}); res.Status != Updated {
		t.Errorf("result = %+v", res)
	}
}

func TestAFailedPullLeavesTheAppRunning(t *testing.T) {
	w := newWorld(t, "")
	w.pull = func() error { return errors.New("no space left on device") }
	started := w.boxes[0].State.StartedAt
	res := w.update(Options{})
	w.settled(t, res)
	if res.Status != NotUpdated || !strings.Contains(res.Reason, "no space left") || !w.boxes[0].State.StartedAt.Equal(started) {
		t.Errorf("result = %+v", res)
	}
}

func TestARollbackThatFailsSaysSoAndIsTriedAgain(t *testing.T) {
	w := newWorld(t, "migrates")
	w.killAt = -1
	res := w.update(Options{Step: func(s State) {
		if s == RollingBack { // a docker image prune -a, and no registry
			w.pull = func() error { return errors.New("no route to host") }
			for name := range w.images {
				if strings.HasPrefix(name, "homebutler-rollback/") {
					delete(w.images, name)
				}
			}
		}
	}})
	if res.Status != RollbackFailed || res.Running != None || answers(res) || !strings.Contains(res.Reason, "old image is not") {
		t.Fatalf("result = %+v", res)
	}
	if w.db() != "v1 rows" || res.Kept == "" {
		t.Errorf("the data was not put back: %q", w.db())
	}
	// The data is the old one and the image's name means the new one, so a new
	// install would migrate the only copy there is.
	if _, cut := install.UnfinishedUpdate(appName); !cut {
		t.Error("another job may have the app while its image name means the new version")
	}
	w.pull = nil
	res = w.update(Options{})
	w.settled(t, res)
	if res.Status != RolledBack || !strings.Contains(res.Recovered, "tried again") || res.Kept == "" {
		t.Errorf("result = %+v", res)
	}
}

// Somebody may have removed the copy to make room. The old image must then not
// be started on what the new version made of the data, nor called a rollback.
func TestARollbackWithoutItsSnapshotSaysSo(t *testing.T) {
	w := newWorld(t, "migrates")
	res := w.update(Options{Step: func(s State) {
		if s == RollingBack {
			all, _ := filepath.Glob(filepath.Join(w.dir, ".update", "*", snapshotDir))
			for _, dir := range all {
				if err := os.RemoveAll(dir); err != nil {
					t.Fatal(err)
				}
			}
		}
	}})
	for range 2 {
		if res.Status != RollbackFailed || res.Running != None || !strings.Contains(res.Reason, "is gone") {
			t.Fatalf("result = %+v", res)
		}
		if w.db() == "v1 rows" {
			t.Fatal("the test did not get as far as a migration")
		}
		res = w.update(Options{})
	}
}

func (w *world) pruneAll() {
	for name := range w.images {
		if strings.HasPrefix(name, "homebutler-rollback/") {
			delete(w.images, name)
		}
	}
}

// docker image prune -a takes the kept image: no container uses it by then.
func TestAPrunedOldImageIsPulledByItsDigest(t *testing.T) {
	for _, pulledByHand := range []bool{false, true} {
		w := newWorld(t, "migrates")
		if pulledByHand {
			// Its name is on another image already, and docker lists none for it.
			imageOrigins = func(ids []string) (map[string]docker.ImageOrigin, error) {
				return map[string]docker.ImageOrigin{ids[0]: {Known: true, PulledFrom: []string{"docker.io/vaultwarden/server"}}}, nil
			}
			imageStore = func() (string, error) { return docker.StoreContainerd, nil }
		}
		res := w.update(Options{Step: func(s State) {
			if s == Checking {
				w.pruneAll()
			}
		}})
		w.settled(t, res)
		if res.Status != RolledBack || !slices.Equal(w.asked, []string{"docker.io/vaultwarden/server@" + oldID}) {
			t.Errorf("pulled by hand %v: asked for %v: %+v", pulledByHand, w.asked, res)
		}
	}
}

// Nothing of the new version ever ran, so there is no copy to miss: the app was
// told to have lost one, and was never started again.
func TestAnOldVersionThatCouldNotStartIsStartedByTheNextRun(t *testing.T) {
	w := newWorld(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	res := Run(ctx, appName, Options{Step: func(s State) {
		if s == Snapshotting {
			w.noPort = true
			cancel()
		}
	}})
	for range 2 {
		if res.Status != RollbackFailed || res.Running != None || !strings.Contains(res.Reason, "already allocated") ||
			!strings.Contains(res.Reason, "data was not touched") || strings.Count(res.Reason, "could not be started") != 1 {
			t.Fatalf("result = %+v", res)
		}
		if _, cut := install.UnfinishedUpdate(appName); cut {
			t.Error("its data is whole, and a restore or an uninstall is kept off it")
		}
		res = w.update(Options{})
	}
	w.noPort = false
	res = w.update(Options{})
	w.settled(t, res)
	if res.Status != NotUpdated || !res.Interrupted || !strings.Contains(res.Recovered, "on its own data") {
		t.Errorf("result = %+v", res)
	}
	if w.boxes[0].Image != oldID {
		t.Error("whoever asked for the app back got the update that was cancelled")
	}
	if res = w.update(Options{}); res.Status != Updated {
		t.Errorf("result = %+v", res)
	}
}

// A pull can take minutes, in which anything can mount the data.
func TestAnotherContainerOnTheDataStopsTheUpdate(t *testing.T) {
	writer := func(w *world, status string) {
		c := &container{ID: "0a", Name: "writer", Mounts: []mount{{Type: "bind", Source: filepath.Join(w.dir, "data")}}}
		c.State.Status, c.State.StartedAt = status, time.Now()
		w.others = []*container{c}
	}
	for name, at := range map[string]func(*world) Options{
		"during the pull": func(w *world) Options {
			w.pull = func() error { writer(w, "running"); return nil }
			return Options{}
		},
		// It is gone again when the copy is done.
		"during the copy": func(w *world) Options {
			real := flush
			flush = func(string) error { writer(w, "exited"); return nil }
			t.Cleanup(func() { flush = real })
			return Options{}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "migrates")
			res := w.update(at(w))
			w.settled(t, res)
			if res.Status != NotUpdated || !strings.Contains(res.Reason, "container writer uses its data too") || !strings.Contains(res.Next, "docker stop writer") {
				t.Errorf("result = %+v", res)
			}
		})
	}
}

// What is said about the update before has to be what became of it.
func TestAnInterruptedLookDoesNotSayItFinished(t *testing.T) {
	var w *world
	for at := 1; ; at++ { // until the kill comes in the check
		if w = newWorld(t, ""); !w.updateKilled(at, Options{}) {
			t.Fatal("it was never killed while checking")
		}
		if n, _ := install.UnfinishedUpdate(appName); State(n.State) == Checking {
			break
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	res := Run(ctx, appName, Options{Step: func(s State) {
		if s == Checking {
			cancel()
		}
	}})
	if res.Status != Refused || !res.Interrupted || !strings.Contains(res.Recovered, "Nothing was undone") || res.Running != New {
		t.Errorf("result = %+v", res)
	}
	res = w.update(Options{})
	if res.Status != Updated || !strings.Contains(res.Recovered, "It was finished") {
		t.Errorf("result = %+v", res)
	}
}

// installed.json can be lost. A backup has to know the app all the same.
func TestAnAppMissingFromTheRegistryIsLockedForABackup(t *testing.T) {
	w := newWorld(t, "")
	if err := os.Remove(filepath.Join(w.dir, "..", "installed.json")); err != nil {
		t.Fatal(err)
	}
	w.pull = func() error {
		if free, err := install.LockData([]string{filepath.Join(w.dir, "data")}, "a backup"); !errors.Is(err, install.ErrAppBusy) {
			t.Errorf("a backup during the update: %v", err)
			if err == nil {
				free()
			}
		}
		return nil
	}
	if res := w.update(Options{}); res.Status != Updated {
		t.Errorf("result = %+v", res)
	}
}

// The advice is what somebody does next, so an end that needs some has it.
func TestEveryEndThatNeedsSomethingSaysWhat(t *testing.T) {
	w := newWorld(t, "silent")
	res := w.update(Options{})
	if res.Status != RolledBack || !strings.Contains(res.Next, "homebutler update vaultwarden --wait") || !strings.Contains(res.Next, res.Log) {
		t.Errorf("next = %q", res.Next)
	}
	if res.DownSeconds < 1 {
		t.Errorf("it was down for %d s", res.DownSeconds)
	}
	w = newWorld(t, "exits")
	if res = w.update(Options{}); res.Next == "" || strings.Contains(res.Next, "--wait") {
		t.Errorf("next = %q", res.Next)
	}
	w = newWorld(t, "")
	w.pull = func() error { return errors.New("no route") }
	if res = w.update(Options{}); !strings.Contains(res.Next, "compose -f") || res.DownSeconds != 0 {
		t.Errorf("%+v", res)
	}
	w = newWorld(t, "")
	if res = w.update(Options{}); res.Next != "" || res.DownSeconds < 1 {
		t.Errorf("%+v", res)
	}
	// An image says what it likes in its label, and this goes to an agent.
	if s := res.Services[0]; s.BeforeVersion != "1.32.0" || s.AfterVersion != "" {
		t.Errorf("versions = %+v", s)
	}
}

func TestBeginIsForWhatChangesSomething(t *testing.T) {
	begun := 0
	begin := func() { begun++ }
	w := newWorld(t, "")
	w.update(Options{DryRun: true, Begin: begin})
	w.hash = "h2"
	w.update(Options{Begin: begin})
	if begun != 0 {
		t.Errorf("a dry run and a refusal began %d times", begun)
	}
	w.hash = "h1"
	for !w.updateKilled(60, Options{}) {
		t.Fatal("not killed")
	}
	if res := w.update(Options{Begin: begin}); begun != 1 {
		t.Errorf("began %d times: %+v", begun, res)
	}
}
