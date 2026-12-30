package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// outage is a home, a clock and a process of a test's own.
type outage struct {
	t   *testing.T
	dir string
	box *box

	mu   sync.Mutex
	wall time.Time
	boot string
	up   time.Duration
}

var began = time.Date(2026, 12, 30, 3, 12, 0, 0, time.Local)

func newOutage(t *testing.T) *outage {
	t.Helper()
	o := &outage{t: t, dir: filepath.Join(t.TempDir(), "waiting"), box: newBox(), wall: began}
	oldDir, oldNow, oldBoot, oldClient, oldLate := Dir, now, bootClock, httpClient, lateTimeout
	t.Cleanup(func() { Dir, now, bootClock, httpClient, lateTimeout = oldDir, oldNow, oldBoot, oldClient, oldLate })
	Dir = func() (string, error) { return o.dir, nil }
	now = func() time.Time { o.mu.Lock(); defer o.mu.Unlock(); return o.wall }
	bootClock = func() (string, time.Duration) { o.mu.Lock(); defer o.mu.Unlock(); return o.boot, o.up }
	httpClient = &http.Client{Timeout: 2 * time.Second, Transport: freshConnections()}
	lateTimeout = 2 * time.Second
	return o
}

// after lets time go by.
func (o *outage) after(d time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.wall, o.up = o.wall.Add(d), o.up+d
}

// restart forgets what the process knew.
func (o *outage) restart() { o.box = newBox() }

// pass is one pass, and what it logged.
func (o *outage) pass(cfg *ProviderConfig, chats ...int64) string {
	var log strings.Builder
	o.box.pass(context.Background(), cfg, chats, &log)
	return log.String()
}

func (o *outage) files() []string {
	o.t.Helper()
	names, err := list(o.dir)
	if err != nil {
		o.t.Fatal(err)
	}
	return names
}

func (o *outage) wantFiles(n int, when string) {
	o.t.Helper()
	if got := o.files(); len(got) != n {
		o.t.Fatalf("%s: %d alerts are kept, want %d: %v", when, len(got), n, got)
	}
}

// about is an alert about name, happening now.
func about(name, status string) Event {
	return Event{Source: "alerts", Name: "container:" + name, Status: status, Title: name + " is " + status, Time: now()}
}

type request struct{ path, title, priority, body string }

// receiver is a server for every channel but Telegram.
type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	status int
	got    []request // accepted
	asked  int
}

func newReceiver(t *testing.T, status int) *receiver {
	t.Helper()
	r := &receiver{status: status}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.asked++
		w.WriteHeader(r.status)
		if r.status < 400 {
			r.got = append(r.got, request{req.URL.Path, req.Header.Get("Title"), req.Header.Get("Priority"), string(body)})
		}
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) answer(status int) { r.mu.Lock(); defer r.mu.Unlock(); r.status = status }
func (r *receiver) accepted() []request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.got)
}
func (r *receiver) requests() int { r.mu.Lock(); defer r.mu.Unlock(); return r.asked }

func (r *receiver) ntfy() *ProviderConfig {
	cfg := &ProviderConfig{Ntfy: &NtfyConfig{URL: r.URL, Topic: "topic"}}
	cfg.SetHost("homelab")
	return cfg
}

func (r *receiver) webhook() *ProviderConfig {
	cfg := &ProviderConfig{Webhook: &WebhookConfig{URL: r.URL + "/hook"}}
	cfg.SetHost("homelab")
	return cfg
}

// silent takes every connection and never answers. It counts what it was asked.
func silent(t *testing.T) (url string, asked func() int) {
	t.Helper()
	var mu sync.Mutex
	n, stop := 0, make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		mu.Lock()
		n++
		mu.Unlock()
		<-stop
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(stop) })
	return srv.URL, func() int { mu.Lock(); defer mu.Unlock(); return n }
}

// newStuckListener is the address of a server that takes connections and never
// says a word, not even the first of TLS.
func newStuckListener(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l.Addr().String()
}

// The alert that the internet is down is the one that cannot be sent.
func TestAnAlertThatCouldNotBeSentArrivesLate(t *testing.T) {
	for _, restarted := range []bool{false, true} {
		o, srv := newOutage(t), newReceiver(t, http.StatusServiceUnavailable)
		errs := o.box.deliver(srv.ntfy(), about("web", "critical"))
		if len(errs) != 1 || errs[0].Error() != "ntfy: returned status 503; kept, and sent once it works" {
			t.Fatalf("errors: %v", errs)
		}
		if restarted {
			o.restart()
		}
		srv.answer(200)
		o.after(time.Hour)
		if log := o.pass(srv.ntfy()); log != "  → ntfy: sent 1 alert late\n" {
			t.Errorf("log: %q", log)
		}
		o.after(time.Hour)
		o.pass(srv.ntfy())

		got := srv.accepted()
		if len(got) != 1 {
			t.Fatalf("restarted %v: %d messages arrived, want 1", restarted, len(got))
		}
		want := request{"/topic", "homebutler on homelab: Late: web is critical", "4",
			"🔴 Wed 30 Dec 03:12  web is critical\n" + lateNote + "\n2026-12-30 03:12:00"}
		if got[0] != want {
			t.Errorf("got  %+v\nwant %+v", got[0], want)
		}
		o.wantFiles(0, "after it was sent")
	}
}

func TestOnlyTheChannelThatFailedIsSentAgain(t *testing.T) {
	o, slack, ntfy := newOutage(t), newReceiver(t, 200), newReceiver(t, 503)
	cfg := ntfy.ntfy()
	cfg.Slack = &SlackConfig{WebhookURL: slack.URL}
	if errs := o.box.deliver(cfg, about("web", "critical")); len(errs) != 1 {
		t.Fatalf("errors: %v", errs)
	}
	ntfy.answer(200)
	for range 2 {
		o.after(time.Hour)
		o.pass(cfg)
	}
	if slack.requests() != 1 || len(ntfy.accepted()) != 1 {
		t.Errorf("slack was asked %d times and ntfy got %d, want 1 and 1", slack.requests(), len(ntfy.accepted()))
	}
}

// Killed while it sends, homebutler has nothing but the disk.
func TestAnAlertIsOnDiskBeforeItIsSentAndLeftAloneWhileItIs(t *testing.T) {
	o := newOutage(t)
	arrived, answer := make(chan struct{}, 8), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		arrived <- struct{}{}
		<-answer
	}))
	defer srv.Close()
	goOn := sync.OnceFunc(func() { close(answer) })
	defer goOn()
	cfg := &ProviderConfig{Webhook: &WebhookConfig{URL: srv.URL}, Slack: &SlackConfig{WebhookURL: srv.URL}}
	done := make(chan []error)
	go func() { done <- o.box.deliver(cfg, about("web", "critical")) }()
	<-arrived
	<-arrived // side by side, or the second would not come
	o.wantFiles(2, "while it is being sent")
	if dir, err := os.Stat(o.dir); err != nil || (runtime.GOOS != "windows" && dir.Mode().Perm() != 0o700) {
		t.Errorf("the folder is %v, %v", dir.Mode(), err)
	}
	for _, name := range o.files() {
		if info, err := os.Stat(filepath.Join(o.dir, name)); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
			t.Errorf("%s is %v, %v", name, info.Mode(), err)
		}
	}

	o.after(29 * time.Second)
	o.pass(cfg)
	other := newBox()
	other.pass(context.Background(), cfg, nil, io.Discard)
	goOn()
	if errs := <-done; len(errs) != 0 {
		t.Fatal(errs)
	}
	if len(arrived) != 0 {
		t.Errorf("a pass sent what was on its way")
	}
	o.wantFiles(0, "after it was sent")
}

// It may have the message and only be slow. Every minute for a week is worse
// than twice.
func TestAReceiverThatNeverAnswersGetsAnAlertTwice(t *testing.T) {
	o := newOutage(t)
	url, asked := silent(t)
	httpClient.Timeout, lateTimeout = 200*time.Millisecond, 200*time.Millisecond
	cfg := &ProviderConfig{Webhook: &WebhookConfig{URL: url}}
	o.box.deliver(cfg, about("web", "critical"))
	o.wantFiles(1, "after a first try without an answer")
	var log string
	for range 4 {
		o.after(time.Hour)
		log += o.pass(cfg)
	}
	if asked() != 2 {
		t.Errorf("asked %d times, want 2", asked())
	}
	if log != "  → webhook: took 1 alert and did not answer; not sent again\n" {
		t.Errorf("log: %q", log)
	}
}

// A late alert waits longer for its answer: a proxy whose app is down says so
// after a minute, and that is no yes.
func TestALateAlertOutwaitsTheProxy(t *testing.T) {
	o := newOutage(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(http.StatusGatewayTimeout)
	}))
	defer srv.Close()
	httpClient.Timeout = 100 * time.Millisecond
	cfg := &ProviderConfig{Webhook: &WebhookConfig{URL: srv.URL}}
	o.box.deliver(cfg, about("web", "critical"))
	o.after(time.Hour)
	if log := o.pass(cfg); !strings.Contains(log, "1 alert is waiting: returned status 504") {
		t.Errorf("log: %q", log)
	}
	o.wantFiles(1, "after the proxy's 504")
}

func TestWhatNobodyTookStays(t *testing.T) {
	hangUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		conn, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer hangUp.Close()
	// The first server takes the request whole, and the one it names does not.
	redirect := httptest.NewServer(http.RedirectHandler("https://"+newStuckListener(t), http.StatusTemporaryRedirect))
	defer redirect.Close()

	for name, url := range map[string]string{
		"it hangs up": hangUp.URL, "nobody is there": deadAddress(t),
		"a redirect to one that is silent": redirect.URL,
	} {
		t.Run(name, func(t *testing.T) {
			o := newOutage(t)
			httpClient.Timeout, lateTimeout = 300*time.Millisecond, 300*time.Millisecond
			cfg := &ProviderConfig{Webhook: &WebhookConfig{URL: url}}
			o.box.deliver(cfg, about("web", "critical"))
			for range 3 {
				o.after(time.Hour)
				o.pass(cfg)
			}
			o.wantFiles(1, "after three passes")
		})
	}
}

// On a disk that turned read-only, sending works and removing does not.
func TestWhatCannotBeRemovedIsNotSentEveryMinute(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder that cannot be written")
	}
	o, srv := newOutage(t), newReceiver(t, 503)
	o.box.deliver(srv.ntfy(), about("web", "critical"))
	srv.answer(200)
	if err := os.Chmod(o.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(o.dir, 0o700) })
	var log string
	for range 3 {
		o.after(time.Hour)
		log += o.pass(srv.ntfy())
	}
	if n := len(srv.accepted()); n != 1 {
		t.Errorf("arrived %d times, want 1", n)
	}
	if strings.Count(log, "cannot be removed") != 1 {
		t.Errorf("log: %q", log)
	}

	// A new one cannot be kept either. It is still sent.
	if errs := o.box.deliver(srv.ntfy(), about("db", "critical")); len(errs) != 0 || len(srv.accepted()) != 2 {
		t.Errorf("errors %v, %d arrived", errs, len(srv.accepted()))
	}
	srv.answer(503)
	errs := o.box.deliver(srv.ntfy(), about("db", "critical"))
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "it is lost, because it could not be kept") {
		t.Errorf("errors: %v", errs)
	}
}

// Twenty containers down at boot, with the router still starting.
func TestADeadChannelHoldsTheWatchingOnce(t *testing.T) {
	o := newOutage(t)
	url, asked := silent(t)
	httpClient.Timeout = 300 * time.Millisecond
	refuses := newReceiver(t, 401)
	cfg := refuses.ntfy()
	cfg.Webhook = &WebhookConfig{URL: url}
	start := time.Now()
	for i := range 10 {
		errs := o.box.deliver(cfg, about(fmt.Sprint("app", i), "critical"))
		if len(errs) != 2 {
			t.Fatalf("errors: %v", errs)
		}
		if i > 0 && errs[0].Error() != "webhook: nobody answered there a moment ago; kept, and sent once it works" {
			t.Fatalf("errors: %v", errs)
		}
	}
	if took := time.Since(start); took > 2500*time.Millisecond || asked() != 1 {
		t.Errorf("ten alerts took %s and %d tries at the dead channel", took, asked())
	}
	if refuses.requests() != 10 {
		t.Errorf("the channel that answers was asked %d times, want 10", refuses.requests())
	}
	o.wantFiles(20, "after ten alerts")
}

func TestARefusedAlertIsTriedAgainAfterTenMinutes(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 429, 502} {
		o, srv := newOutage(t), newReceiver(t, status)
		o.box.deliver(srv.ntfy(), about("web", "critical"))
		o.after(time.Minute)
		o.pass(srv.ntfy())
		for range 9 {
			o.after(time.Minute)
			o.pass(srv.ntfy())
		}
		if n := srv.requests(); n != 2 {
			t.Errorf("%d: asked %d times in ten minutes, want 2", status, n)
		}
		o.wantFiles(1, fmt.Sprint(status))
		o.after(time.Minute)
		o.pass(srv.ntfy())
		if n := srv.requests(); n != 3 {
			t.Errorf("%d: asked %d times after them, want 3", status, n)
		}
		// The config was corrected, which takes a restart.
		fixed := newReceiver(t, 200)
		o.restart()
		o.pass(fixed.ntfy())
		if len(fixed.accepted()) != 1 {
			t.Errorf("%d: not sent with the corrected config", status)
		}
	}
}

func TestARefusedAlertHoldsUpNoOther(t *testing.T) {
	o := newOutage(t)
	var hooks []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p WebhookPayload
		_ = json.NewDecoder(r.Body).Decode(&p)
		if p.Name == "container:poison" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		hooks = append(hooks, fmt.Sprint(p.Name, p.Late))
	}))
	defer srv.Close()
	down := &ProviderConfig{Webhook: &WebhookConfig{URL: deadAddress(t)}}
	up := &ProviderConfig{Webhook: &WebhookConfig{URL: srv.URL}}
	o.box.deliver(down, about("poison", "critical"))
	o.box.deliver(down, about("web", "critical"))
	o.after(time.Hour)
	o.pass(up)
	o.box.deliver(up, about("new", "critical"))
	if want := []string{"container:webtrue", "container:newfalse"}; !slices.Equal(hooks, want) {
		t.Errorf("arrived %v, want %v", hooks, want)
	}
	o.wantFiles(1, "with one that is always refused")
}

// "running again" went out, so "exited" does not wait out its ten minutes.
func TestADirectSuccessEndsTheWait(t *testing.T) {
	o, srv := newOutage(t), newReceiver(t, 502)
	o.box.deliver(srv.ntfy(), about("web", "critical"))
	o.after(time.Minute)
	o.pass(srv.ntfy())
	srv.answer(200)
	o.after(time.Minute)
	o.pass(srv.ntfy())
	if len(srv.accepted()) != 0 {
		t.Fatal("this test is pointless when the wait is over already")
	}
	o.box.deliver(srv.ntfy(), about("web", "ok"))
	o.pass(srv.ntfy())
	if len(srv.accepted()) != 2 {
		t.Errorf("%d arrived, want both", len(srv.accepted()))
	}
}

func TestTwentyAlertsAreOneMessage(t *testing.T) {
	o, push, hook := newOutage(t), newReceiver(t, 503), newReceiver(t, 503)
	cfg := push.ntfy()
	cfg.Webhook = hook.webhook().Webhook
	for i := range 20 {
		o.box.deliver(cfg, about(fmt.Sprintf("app%02d", i), "critical"))
		o.after(time.Minute)
	}
	push.answer(200)
	hook.answer(200)
	o.pass(cfg)
	got := push.accepted()
	if len(got) != 1 || len(got[0].body) > 4096 || !strings.HasSuffix(got[0].title, ": Late: 20 alerts") || strings.Count(got[0].body, "🔴") != 20 {
		t.Errorf("ntfy got %+v", got)
	}
	hooks := hook.accepted()
	if len(hooks) != 20 {
		t.Fatalf("the webhook got %d, want each by itself", len(hooks))
	}
	for i, h := range hooks {
		var p map[string]any
		if err := json.Unmarshal([]byte(h.body), &p); err != nil {
			t.Fatal(err)
		}
		at := began.Add(time.Duration(i) * time.Minute).Format("2006-01-02 15:04:05")
		if p["late"] != true || p["timestamp"] != at || p["name"] != fmt.Sprintf("container:app%02d", i) || p["host"] != "homelab" {
			t.Errorf("%d: %v", i, p)
		}
	}
	o.wantFiles(0, "after it was sent")
}

func TestWhatDoesNotFitIsInTheNextMessage(t *testing.T) {
	o, srv := newOutage(t), newReceiver(t, 503)
	for i := range 80 {
		ev := about(fmt.Sprintf("app%02d", i), "critical")
		ev.Title = fmt.Sprintf("app%02d ", i) + strings.Repeat("é", 400)
		o.box.deliver(srv.ntfy(), ev)
	}
	srv.answer(200)
	for range 40 {
		o.after(time.Minute)
		o.pass(srv.ntfy())
	}
	var all strings.Builder
	for _, m := range srv.accepted() {
		if len(m.body) > lateRoom+100 {
			t.Errorf("a message of %d bytes", len(m.body))
		}
		all.WriteString(m.body)
	}
	for i := range 80 {
		if n := strings.Count(all.String(), fmt.Sprintf("app%02d ", i)); n != 1 {
			t.Errorf("app%02d arrived %d times", i, n)
		}
	}
	o.wantFiles(0, "after it was sent")
}

func TestWhatIsOverWakesNobody(t *testing.T) {
	o, srv := newOutage(t), newReceiver(t, 503)
	o.box.deliver(srv.ntfy(), about("db", "critical"))
	o.after(13 * time.Minute)
	back := about("db", "ok")
	back.Title = "db is running again"
	o.box.deliver(srv.ntfy(), back)
	srv.answer(200)
	o.after(time.Hour)
	o.pass(srv.ntfy())
	want := request{"/topic", "homebutler on homelab: Late: 2 alerts", "3",
		"🟢 Wed 30 Dec 03:25  db is running again (2 alerts since 03:12)\n" + lateNote + "\n2026-12-30 03:25:00"}
	if got := srv.accepted(); len(got) != 1 || got[0] != want {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// Every kind of event reads as something in the late message.
func TestLateLines(t *testing.T) {
	at := began
	for want, ev := range map[string]Event{
		"⚠️ Wed 30 Dec 03:12  nextcloud restart: SIGKILL, not reported as OOM-killed": {
			Source: "watch", Name: "nextcloud", Status: "restart", Details: "category=unknown reason=x", Plain: "SIGKILL, not reported as OOM-killed", Time: at},
		"🔴 Wed 30 Dec 03:12  high-cpu triggered: CPU > 90% (Action: restart | Result: success)": {
			Source: "alerts", Name: "high-cpu", Status: "triggered", Details: "CPU > 90%", Action: "restart", Result: "success", Time: at},
		"🔴 Wed 30 Dec 03:12  CPU at 91%": {
			Source: "alerts", Name: "cpu", Status: "critical", Title: "CPU at 91%", Details: "CPU     91.0%", Time: at},
		"🟢 Wed 30 Dec 03:12  pve recovered: one two": {
			Source: "watch", Name: "pve", Status: "recovered", Plain: "one\n  two", Time: at},
	} {
		if got := lateText([]*kept{{Event: ev}}); got != want {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
}

func TestOneRestartLoopDoesNotPushOutTheRest(t *testing.T) {
	o, srv := newOutage(t), newReceiver(t, 503)
	o.box.deliver(srv.ntfy(), about("disk", "critical"))
	for i := range 99 {
		o.after(time.Minute)
		ev := about("loop", "critical")
		ev.Title = fmt.Sprint("loop ", i)
		o.box.deliver(srv.ntfy(), ev)
	}
	o.after(time.Minute)
	o.box.deliver(srv.ntfy(), about("web", "critical"))
	o.after(time.Minute)
	if log := o.pass(srv.ntfy()); !strings.Contains(log, "ntfy: gave up on 1 alert, because more than 100 were waiting\n") {
		t.Errorf("log: %q", log)
	}
	o.wantFiles(100, "over the limit")
	var titles []string
	for _, k := range o.box.load(o.dir, io.Discard)[lane{channel: ChannelNtfy}] {
		titles = append(titles, k.Event.Title)
	}
	for _, want := range []string{"disk is critical", "loop 0", "loop 98", "web is critical"} {
		if !slices.Contains(titles, want) {
			t.Errorf("%q was given up on", want)
		}
	}
	if slices.Contains(titles, "loop 1") {
		t.Error("the oldest in the middle of the loop is still there")
	}
}

func TestAfterAWeekItIsGivenUpOn(t *testing.T) {
	o, srv := newOutage(t), newReceiver(t, 503)
	o.box.deliver(srv.ntfy(), about("old", "critical"))
	o.after(8 * 24 * time.Hour)
	o.box.deliver(srv.ntfy(), about("ahead", "critical"))
	o.after(-2 * time.Hour) // the clock was set back
	srv.answer(200)
	if log := o.pass(srv.ntfy()); log != "  → ntfy: gave up on 1 alert older than 7 days\n  → ntfy: sent 1 alert late\n" {
		t.Errorf("log: %q", log)
	}
	if got := srv.accepted(); len(got) != 1 || !strings.Contains(got[0].title, "ahead") {
		t.Errorf("arrived: %+v", got)
	}
	o.wantFiles(0, "after a week")
}

// A Raspberry Pi starts with the time it was switched off at.
func TestAClockThatWasSetIsPutRight(t *testing.T) {
	for _, tc := range []struct {
		name, boot, want string
		jump             time.Duration
	}{
		{"hours behind", "a", "06:12", 3 * time.Hour},
		{"weeks behind", "a", "03:12", 30 * 24 * time.Hour},
		{"an earlier run of the machine", "b", "03:12", 3 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, srv := newOutage(t), newReceiver(t, 503)
			o.boot, o.up = "a", time.Minute
			o.box.deliver(srv.ntfy(), about("web", "critical"))
			srv.answer(200)
			o.after(3 * time.Minute)
			o.wall, o.boot = o.wall.Add(tc.jump), tc.boot
			o.pass(srv.ntfy())
			got := srv.accepted()
			if len(got) != 1 || !strings.Contains(got[0].body, tc.want+"  web") {
				t.Fatalf("arrived %+v, want it at %s", got, tc.want)
			}
		})
	}

	// Set between the crash and the alert about it.
	o, srv := newOutage(t), newReceiver(t, 503)
	ev := about("web", "critical")
	o.wall = o.wall.Add(3 * time.Hour)
	o.box.deliver(srv.ntfy(), ev)
	srv.answer(200)
	o.after(time.Minute)
	o.pass(srv.ntfy())
	if got := srv.accepted(); len(got) != 1 || !strings.Contains(got[0].body, "06:12  web") {
		t.Errorf("arrived %+v, want it at 06:12", got)
	}

	// Set while the first send is running: it is not 30 seconds later yet.
	o, srv = newOutage(t), newReceiver(t, 503)
	o.boot = "a"
	o.box.deliver(srv.ntfy(), about("web", "critical"))
	o.after(time.Second)
	o.wall = o.wall.Add(45 * time.Second)
	if o.pass(srv.ntfy()); srv.requests() != 1 {
		t.Error("a pass took up what may still be on its way")
	}
}

func TestTwoProcessesSendALateAlertOnce(t *testing.T) {
	o, srv := newOutage(t), newReceiver(t, 503)
	o.box.deliver(srv.ntfy(), about("web", "critical"))
	srv.answer(200)
	o.after(time.Hour)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { newBox().pass(context.Background(), srv.ntfy(), nil, io.Discard) })
	}
	wg.Wait()
	if n := len(srv.accepted()); n != 1 {
		t.Errorf("arrived %d times", n)
	}
}

func TestAlertsForSomebodyElseStay(t *testing.T) {
	o, srv := newOutage(t), newReceiver(t, 200)
	o.box.deliver(&ProviderConfig{Slack: &SlackConfig{WebhookURL: deadAddress(t)}}, about("web", "critical"))
	if err := KeepFor(1002, about("web", "critical")); err != nil {
		t.Fatal(err)
	}
	o.after(time.Hour)
	cfg := srv.ntfy()
	cfg.Telegram = &TelegramConfig{BotToken: "t", ChatID: "1001"}
	httpClient.Transport = refuseAll(t)
	if log := o.pass(cfg, 1001); log != "" {
		t.Errorf("log: %q", log)
	}
	o.wantFiles(2, "with nothing for this process")
	if w := Waiting([]int64{1001}); len(w) != 1 || w[ChannelSlack].Count != 1 {
		t.Errorf("waiting: %v", w)
	}
	if w := Waiting([]int64{1001, 1002}); w[ChannelTelegram] != (WaitingChannel{Count: 1, Since: began}) {
		t.Errorf("waiting: %v", w)
	}
}

// The other users of the chat have no line in the config: their alert goes to
// them with the bot's token, and notify.telegram.chat_id is not needed.
func TestAUserOfTheChatGetsTheLateAlert(t *testing.T) {
	o := newOutage(t)
	for _, user := range []int64{1001, 1002} {
		if err := KeepFor(user, about("web", "critical")); err != nil {
			t.Fatal(err)
		}
	}
	var to []string
	httpClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		var m map[string]string
		_ = json.NewDecoder(r.Body).Decode(&m)
		if r.URL.Path != "/bott/sendMessage" || !strings.Contains(m["text"], "<b>homelab: Late: web is critical</b>") {
			t.Errorf("%s got %v", r.URL.Path, m)
		}
		to = append(to, m["chat_id"])
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})
	cfg := &ProviderConfig{Telegram: &TelegramConfig{BotToken: "t"}}
	cfg.SetHost("homelab")
	o.after(time.Hour)
	o.pass(cfg, 1001, 1002)
	if !slices.Equal(to, []string{"1001", "1002"}) {
		t.Errorf("sent to %v", to)
	}
	o.wantFiles(0, "after it was sent")
}

func TestABadFileDoesNotStopTheOthers(t *testing.T) {
	o, srv := newOutage(t), newReceiver(t, 503)
	o.box.deliver(srv.ntfy(), about("web", "critical"))
	srv.answer(200)
	torn, locked := filepath.Join(o.dir, "1-ntfy-torn.json"), filepath.Join(o.dir, "1-ntfy-root.json")
	for _, path := range []string{torn, locked} {
		if err := os.WriteFile(path, []byte(`{"channel":"nt`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, began, began); err != nil {
			t.Fatal(err)
		}
	}
	unreadable := runtime.GOOS != "windows" && os.Geteuid() != 0
	if unreadable {
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
	}
	// One that is being written by another process right now.
	log := o.pass(srv.ntfy())
	if len(o.files()) != 3 {
		t.Errorf("a file that is being written was removed: %v", o.files())
	}
	for range 3 {
		o.after(time.Hour)
		log += o.pass(srv.ntfy())
	}
	if len(srv.accepted()) != 1 {
		t.Errorf("arrived %d, want 1; log %q", len(srv.accepted()), log)
	}
	if strings.Count(log, "torn.json: it does not hold an alert") != 1 {
		t.Errorf("log: %q", log)
	}
	if unreadable {
		o.wantFiles(1, "with one that cannot be read")
		if strings.Count(log, "an alert that waits cannot be read") != 1 {
			t.Errorf("log: %q", log)
		}
	}
}

func TestTheSameTroubleIsLoggedOnce(t *testing.T) {
	o, srv := newOutage(t), newReceiver(t, 503)
	o.box.deliver(srv.ntfy(), about("web", "critical"))
	var log string
	port := 40000
	httpClient.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		port++
		return nil, fmt.Errorf("lookup ntfy.example on 127.0.0.1:53: read udp 127.0.0.1:%d: no answer", port)
	})
	for range 5 {
		o.after(time.Minute)
		log += o.pass(srv.ntfy())
	}
	if strings.Count(log, "\n") != 1 || !strings.Contains(log, "ntfy: 1 alert is waiting: request to http://127.0.0.1:") {
		t.Errorf("log: %q", log)
	}
	httpClient.Transport = freshConnections()
	o.after(time.Minute)
	if log := o.pass(srv.ntfy()); log != "  → ntfy: 1 alert is waiting: returned status 503\n" {
		t.Errorf("another trouble: %q", log)
	}
}

// Every address, token and topic is marked. None may be in a file or a log.
func TestNoSecretIsKeptOrLogged(t *testing.T) {
	dead := strings.TrimPrefix(deadAddress(t), "http://")
	for _, base := range []string{"http://user:SECRET@" + dead, "http://user:SECRET@host:SECRET"} {
		o := newOutage(t)
		cfg := &ProviderConfig{
			Slack:   &SlackConfig{WebhookURL: base + "/SECRET"},
			Discord: &DiscordConfig{WebhookURL: base + "/SECRET"},
			Webhook: &WebhookConfig{URL: base + "/hook?token=SECRET"},
			Ntfy:    &NtfyConfig{URL: base, Topic: "SECRET", Token: "SECRET"},
			Gotify:  &GotifyConfig{URL: base, Token: "SECRET"},
		}
		if strings.HasSuffix(base, ":SECRET") {
			// Go quotes a port it cannot read, as it always has here.
			cfg.Slack, cfg.Discord, cfg.Webhook = nil, nil, nil
		} else {
			cfg.Telegram = &TelegramConfig{BotToken: "SECRET", ChatID: "1"}
		}
		direct := httpClient.Transport
		httpClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "api.telegram.org" {
				r.URL.Scheme, r.URL.Host = "http", dead
			}
			return direct.RoundTrip(r)
		})
		said := fmt.Sprint(o.box.deliver(cfg, about("web", "critical")))
		o.after(time.Hour)
		said += o.pass(cfg)
		o.wantFiles(len(cfg.EnabledChannels()), "with every channel failing")
		for _, name := range o.files() {
			data, err := os.ReadFile(filepath.Join(o.dir, name))
			if err != nil {
				t.Fatal(err)
			}
			said += name + string(data)
		}
		if strings.Contains(said, "SECRET") {
			t.Errorf("%s: %s", base, said)
		}
	}
}

// A connection kept from before a router restarted takes a message and brings
// it to nobody.
func TestEveryMessageHasItsOwnConnection(t *testing.T) {
	o := newOutage(t)
	var from []string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { from = append(from, r.RemoteAddr) }))
	defer srv.Close()
	for range 2 {
		o.box.deliver(&ProviderConfig{Webhook: &WebhookConfig{URL: srv.URL}}, about("web", "critical"))
	}
	if len(from) != 2 || from[0] == from[1] {
		t.Errorf("two messages came from %v", from)
	}
}

func TestATestMessageIsNotKept(t *testing.T) {
	o := newOutage(t)
	got := Test(&ProviderConfig{Webhook: &WebhookConfig{URL: deadAddress(t)}}, event("triggered"))
	if len(got) != 1 || got[0].Sent || !strings.HasPrefix(got[0].Error, "request to http://127.0.0.1:") || strings.Contains(got[0].Error, "kept") {
		t.Errorf("%+v", got)
	}
	o.wantFiles(0, "after notify test")
}

func TestAWebhookThatIsOnTimeSaysNothingAboutLate(t *testing.T) {
	o, srv := newOutage(t), newReceiver(t, 200)
	o.box.deliver(srv.webhook(), about("web", "critical"))
	want := `{"source":"alerts","name":"container:web","status":"critical","details":"","action_taken":"","action_result":"","timestamp":"2026-12-30 03:12:00","host":"homelab"}`
	if got := srv.accepted(); len(got) != 1 || got[0].body != want {
		t.Errorf("got %+v", got)
	}
}

// Resend goes on after a panic, and ends with its context.
func TestResendSurvivesAPanicAndStops(t *testing.T) {
	newOutage(t)
	ctx, cancel := context.WithCancel(context.Background())
	Dir = func() (string, error) { cancel(); panic("no home") }
	var log strings.Builder
	Resend(ctx, nil, nil, &log)
	if !strings.Contains(log.String(), "panic while sending late alerts: no home") {
		t.Errorf("log: %q", log.String())
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func refuseAll(t *testing.T) roundTrip {
	return func(r *http.Request) (*http.Response, error) {
		t.Errorf("%s was asked", r.URL.Host)
		return nil, io.EOF
	}
}
