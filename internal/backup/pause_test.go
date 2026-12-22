package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
)

// stillTest backs up volumes of containers that a fake docker has.
type stillTest struct {
	*fakeDocker
	t   *testing.T
	job *job
	// during is what was paused while each volume was copied, by its name, and
	// copying is asked in the middle of it.
	during  map[string]string
	copying func(volume string) error
}

func newStillTest(t *testing.T, containers ...*fakeContainer) *stillTest {
	t.Helper()
	for i, c := range containers {
		if c.started == "" {
			c.started = time.Date(2026, 12, 1, 0, 0, i, 0, time.UTC).Format(time.RFC3339Nano)
		}
	}
	s := &stillTest{fakeDocker: useDocker(t, containers...), t: t, during: map[string]string{}}
	s.job = newJob(context.Background(), "backup", t.TempDir())
	s.on["run"] = func(args []string) error {
		var name string
		for _, a := range args {
			if v, ok := strings.CutSuffix(a, ":/source:ro"); ok {
				name = v
			}
		}
		s.during[name] = s.paused()
		if s.copying != nil {
			return s.copying(name)
		}
		return nil
	}
	return s
}

func (s *stillTest) paused() string {
	var names []string
	for _, c := range s.containers {
		if c.status == "paused" {
			names = append(names, c.name)
		}
	}
	return strings.Join(names, " ")
}

// copy copies the volumes of all containers that have a project label.
func (s *stillTest) copy() (*stillCopy, error) {
	s.t.Helper()
	var list []container
	for _, c := range s.containers {
		project := c.labels["project"]
		if project == "" {
			continue
		}
		one := container{ServiceInfo: ServiceInfo{Name: c.name, Container: c.id}, project: project, running: true}
		for _, m := range c.mounts {
			if m["Type"] == "volume" {
				one.Mounts = append(one.Mounts, volume(m["Name"].(string), "/data"))
			}
		}
		list = append(list, one)
	}
	return s.job.copyStill(copyOrder(list, planCopies(list)), s.t.TempDir())
}

// wantAllRunning fails when something is still paused, or said to be.
func (s *stillTest) wantAllRunning() {
	s.t.Helper()
	if got := s.paused(); got != "" {
		s.t.Errorf("still paused: %s", got)
	}
	if left := deliberate.Pauses(); len(left) != 0 {
		s.t.Errorf("still noted as paused: %+v", left)
	}
}

func app(project, name string, volumes ...string) *fakeContainer {
	c := &fakeContainer{id: "id-" + name, name: name, status: "running", labels: map[string]string{"project": project}}
	for _, v := range volumes {
		c.mounts = append(c.mounts, volumeOf(v))
	}
	return c
}

func readOnly(c *fakeContainer) *fakeContainer {
	for _, m := range c.mounts {
		m["RW"] = false
	}
	return c
}

func namesOf(paused []PausedContainer) string {
	var names []string
	for _, p := range paused {
		names = append(names, p.Container)
	}
	slices.Sort(names)
	return strings.Join(names, " ")
}

func TestAProjectStandsStillUntilTheLastOfItsDataIsCopied(t *testing.T) {
	s := newStillTest(t,
		app("shop", "web", "uploads"), app("shop", "db", "tables"), readOnly(app("shop", "proxy", "uploads", "static")), app("shop", "cache"),
		app("wiki", "wiki", "pages"))
	c, err := s.copy()
	if err != nil {
		t.Fatal(err)
	}
	// The database's rows and the files they name have to be of one moment, so
	// both wait for both. What only reads, and another project, does not.
	want := map[string]string{"uploads": "web db", "tables": "web db", "static": "", "pages": "wiki"}
	if fmt.Sprint(s.during) != fmt.Sprint(want) {
		t.Errorf("paused during each copy: %v, want %v", s.during, want)
	}
	if got := namesOf(c.paused); got != "db web wiki" || len(c.warnings) != 0 {
		t.Errorf("reported %q paused, warnings %q", got, c.warnings)
	}
	if left := s.called("pause id-cache"); len(left) != 0 {
		t.Error("paused a container that keeps no data")
	}
	s.wantAllRunning()
}

func TestDataTwoProjectsShareIsCopiedWithBothStill(t *testing.T) {
	outside := &fakeContainer{id: "id-sync", name: "sync", status: "running", mounts: []map[string]any{volumeOf("media")}}
	s := newStillTest(t, app("shop", "web", "own"), app("films", "films", "media", "library"), app("shop", "import", "media"), outside)
	if _, err := s.copy(); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"own", "media", "library"} {
		if s.during[v] != "web films import sync" {
			t.Errorf("%s was copied with %q paused, want all four that write to what belongs together", v, s.during[v])
		}
	}
	s.wantAllRunning()
}

func TestAFailedCopyResumesTheContainers(t *testing.T) {
	s := newStillTest(t, app("shop", "db", "tables"))
	s.copying = func(string) error { return errors.New("no space left on device") }
	if c, err := s.copy(); err == nil || namesOf(c.paused) != "db" {
		t.Errorf("err %v, paused %v", err, c.paused)
	}
	s.wantAllRunning()
}

func TestAPanicResumesTheContainers(t *testing.T) {
	s := newStillTest(t, app("shop", "db", "tables"))
	s.copying = func(string) error { panic("a bug") }
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed")
			}
		}()
		_, _ = s.copy()
	}()
	s.wantAllRunning()
}

// A read that hangs in the kernel does not end when it is told to, so the
// containers do not wait for that.
func TestCancellingResumesTheContainersWhileTheCopyStillHangs(t *testing.T) {
	s := newStillTest(t, app("shop", "db", "tables"))
	real, hanging, end := execDocker, make(chan struct{}), make(chan struct{})
	execDocker = func(ctx context.Context, in io.Reader, args ...string) (string, error) {
		if args[0] == "run" {
			close(hanging)
			<-end
			return "", ctx.Err()
		}
		return real(ctx, in, args...)
	}
	over := make(chan error)
	go func() { _, err := s.copy(); over <- err }()
	<-hanging
	s.job.cancel(ErrInterrupted)
	for i := 0; ; i++ {
		s.mu.Lock()
		status := s.find("id-db").status
		s.mu.Unlock()
		if status == "running" {
			break
		}
		if i > 500 {
			t.Fatal("still paused after the backup was cancelled")
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(end)
	if err := <-over; err == nil {
		t.Error("a cancelled copy reported success")
	}
	s.wantAllRunning()
}

func TestACopyThatMakesNoProgressIsGivenUp(t *testing.T) {
	saved := stall
	stall = 200 * time.Millisecond
	t.Cleanup(func() { stall = saved })
	s := newStillTest(t, app("shop", "db", "tables"))
	real := execDocker
	execDocker = func(ctx context.Context, in io.Reader, args ...string) (string, error) {
		if args[0] == "run" {
			<-ctx.Done()
			return "", ctx.Err()
		}
		return real(ctx, in, args...)
	}
	_, err := s.copy()
	if err == nil || !strings.Contains(err.Error(), "made no progress") || !strings.Contains(err.Error(), "resumed") {
		t.Errorf("err = %v, want one that says the copy was stuck and the containers go on", err)
	}
	s.wantAllRunning()
}

func TestAContainerSomebodyElsePausedStaysPaused(t *testing.T) {
	theirs := app("shop", "db", "tables")
	theirs.status = "paused"
	s := newStillTest(t, app("shop", "web", "uploads"), theirs)
	c, err := s.copy()
	if err != nil {
		t.Fatal(err)
	}
	if theirs.status != "paused" || len(s.called("unpause id-db")) != 0 {
		t.Error("resumed a container that somebody else had paused")
	}
	if namesOf(c.paused) != "web" || len(c.warnings) != 0 {
		t.Errorf("reported %v paused, warnings %q", c.paused, c.warnings)
	}

	// Its owner resumes it in the middle of the copy, which may tear a file.
	s.copying = func(v string) error { theirs.status = "running"; return nil }
	if c, err = s.copy(); err != nil || len(c.warnings) != 1 || !strings.Contains(c.warnings[0], "db") {
		t.Errorf("err %v, warnings %q, want one that names db", err, c.warnings)
	}
}

func TestAContainerThatCannotBePausedIsCopiedLiveAndNamed(t *testing.T) {
	s := newStillTest(t, app("shop", "web", "uploads"), app("shop", "db", "tables"))
	s.on["pause"] = func(args []string) error {
		if args[1] == "id-db" {
			return errors.New("exit status 1: Error response from daemon: cannot pause container id-db: cgroup v1 does not support it when rootless")
		}
		return nil
	}
	c, err := s.copy()
	if err != nil {
		t.Fatal(err)
	}
	if s.during["tables"] != "web" || namesOf(c.paused) != "web" {
		t.Errorf("copied with %q paused and reported %v", s.during["tables"], c.paused)
	}
	if len(c.warnings) != 1 || !strings.HasPrefix(c.warnings[0], "db could not be paused (") || !strings.Contains(c.warnings[0], "cgroup v1") {
		t.Errorf("warnings %q, want one that names db and the reason", c.warnings)
	}
	s.wantAllRunning()
}

func TestSomethingElseResumingAContainerIsSaid(t *testing.T) {
	s := newStillTest(t, app("shop", "db", "tables"))
	s.copying = func(string) error { s.find("id-db").status = "running"; return nil }
	c, err := s.copy()
	if err != nil || len(c.warnings) != 1 || !strings.Contains(c.warnings[0], "something else resumed, stopped or restarted db") {
		t.Errorf("err %v, warnings %q", err, c.warnings)
	}

	s = newStillTest(t, app("shop", "db", "tables"))
	s.copying = func(string) error { s.containers = append(s.containers, app("", "cron", "tables")); return nil }
	c, err = s.copy()
	if err != nil || len(c.warnings) != 1 || !strings.Contains(c.warnings[0], "cron was started while") {
		t.Errorf("err %v, warnings %q, want one that names the container that started", err, c.warnings)
	}
}

func TestAContainerThatCannotBeResumedIsNamedWithTheCommand(t *testing.T) {
	impatient(t)
	s := newStillTest(t, app("shop", "db", "tables"))
	s.on["unpause"] = func([]string) error { return errors.New("exit status 1: Error response from daemon: freezer busy") }
	c, err := s.copy()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.stuck) != 1 || !strings.Contains(c.stuck[0], "docker unpause db") || len(s.called("unpause")) < 2 {
		t.Errorf("stuck %q after %d tries", c.stuck, len(s.called("unpause")))
	}
	// The next command that looks tries again.
	if left := deliberate.Pauses(); len(left) != 1 || left[0].Going {
		t.Fatalf("notes %+v, want one that nobody ends", left)
	}
	delete(s.on, "unpause")
	if said := ResumeCutOff(); len(said) != 1 || !strings.Contains(said[0], "db had been left paused") {
		t.Errorf("said %q", said)
	}
	s.wantAllRunning()
}

// impatient makes a backup give up on resuming a container soon.
func impatient(t *testing.T) {
	patience, pause := resumePatience, resumePause
	resumePatience, resumePause = 50*time.Millisecond, time.Millisecond
	t.Cleanup(func() { resumePatience, resumePause = patience, pause })
}

func TestADockerThatIsRestartedIsWaitedFor(t *testing.T) {
	pause := resumePause
	resumePause = time.Millisecond
	t.Cleanup(func() { resumePause = pause })
	if resumePatience < 2*time.Minute {
		t.Errorf("gives up after %s, and Docker can be away for longer", resumePatience)
	}
	s := newStillTest(t, app("shop", "db", "tables"))
	s.on["unpause"] = func([]string) error {
		if len(s.calls) < 100 {
			return errors.New("exit status 1: Cannot connect to the Docker daemon at unix:///var/run/docker.sock")
		}
		return nil
	}
	if c, err := s.copy(); err != nil || len(c.stuck) != 0 || namesOf(c.paused) != "db" {
		t.Errorf("err %v, stuck %q, paused %v", err, c.stuck, c.paused)
	}
	s.wantAllRunning()
}

func TestAPauseDockerDidNotConfirmIsSaid(t *testing.T) {
	for _, landed := range []bool{false, true} {
		s := newStillTest(t, app("shop", "db", "tables"))
		s.on["pause"] = func([]string) error {
			if landed {
				s.find("id-db").status = "paused"
			}
			return context.DeadlineExceeded
		}
		s.on["inspect"] = func(args []string) error {
			if args[1] == "--format" {
				return context.DeadlineExceeded
			}
			return nil
		}
		c, err := s.copy()
		if err != nil || len(c.warnings) != 1 || !strings.Contains(c.warnings[0], "did not say whether it paused db") {
			t.Errorf("landed %v: err %v, warnings %q, want one that names db", landed, err, c.warnings)
		}
		s.wantAllRunning()
	}
}

// Its owner paused it between the look at it and the backup's own pause.
func TestTheResumerSparesWhatSomebodyElsePaused(t *testing.T) {
	saved := startResumer
	t.Cleanup(func() { startResumer = saved })
	var spared []string
	startResumer = func([]string) (func(string), func()) {
		return func(id string) { spared = append(spared, id) }, func() {}
	}
	s := newStillTest(t, app("shop", "web", "uploads"), app("shop", "db", "tables"))
	s.on["pause"] = func(args []string) error {
		if args[1] == "id-db" {
			s.find("id-db").status = "paused"
			return errors.New("exit status 1: Error response from daemon: Container id-db is already paused")
		}
		return nil
	}
	c, err := s.copy()
	if err != nil || len(c.warnings) != 1 || s.paused() != "db" {
		t.Errorf("err %v, warnings %q, left paused %q", err, c.warnings, s.paused())
	}
	if !slices.Equal(spared, []string{"id-db"}) {
		t.Errorf("told to spare %q, want id-db", spared)
	}
}

// Two backups into two folders can want the same container.
func TestABackupLeavesThePauseOfAnotherAlone(t *testing.T) {
	s := newStillTest(t, app("shop", "web", "uploads"), app("shop", "db", "tables"))
	run, _ := time.Parse(time.RFC3339Nano, s.find("id-db").started)
	if _, free := deliberate.HoldPaused("db", "backup", run); !free {
		t.Fatal("not free")
	}
	c, err := s.copy()
	if err != nil || len(c.warnings) != 1 || !strings.Contains(c.warnings[0], "db could not be paused (another homebutler command") {
		t.Errorf("err %v, warnings %q", err, c.warnings)
	}
	if len(s.called("pause id-db"))+len(s.called("unpause id-db")) != 0 {
		t.Error("paused or resumed what the other one has")
	}
	if left := deliberate.Pauses(); len(left) != 1 || left[0].Container != "db" || !left[0].Going {
		t.Errorf("notes %+v, want the other one's about db", left)
	}
}

func TestAContainerHomebutlerDependsOnIsNotPaused(t *testing.T) {
	proxy := app("shop", "docker-proxy", "logs")
	proxy.alias = "socket-proxy"
	t.Setenv("DOCKER_HOST", "tcp://socket-proxy:2375")
	s := newStillTest(t, proxy, app("shop", "db", "tables"))
	c, err := s.copy()
	if err != nil {
		t.Fatal(err)
	}
	if s.during["logs"] != "db" || len(c.warnings) != 1 || !strings.Contains(c.warnings[0], "docker-proxy could not be paused (homebutler reaches Docker through it)") {
		t.Errorf("paused %q, warnings %q", s.during["logs"], c.warnings)
	}

	// Published on this host, it is known by its port.
	proxy.alias, proxy.published = "", "12375"
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:12375")
	if c, err = s.copy(); err != nil || s.during["logs"] != "db" || len(c.warnings) != 1 {
		t.Errorf("err %v, paused %q, warnings %q", err, s.during["logs"], c.warnings)
	}
}

func TestHomebutlerInAContainerDoesNotPauseItself(t *testing.T) {
	saved := selfContainer
	selfContainer = func() string { return "id-butler" }
	t.Cleanup(func() { selfContainer = saved })
	vpn := app("tools", "vpn", "keys")
	butler := app("tools", "butler", "settings")
	butler.network = "container:id-vpn"
	s := newStillTest(t, butler, vpn, app("tools", "notes", "notes"))
	c, err := s.copy()
	if err != nil {
		t.Fatal(err)
	}
	if s.during["settings"] != "notes" || len(c.warnings) != 2 {
		t.Errorf("paused %q, warnings %q, want butler and vpn to run on and to be named", s.during["settings"], c.warnings)
	}
}

func TestWithoutAnAnswerFromDockerTheCopyIsLiveAndSaysSo(t *testing.T) {
	s := newStillTest(t, app("shop", "db", "tables"))
	s.on["ps"] = func([]string) error { return errors.New("exit status 1: forbidden") }
	c, err := s.copy()
	if err != nil || len(c.warnings) != 1 || !strings.Contains(c.warnings[0], "nothing was paused") {
		t.Errorf("err %v, warnings %q", err, c.warnings)
	}
	if _, copied := s.during["tables"]; !copied {
		t.Error("the volume was not copied")
	}
}

func TestANoteOfAKilledBackupResumesOnlyWhatItPaused(t *testing.T) {
	run := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		status, started, events, said, after string
	}{
		"left paused":        {"paused", "", "pause\n", "was resumed", "paused->running"},
		"about to pause it":  {"paused", "", "pause\n", "left it alone", "paused"},
		"resumed by hand":    {"running", "", "pause\nunpause\n", "", "running"},
		"paused again since": {"paused", "", "pause\nunpause\npause\n", "left it alone", "paused"},
		"another run":        {"paused", "2026-12-02T00:00:00Z", "", "", "paused"},
	} {
		t.Run(name, func(t *testing.T) {
			c := &fakeContainer{id: "id-db", name: "db", status: tc.status, started: tc.started}
			if c.started == "" {
				c.started = run.Format(time.RFC3339Nano)
			}
			d := useDocker(t, c)
			d.says = func(args []string) string {
				if args[0] == "events" {
					return tc.events
				}
				return ""
			}
			deliberate.HoldPaused("db", "backup", run)
			if name != "about to pause it" {
				deliberate.ConfirmPaused("db")
			}
			if said := ResumeCutOff(); len(said) != 0 {
				t.Fatalf("acted on the pause of a backup that is running: %q", said)
			}
			deliberate.GiveUp("db")
			said := strings.Join(ResumeCutOff(), "\n")
			if (tc.said == "") != (said == "") || !strings.Contains(said, tc.said) {
				t.Errorf("said %q, want %q", said, tc.said)
			}
			if want := tc.after[strings.LastIndex(tc.after, ">")+1:]; c.status != want {
				t.Errorf("is %s, want %s", c.status, want)
			}
		})
	}
}

func TestSystemFilesAreNobodysData(t *testing.T) {
	for p, want := range map[string]bool{"/etc/localtime": true, "/usr/share/zoneinfo/UTC": true, "/etc/nginx": false, "/usrdata": false, "/srv/app": false} {
		if systemFile(p) != want {
			t.Errorf("systemFile(%s) = %v", p, !want)
		}
	}
}

func TestABackupThatCannotFitFailsBeforeItPausesAnything(t *testing.T) {
	vols := composeDocker(t, nil, composeContainer{project: "app", service: "web", running: true, mounts: []Mount{volume("data", "/data")}})
	writeFile(t, filepath.Join(vols, "data", "f"), "hello")
	root, dir := filepath.Dir(vols), t.TempDir()
	res, err := Run(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	pauses, err := os.ReadFile(filepath.Join(root, "pauses"))
	if err != nil || !strings.HasPrefix(string(pauses), "pause c0 \nunpause c0 ") {
		t.Fatalf("pauses %q, %v", pauses, err)
	}
	if len(res.Paused) != 1 || res.Paused[0].Container != "app-web" {
		t.Errorf("reported %v paused", res.Paused)
	}

	// df says there is nothing left.
	writeFile(t, filepath.Join(root, "df"), "#!/bin/sh\necho 'Filesystem 1024-blocks Used Available Capacity Mounted on'\necho '/dev/a b 100 100 0 100% /'\n")
	if err := os.Chmod(filepath.Join(root, "df"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "pauses")); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(dir, Options{}); err == nil || !strings.Contains(err.Error(), "free") {
		t.Errorf("err = %v, want one about the disk", err)
	}
	if _, err := os.Stat(filepath.Join(root, "pauses")); err == nil {
		t.Error("an app was paused for a backup that could not fit")
	}
	if res, err := Run(dir, Options{NoPause: true}); err != nil || len(res.Paused) != 0 {
		t.Errorf("--no-pause: %v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(root, "pauses")); err == nil {
		t.Error("--no-pause paused")
	}
}

// oneAppInDocker is composeDocker with one app, and unpause, a line of sh, to do
// first when it is resumed.
func oneAppInDocker(t *testing.T, unpause string) (root string) {
	t.Helper()
	vols := composeDocker(t, nil, composeContainer{project: "app", service: "web", running: true, mounts: []Mount{volume("data", "/data")}})
	writeFile(t, filepath.Join(vols, "data", "f"), "hello")
	root = filepath.Dir(vols)
	script, err := os.ReadFile(filepath.Join(root, "docker"))
	if err != nil {
		t.Fatal(err)
	}
	const first = "case \"$1 $2\" in\n"
	text := strings.Replace(string(script), first, "root='"+root+"'\nif [ \"$1\" = unpause ]; then "+unpause+"; fi\n"+first, 1)
	if err := os.WriteFile(filepath.Join(root, "docker"), []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestABackupThatLeavesAContainerPausedFails(t *testing.T) {
	impatient(t)
	root := oneAppInDocker(t, "echo 'freezer busy' >&2; exit 1")
	res, err := Run(t.TempDir(), Options{})
	if res == nil || err == nil || !strings.Contains(err.Error(), "backup written to "+res.Archive) || !strings.Contains(err.Error(), "docker unpause app-web") {
		t.Fatalf("%+v, %v", res, err)
	}
	if err := os.WriteFile(filepath.Join(root, "hang"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	deliberate.Release("app-web")
	saved := stall
	stall = 200 * time.Millisecond
	t.Cleanup(func() { stall = saved })
	if res, err = Run(t.TempDir(), Options{}); res != nil || err == nil || !strings.Contains(err.Error(), "docker unpause app-web") {
		t.Errorf("without an archive: %+v, %v", res, err)
	}
	deliberate.Release("app-web")
}

func TestABackupSaysWhatItDidAboutAnEarlierOnesPause(t *testing.T) {
	const said = "container app-web had been left paused since"
	root := oneAppInDocker(t, ":")
	docker := filepath.Join(root, "docker")
	script, err := os.ReadFile(docker)
	if err != nil {
		t.Fatal(err)
	}
	// It is paused until it is resumed once.
	text := strings.Replace(string(script), "case \"$1 $2\" in\n", `case "$1 $2 $4" in
"inspect --type --format") echo 'c0|paused|2026-12-01T00:00:00Z'; exit ;;
"events --since "*) echo pause; exit ;;
esac
case "$1 $2" in
`, 1)
	if err := os.WriteFile(docker, []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
	cutOff := func() {
		deliberate.HoldPaused("app-web", "backup", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
		deliberate.ConfirmPaused("app-web")
		deliberate.GiveUp("app-web")
	}
	cutOff()
	res, err := Run(t.TempDir(), Options{})
	if err != nil || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], said) {
		t.Fatalf("%+v, %v", res, err)
	}
	cutOff()
	if _, err := Run(t.TempDir(), Options{Service: "nosuch"}); err == nil || !strings.Contains(err.Error(), `"nosuch" not found`) || !strings.Contains(err.Error(), said) {
		t.Errorf("err = %v, want both that it failed and what it did", err)
	}
}
