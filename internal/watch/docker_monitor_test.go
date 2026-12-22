package watch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
)

func TestDockerEvent_ContainerName(t *testing.T) {
	ev := dockerEvent{
		Status: "die",
		ID:     "abc123",
		Actor: dockerEventActor{
			Attributes: map[string]string{"name": "my-nginx"},
		},
		Time: 1700000000,
	}
	if got := ev.containerName(); got != "my-nginx" {
		t.Errorf("expected my-nginx, got %s", got)
	}
}

func TestDockerEvent_ContainerName_Fallback(t *testing.T) {
	ev := dockerEvent{
		Status: "die",
		ID:     "abc123",
		Actor:  dockerEventActor{},
		Time:   1700000000,
	}
	if got := ev.containerName(); got != "abc123" {
		t.Errorf("expected abc123 (fallback to ID), got %s", got)
	}
}

func TestDockerEvent_ContainerName_NilAttributes(t *testing.T) {
	ev := dockerEvent{
		Status: "die",
		ID:     "abc123",
		Actor:  dockerEventActor{Attributes: nil},
	}
	if got := ev.containerName(); got != "abc123" {
		t.Errorf("expected abc123 (nil attributes), got %s", got)
	}
}

func TestDockerEvent_ParseJSON(t *testing.T) {
	raw := `{"status":"die","id":"deadbeef","Actor":{"Attributes":{"name":"redis"}},"time":1700000000}`
	var ev dockerEvent
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if ev.Status != "die" {
		t.Errorf("expected die, got %s", ev.Status)
	}
	if ev.containerName() != "redis" {
		t.Errorf("expected redis, got %s", ev.containerName())
	}
}

func TestCaptureLogsWithRunner_Success(t *testing.T) {
	runner := func(name string, args ...string) (string, error) {
		return "line1\nline2\nline3", nil
	}
	out := captureLogsWithRunner(runner, "docker", "nginx", "100")
	if out != "line1\nline2\nline3" {
		t.Errorf("unexpected output: %s", out)
	}
}

func TestCaptureLogsWithRunner_Error(t *testing.T) {
	runner := func(name string, args ...string) (string, error) {
		return "", fmt.Errorf("container not found")
	}
	out := captureLogsWithRunner(runner, "docker", "nginx", "100")
	if out == "" {
		t.Error("expected non-empty error message")
	}
}

// fakeEventStream creates an EventStreamer that writes the given lines then closes.
// watchNginx runs watchOnce on nginx until ctx ends, and makes the test wait
// for it to return before its cleanups run: a monitor still reading
// deliberate.Dir as a cleanup puts the old one back is a race.
func watchNginx(t *testing.T, ctx context.Context, dm *DockerMonitor, incCh chan Incident) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = dm.watchOnce(ctx, []Target{{Container: "nginx", Kind: "docker"}}, incCh)
	}()
	t.Cleanup(func() { <-done })
}

func fakeEventStream(lines ...string) EventStreamer {
	return func(ctx context.Context) (io.ReadCloser, func(), error) {
		data := strings.Join(lines, "\n") + "\n"
		r := io.NopCloser(bytes.NewReader([]byte(data)))
		return r, func() {}, nil
	}
}

func TestDockerMonitor_Watch_EmptyTargets(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	dm := &DockerMonitor{}
	incCh := make(chan Incident, 10)
	err := dm.Watch(ctx, nil, incCh)
	if err != context.DeadlineExceeded {
		t.Errorf("expected DeadlineExceeded, got %v", err)
	}
}

func TestDockerMonitor_Watch_EmptyTargetsSlice(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	dm := &DockerMonitor{}
	incCh := make(chan Incident, 10)
	err := dm.Watch(ctx, []Target{}, incCh)
	if err != context.DeadlineExceeded {
		t.Errorf("expected DeadlineExceeded, got %v", err)
	}
}

func TestDockerMonitor_Watch_MalformedJSON(t *testing.T) {
	// Malformed JSON lines should be skipped, not cause a crash
	runner := func(name string, args ...string) (string, error) {
		return "fake logs", nil
	}

	dm := &DockerMonitor{
		Run:          runner,
		PostLogDelay: 1 * time.Millisecond,
		Events: fakeEventStream(
			"this is not json",
			`{"broken`,
			`{"status":"die","id":"abc","Actor":{"Attributes":{"name":"nginx"}},"time":1700000000}`,
		),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	incCh := make(chan Incident, 10)
	targets := []Target{{Container: "nginx", Kind: "docker"}}

	go func() {
		_ = dm.watchOnce(ctx, targets, incCh)
	}()

	select {
	case inc := <-incCh:
		if inc.Container != "nginx" {
			t.Errorf("expected nginx, got %s", inc.Container)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for incident after malformed JSON")
	}
}

func TestDockerMonitor_Watch_UnwatchedContainer(t *testing.T) {
	// Events for unwatched containers should be ignored
	runner := func(name string, args ...string) (string, error) {
		return "logs", nil
	}

	dm := &DockerMonitor{
		Run:          runner,
		PostLogDelay: 1 * time.Millisecond,
		Events: fakeEventStream(
			`{"status":"die","id":"unk","Actor":{"Attributes":{"name":"unknown-container"}},"time":1700000000}`,
			`{"status":"die","id":"ng","Actor":{"Attributes":{"name":"nginx"}},"time":1700000001}`,
		),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	incCh := make(chan Incident, 10)
	targets := []Target{{Container: "nginx", Kind: "docker"}}

	go func() {
		_ = dm.watchOnce(ctx, targets, incCh)
	}()

	select {
	case inc := <-incCh:
		// Should only get nginx, not unknown-container
		if inc.Container != "nginx" {
			t.Errorf("expected nginx, got %s", inc.Container)
		}
	case <-ctx.Done():
		t.Fatal("timed out")
	}
}

func TestDockerMonitor_Watch_ContextCancel(t *testing.T) {
	// A blocking stream that never sends events; cancel the context
	dm := &DockerMonitor{
		Run: func(name string, args ...string) (string, error) {
			return "", nil
		},
		Events: func(ctx context.Context) (io.ReadCloser, func(), error) {
			// A reader that blocks until context is done
			pr, pw := io.Pipe()
			go func() {
				<-ctx.Done()
				pw.Close()
			}()
			return pr, func() {}, nil
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	incCh := make(chan Incident, 10)
	targets := []Target{{Container: "nginx", Kind: "docker"}}

	done := make(chan error, 1)
	go func() {
		done <- dm.watchOnce(ctx, targets, incCh)
	}()

	cancel()

	select {
	case err := <-done:
		if err != context.Canceled {
			t.Errorf("expected context.Canceled, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Watch did not return after context cancel")
	}
}

// lateDone gives the stream time to end before select looks at both.
type lateDone struct{ context.Context }

func (c lateDone) Done() <-chan struct{} {
	time.Sleep(time.Millisecond)
	return c.Context.Done()
}

// Cancelling ends the stream as well, so both are ready at once. Repeated,
// because which one select sees is chance.
func TestAStreamEndedByCancellingIsNotAnError(t *testing.T) {
	dm := &DockerMonitor{
		Run: func(string, ...string) (string, error) { return "", nil },
		Events: func(context.Context) (io.ReadCloser, func(), error) {
			return io.NopCloser(strings.NewReader("")), func() {}, nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for range 50 {
		if err := dm.watchOnce(lateDone{ctx}, []Target{{Container: "nginx", Kind: "docker"}}, make(chan Incident, 1)); err != context.Canceled {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	}
}

func TestDockerMonitor_Watch_EventStreamerError(t *testing.T) {
	dm := &DockerMonitor{
		Events: func(ctx context.Context) (io.ReadCloser, func(), error) {
			return nil, nil, fmt.Errorf("docker not available")
		},
	}

	ctx := context.Background()
	incCh := make(chan Incident, 10)
	targets := []Target{{Container: "nginx", Kind: "docker"}}

	err := dm.watchOnce(ctx, targets, incCh)
	if err == nil {
		t.Fatal("expected error from event streamer")
	}
	if !strings.Contains(err.Error(), "docker not available") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestDockerMonitor_Watch_CommandRunnerError(t *testing.T) {
	// Even when log capture fails, an incident should still be sent
	runner := func(name string, args ...string) (string, error) {
		return "", fmt.Errorf("docker daemon not running")
	}

	dm := &DockerMonitor{
		Run:          runner,
		PostLogDelay: 1 * time.Millisecond,
		Events: fakeEventStream(
			`{"status":"die","id":"abc","Actor":{"Attributes":{"name":"nginx"}},"time":1700000000}`,
		),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	incCh := make(chan Incident, 10)
	targets := []Target{{Container: "nginx", Kind: "docker"}}

	go func() {
		_ = dm.watchOnce(ctx, targets, incCh)
	}()

	select {
	case inc := <-incCh:
		if inc.Container != "nginx" {
			t.Errorf("expected nginx, got %s", inc.Container)
		}
		if !strings.Contains(inc.PreLogs, "failed to capture logs") {
			t.Errorf("expected failure message in PreLogs, got: %s", inc.PreLogs)
		}
	case <-ctx.Done():
		t.Fatal("timed out")
	}
}

func TestDockerMonitor_Watch_StreamEnded(t *testing.T) {
	// Stream with no events that closes immediately
	dm := &DockerMonitor{
		Run: func(name string, args ...string) (string, error) {
			return "", nil
		},
		Events: fakeEventStream(), // empty
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	incCh := make(chan Incident, 10)
	targets := []Target{{Container: "nginx", Kind: "docker"}}

	err := dm.watchOnce(ctx, targets, incCh)
	if err == nil || !strings.Contains(err.Error(), "docker events stream ended") {
		t.Errorf("expected stream ended error, got: %v", err)
	}
}

func TestDockerMonitor_Watch_SaveIncident(t *testing.T) {
	dir := t.TempDir()
	runner := func(name string, args ...string) (string, error) {
		return "some logs", nil
	}

	dm := &DockerMonitor{
		Run:          runner,
		Dir:          dir,
		PostLogDelay: 1 * time.Millisecond,
		Events: fakeEventStream(
			`{"status":"die","id":"abc","Actor":{"Attributes":{"name":"nginx"}},"time":1700000000}`,
		),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	incCh := make(chan Incident, 10)
	targets := []Target{{Container: "nginx", Kind: "docker"}}

	go func() {
		_ = dm.watchOnce(ctx, targets, incCh)
	}()

	select {
	case inc := <-incCh:
		if inc.Container != "nginx" {
			t.Errorf("expected nginx, got %s", inc.Container)
		}
		// Verify incident was saved to disk
		loaded, err := LoadIncident(dir, inc.ID)
		if err != nil {
			t.Errorf("failed to load saved incident: %v", err)
		}
		if loaded != nil && loaded.Container != "nginx" {
			t.Errorf("saved incident has wrong container: %s", loaded.Container)
		}
	case <-ctx.Done():
		t.Fatal("timed out")
	}
}

func TestDockerMonitor_Watch_BlankLines(t *testing.T) {
	// Blank lines in the event stream should be skipped
	runner := func(name string, args ...string) (string, error) {
		return "logs", nil
	}

	dm := &DockerMonitor{
		Run:          runner,
		PostLogDelay: 1 * time.Millisecond,
		Events: fakeEventStream(
			"",
			"  ",
			`{"status":"die","id":"abc","Actor":{"Attributes":{"name":"nginx"}},"time":1700000000}`,
		),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	incCh := make(chan Incident, 10)
	targets := []Target{{Container: "nginx", Kind: "docker"}}

	go func() {
		_ = dm.watchOnce(ctx, targets, incCh)
	}()

	select {
	case inc := <-incCh:
		if inc.Container != "nginx" {
			t.Errorf("expected nginx, got %s", inc.Container)
		}
	case <-ctx.Done():
		t.Fatal("timed out")
	}
}

// errorReader is a reader that returns an error after the given data.
type errorReader struct {
	data []byte
	pos  int
	err  error
}

func (r *errorReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, r.err
	}
	n := copy(p, r.data[r.pos:])
	r.pos += n
	return n, nil
}

func (r *errorReader) Close() error { return nil }

func TestDockerMonitor_Watch_ScanError(t *testing.T) {
	// Scanner receives an error from the reader
	dm := &DockerMonitor{
		Run: func(name string, args ...string) (string, error) {
			return "", nil
		},
		Events: func(ctx context.Context) (io.ReadCloser, func(), error) {
			// Return a reader that produces an error
			return &errorReader{
				data: []byte{},
				err:  fmt.Errorf("broken pipe"),
			}, func() {}, nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	incCh := make(chan Incident, 10)
	targets := []Target{{Container: "nginx", Kind: "docker"}}

	err := dm.watchOnce(ctx, targets, incCh)
	// Should return the stream ended error (scanner reads 0 bytes, no scan error propagated to errCh)
	if err == nil {
		t.Fatal("expected error")
	}
}

// Stopping while an incident was being gathered returned without cleanup, so
// the docker events child was killed but never waited for (#360). Every
// return has to go through it, this one included.
func TestDockerMonitor_Watch_CancelMidIncidentStillCleansUp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cleanedUp := make(chan struct{})
	dm := &DockerMonitor{
		// The pre-death logs are the first thing an incident gathers, so
		// stopping here is stopping in the middle of one.
		Run: func(name string, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "logs" {
				cancel()
			}
			return "", nil
		},
		PostLogDelay: time.Hour,
		Events: func(ctx context.Context) (io.ReadCloser, func(), error) {
			pr, pw := io.Pipe()
			go func() {
				_, _ = pw.Write([]byte(`{"status":"die","id":"abc","Actor":{"Attributes":{"name":"nginx"}},"time":1700000000}` + "\n"))
				<-ctx.Done()
				_ = pw.Close()
			}()
			return pr, func() { close(cleanedUp) }, nil
		},
	}

	// Unbuffered and never read, so the incident cannot be delivered.
	incCh := make(chan Incident)
	done := make(chan error, 1)
	go func() {
		done <- dm.watchOnce(ctx, []Target{{Container: "nginx", Kind: "docker"}}, incCh)
	}()

	select {
	case err := <-done:
		if err != context.Canceled {
			t.Errorf("expected context.Canceled, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("watchOnce did not return after a cancel mid-incident")
	}
	select {
	case <-cleanedUp:
	default:
		t.Error("watchOnce returned after a cancel mid-incident without running cleanup, so docker events is never waited for")
	}
}

func TestDockerMonitor_Watch_EffectiveUnit(t *testing.T) {
	// Target with Unit set should use Unit as the container name to watch
	runner := func(name string, args ...string) (string, error) {
		return "logs", nil
	}

	dm := &DockerMonitor{
		Run:          runner,
		PostLogDelay: 1 * time.Millisecond,
		Events: fakeEventStream(
			`{"status":"die","id":"abc","Actor":{"Attributes":{"name":"my-real-container"}},"time":1700000000}`,
		),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	incCh := make(chan Incident, 10)
	targets := []Target{{Container: "alias", Kind: "docker", Unit: "my-real-container"}}

	go func() {
		_ = dm.watchOnce(ctx, targets, incCh)
	}()

	select {
	case inc := <-incCh:
		// The event name matched the EffectiveUnit, so incident should be created
		if inc.Container != "my-real-container" {
			t.Errorf("expected my-real-container, got %s", inc.Container)
		}
	case <-ctx.Done():
		t.Fatal("timed out")
	}
}

// A container homebutler restarted itself dies once as part of the restart.
// That death is not an incident; a second death inside the restart, and a
// death seconds after it returned, are.
func TestDockerMonitorSkipsOnlyTheRestartsOwnDeath(t *testing.T) {
	dir := t.TempDir()
	saved := deliberate.Dir
	deliberate.Dir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { deliberate.Dir = saved })

	oldRun := time.Now().Add(-time.Hour)
	began := time.Now()
	done := deliberate.Begin("restart", "nginx", oldRun)
	time.Sleep(20 * time.Millisecond)
	done(true)
	ended := time.Now()

	die := func(at time.Time, code int) string {
		return fmt.Sprintf(`{"status":"die","id":"abc","Actor":{"Attributes":{"name":"nginx","exitCode":"%d"}},"timeNano":%d}`, code, at.UnixNano())
	}
	dm := &DockerMonitor{
		// inspect says the run that died is the one from before the restart.
		Run: func(_ string, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "inspect" {
				return oldRun.Format(time.RFC3339Nano) + "|false", nil
			}
			return "", nil
		},
		PostLogDelay: time.Millisecond,
		Events: fakeEventStream(
			kill(began.Add(4*time.Millisecond)),     // docker signals the run
			die(began.Add(5*time.Millisecond), 143), // the restart's own
			die(began.Add(10*time.Millisecond), 1),  // a second death inside it
			die(ended.Add(3*time.Second), 2),        // after it returned
		),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	incCh := make(chan Incident, 10)
	watchNginx(t, ctx, dm, incCh)

	var codes []int
	for len(codes) < 2 {
		select {
		case inc := <-incCh:
			codes = append(codes, *inc.ExitCode)
		case <-ctx.Done():
			t.Fatalf("incidents %v; want the two deaths that were not the restart", codes)
		}
	}
	if codes[0] != 1 || codes[1] != 2 {
		t.Fatalf("incidents %v", codes)
	}
	select {
	case inc := <-incCh:
		t.Fatalf("a third incident, the restart itself: %+v", inc)
	case <-time.After(100 * time.Millisecond):
	}
}

// watch check reads a new start time rather than a death: one inside a
// restart homebutler performed is that restart, unless the restart count
// rose too, which only the daemon's restart policy does after a crash.
func TestWatchCheckKnowsARestartHomebutlerPerformed(t *testing.T) {
	dir := t.TempDir()
	saved := deliberate.Dir
	deliberate.Dir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { deliberate.Dir = saved })

	seen := time.Now().Add(-time.Hour)
	done := deliberate.Begin("restart", "nginx", seen)
	inside := time.Now().UTC().Format(time.RFC3339Nano)
	prev := &ContainerState{Container: "nginx", StartedAt: seen.UTC().Format(time.RFC3339Nano)}
	done(true)
	if !askedFor("nginx", prev, &RestartEvent{RestartCount: 0, CurrStarted: inside}, "running") {
		t.Error("a start inside the restart was not known")
	}
	// Docker counts from 0 after a restart someone asked for: saved 1,
	// restarted, the new run crashed and the policy restarted it, back to 1.
	if askedFor("nginx", prev, &RestartEvent{RestartCount: 1, CurrStarted: inside}, "running") {
		t.Error("a crash the policy counted since the restart was hidden by it")
	}
	// An install that replaced the container ended the old run and started
	// this one, as a restart does.
	replaced := deliberate.Begin("install", "app", seen)
	started := time.Now().UTC().Format(time.RFC3339Nano)
	replaced(true)
	if !askedFor("app", &ContainerState{Container: "app", StartedAt: prev.StartedAt}, &RestartEvent{CurrStarted: started}, "running") {
		t.Error("a start inside the install was not known")
	}
	for _, status := range []string{"restarting", "exited"} {
		if askedFor("nginx", prev, &RestartEvent{RestartCount: 0, CurrStarted: inside}, status) {
			t.Errorf("a container %s after the restart was taken for the restart", status)
		}
	}
	later := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	if askedFor("nginx", prev, &RestartEvent{CurrStarted: later}, "running") || askedFor("nginx", prev, &RestartEvent{}, "running") {
		t.Error("a start outside it was taken for it")
	}
}

// A restart of a container that was already down ends no run: the death
// that follows, even a moment after the restart returned, is a crash.
func TestDockerMonitorReportsADeathAfterRestartingAStoppedContainer(t *testing.T) {
	dir := t.TempDir()
	saved := deliberate.Dir
	deliberate.Dir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { deliberate.Dir = saved })

	done := deliberate.Begin("restart", "nginx", time.Time{})
	done(true)
	ended := time.Now()
	ev := fmt.Sprintf(`{"status":"die","id":"abc","Actor":{"Attributes":{"name":"nginx","exitCode":"1"}},"timeNano":%d}`,
		ended.Add(800*time.Millisecond).UnixNano())
	dm := &DockerMonitor{
		Run: func(_ string, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "inspect" {
				// The policy has already started it again: which run died
				// is not known from here.
				return ended.Add(5*time.Second).Format(time.RFC3339Nano) + "|false", nil
			}
			return "", nil
		},
		PostLogDelay: time.Millisecond,
		Events:       fakeEventStream(ev),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	incCh := make(chan Incident, 1)
	watchNginx(t, ctx, dm, incCh)
	select {
	case <-incCh:
	case <-ctx.Done():
		t.Fatal("the death after the restart was excused")
	}
}

// Restarting a crash-looping container 0.23s after a crash: the crash just
// before the restart is reported, the restart's own death of the run the
// policy had started is not, and the crash of the run the restart started
// is. Inspect never names the dying run here, because the policy has
// already started the next.
func TestDockerMonitorRestartJustAfterACrash(t *testing.T) {
	dir := t.TempDir()
	saved := deliberate.Dir
	deliberate.Dir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { deliberate.Dir = saved })

	crashed := time.Now()
	policyRun := crashed.Add(100 * time.Millisecond)
	time.Sleep(230 * time.Millisecond)
	began := time.Now()
	done := deliberate.Begin("restart", "nginx", policyRun)
	time.Sleep(50 * time.Millisecond)
	done(true)
	ended := time.Now()

	die := func(at time.Time, code int) string {
		return fmt.Sprintf(`{"status":"die","id":"abc","Actor":{"Attributes":{"name":"nginx","exitCode":"%d"}},"timeNano":%d}`, code, at.UnixNano())
	}
	dm := &DockerMonitor{
		Run: func(_ string, args ...string) (string, error) {
			if len(args) > 0 && args[0] == "inspect" {
				return time.Now().Add(time.Hour).Format(time.RFC3339Nano) + "|false", nil
			}
			return "", nil
		},
		PostLogDelay: time.Millisecond,
		Events: fakeEventStream(
			die(crashed, 3),                          // the crash
			kill(began.Add(9*time.Millisecond)),      // the restart signals the policy's run
			die(began.Add(10*time.Millisecond), 137), // and it stops
			die(ended.Add(300*time.Millisecond), 3),  // the run the restart started crashes
		),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	incCh := make(chan Incident, 10)
	watchNginx(t, ctx, dm, incCh)
	var codes []int
	for len(codes) < 2 {
		select {
		case inc := <-incCh:
			codes = append(codes, *inc.ExitCode)
		case <-ctx.Done():
			t.Fatalf("incidents %v; want both crashes", codes)
		}
	}
	select {
	case inc := <-incCh:
		t.Fatalf("the restart's own death was reported too: %+v", inc)
	case <-time.After(100 * time.Millisecond):
	}
	if codes[0] != 3 || codes[1] != 3 {
		t.Fatalf("incidents %v", codes)
	}
}

// Restarting a crash-looping container 3s into its backoff: its status is
// restarting, there is no run to end, and the crash that follows is
// reported.
func TestDockerMonitorRestartDuringBackoff(t *testing.T) {
	dir := t.TempDir()
	saved := deliberate.Dir
	deliberate.Dir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { deliberate.Dir = saved })

	done := deliberate.Begin("restart", "nginx", time.Time{}) // status was restarting
	done(true)
	ev := fmt.Sprintf(`{"status":"die","id":"abc","Actor":{"Attributes":{"name":"nginx","exitCode":"3"}},"timeNano":%d}`,
		time.Now().Add(300*time.Millisecond).UnixNano())
	dm := &DockerMonitor{
		Run:          func(string, ...string) (string, error) { return "", fmt.Errorf("no inspect") },
		PostLogDelay: time.Millisecond,
		Events:       fakeEventStream(ev),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	incCh := make(chan Incident, 1)
	watchNginx(t, ctx, dm, incCh)
	select {
	case <-incCh:
	case <-ctx.Done():
		t.Fatal("the crash after a restart during backoff was excused")
	}
}

func kill(at time.Time) string {
	return fmt.Sprintf(`{"status":"kill","id":"abc","Actor":{"Attributes":{"name":"nginx","signal":"15"}},"timeNano":%d}`, at.UnixNano())
}

// A run that exits on its own between the restart beginning and docker
// signalling it gets no kill: its death is a crash, though it falls inside
// the restart. And a kill is not an incident.
func TestDockerMonitorDeathWithoutAKillIsACrash(t *testing.T) {
	dir := t.TempDir()
	saved := deliberate.Dir
	deliberate.Dir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { deliberate.Dir = saved })

	began := time.Now()
	done := deliberate.Begin("restart", "nginx", began.Add(-time.Hour))
	time.Sleep(20 * time.Millisecond)
	done(true)
	die := func(at time.Time, code int) string {
		return fmt.Sprintf(`{"status":"die","id":"abc","Actor":{"Attributes":{"name":"nginx","exitCode":"%d"}},"timeNano":%d}`, code, at.UnixNano())
	}
	dm := &DockerMonitor{
		Run:          func(string, ...string) (string, error) { return "", fmt.Errorf("no inspect") },
		PostLogDelay: time.Millisecond,
		Events: fakeEventStream(
			die(began.Add(2*time.Millisecond), 7),   // exits on its own, unsignalled
			kill(began.Add(5*time.Millisecond)),     // then the restart's kill
			die(began.Add(6*time.Millisecond), 137), // reaches the run the policy started
		),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	incCh := make(chan Incident, 4)
	watchNginx(t, ctx, dm, incCh)
	select {
	case inc := <-incCh:
		if *inc.ExitCode != 7 {
			t.Fatalf("incident %+v; want the unsignalled exit", inc)
		}
	case <-ctx.Done():
		t.Fatal("the unsignalled exit inside the restart was excused")
	}
	select {
	case inc := <-incCh:
		t.Fatalf("a second incident, for the kill or the restart's own death: %+v", inc)
	case <-time.After(100 * time.Millisecond):
	}
}

// watch check: a crash before a homebutler restart changed the run first,
// so the restart's start is not excused, with or without a restart policy.
func TestWatchCheckReportsACrashBeforeARestart(t *testing.T) {
	dir := t.TempDir()
	saved := deliberate.Dir
	deliberate.Dir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { deliberate.Dir = saved })

	s0 := time.Now().Add(-time.Hour)
	s1 := time.Now().Add(-time.Minute) // the policy restarted it after a crash
	done := deliberate.Begin("restart", "nginx", s1)
	s2 := time.Now()
	done(true)
	prev := &ContainerState{Container: "nginx", StartedAt: s0.UTC().Format(time.RFC3339Nano)}
	ev := &RestartEvent{RestartCount: 0, CurrStarted: s2.UTC().Format(time.RFC3339Nano)}
	if askedFor("nginx", prev, ev, "running") {
		t.Error("the crash between the last check and the restart was hidden")
	}

	// No policy: it crashed and stayed down, and the restart found it so.
	down := deliberate.Begin("restart", "redis", time.Time{})
	s3 := time.Now()
	down(true)
	if askedFor("redis", prev, &RestartEvent{CurrStarted: s3.UTC().Format(time.RFC3339Nano)}, "running") {
		t.Error("a restart of a container found down hid what put it down")
	}
}

// An uninstall removes the container, so there is nothing left to inspect by
// the time its death is read. The kill inside the uninstall is what names it;
// a death after the uninstall, of a container installed again, is a crash.
func TestDockerMonitorSkipsAnUninstalledContainer(t *testing.T) {
	dir := t.TempDir()
	saved := deliberate.Dir
	deliberate.Dir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { deliberate.Dir = saved })

	began := time.Now()
	done := deliberate.Begin("uninstall", "nginx", began.Add(-time.Hour))
	time.Sleep(20 * time.Millisecond)
	done(true)
	die := func(at time.Time, code int) string {
		return fmt.Sprintf(`{"status":"die","id":"abc","Actor":{"Attributes":{"name":"nginx","exitCode":"%d"}},"timeNano":%d}`, code, at.UnixNano())
	}
	dm := &DockerMonitor{
		Run:          func(string, ...string) (string, error) { return "", fmt.Errorf("no such container: nginx") },
		PostLogDelay: time.Millisecond,
		Events: fakeEventStream(
			kill(began.Add(5*time.Millisecond)),
			die(began.Add(6*time.Millisecond), 0),
			die(began.Add(3*time.Second), 9),
		),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	incCh := make(chan Incident, 4)
	watchNginx(t, ctx, dm, incCh)
	select {
	case inc := <-incCh:
		if *inc.ExitCode != 9 {
			t.Fatalf("the uninstall was recorded as a crash: %+v", inc)
		}
	case <-ctx.Done():
		t.Fatal("the crash after the uninstall was excused")
	}
}

func TestWithArticle(t *testing.T) {
	for action, want := range map[string]string{"restart": "a restart", "uninstall": "an uninstall", "": "a "} {
		if got := withArticle(action); got != want {
			t.Errorf("%q: %q", action, got)
		}
	}
}
