package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/mcp"
)

// askRig is the chat's fake Bot API, with a hook in front of it, and the
// directory that every Asker of one user shares.
type askRig struct {
	*harness // for entries and proposal
	url      string
	dir      string

	mu   sync.Mutex
	mono time.Duration
	// hook answers a request itself when it returns true.
	hook askHook
}

type askHook func(method string, w http.ResponseWriter, r *http.Request) bool

func newAskRig(t *testing.T) *askRig {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "approval")
	r := &askRig{dir: dir, harness: &harness{
		t: t, tg: newFakeTelegram(t), log: &syncBuffer{}, audit: filepath.Join(dir, askAuditFile),
		clock: &fakeClock{now: time.Date(2026, 12, 22, 14, 0, 0, 0, time.UTC)},
	}}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		hook := r.hook
		r.mu.Unlock()
		if hook == nil || !hook(filepath.Base(req.URL.Path), w, req) {
			r.tg.serve(w, req)
		}
	}))
	t.Cleanup(front.Close)
	r.url = front.URL
	t.Cleanup(func() { assertNoToken(t, r.log.String()) })
	return r
}

func (r *askRig) onRequest(hook askHook) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hook = hook
}

func refuse(w http.ResponseWriter, code int, description string, retryAfter int) bool {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": code, "description": description,
		"parameters": map[string]any{"retry_after": retryAfter}})
	return true
}

// advance moves both clocks, as time does.
func (r *askRig) advance(d time.Duration) {
	r.clock.Advance(d)
	r.mu.Lock()
	r.mono += d
	r.mu.Unlock()
}

// asker is one more process of the same user.
func (r *askRig) asker() *Asker {
	r.t.Helper()
	a, err := NewAsker(AskOptions{Token: testToken, APIURL: r.url, Approver: alice, Dir: r.dir, Host: "macmini", Log: r.log})
	if err != nil {
		r.t.Fatal(err)
	}
	a.now = r.clock.Now
	a.mono = func() time.Duration {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.mono
	}
	a.poll, a.retry, a.turnPoll = 0, 5*time.Millisecond, 5*time.Millisecond
	return a
}

func toolCall(tool, name string) mcp.Call {
	c, _ := capability.For(tool)
	return mcp.Call{Tool: tool, Args: map[string]any{"name": name}, Risk: c.Risk}
}

func restart(name string) Question {
	return Question{Call: toolCall("docker_restart", name), Client: "claude-ai 0.1.0"}
}
func stop(name string) Question {
	return Question{Call: toolCall("docker_stop", name), Client: "claude-ai 0.1.0"}
}

type asked struct {
	t    *testing.T
	done chan struct{}
	ap   *Approval
	err  error
}

func ask(t *testing.T, ctx context.Context, a *Asker, q Question) *asked {
	t.Helper()
	r := &asked{t: t, done: make(chan struct{})}
	go func() {
		defer close(r.done)
		r.ap, r.err = a.Ask(ctx, q)
	}()
	t.Cleanup(func() { // the edits after an approval use the fake
		select {
		case <-r.done:
			if r.ap != nil {
				<-r.ap.shown
			}
		default: // the test failed while it was open
		}
	})
	return r
}

func (r *asked) ended() {
	r.t.Helper()
	select {
	case <-r.done:
	case <-time.After(10 * time.Second):
		r.t.Fatal("Ask did not return")
	}
}

func (r *asked) approved() *Approval {
	r.t.Helper()
	if r.ended(); r.err != nil || r.ap == nil {
		r.t.Fatalf("not approved: %v", r.err)
	}
	return r.ap
}

func (r *asked) not(status AskStatus, reason string) *Unapproved {
	r.t.Helper()
	r.ended()
	var no *Unapproved
	if r.ap != nil || !errors.As(r.err, &no) {
		r.t.Fatalf("want %s, got approval %v and error %v", status, r.ap, r.err)
	}
	if no.Status != status || !strings.Contains(no.Reason, reason) {
		r.t.Fatalf("want %s with %q, got %s: %s", status, reason, no.Status, no.Reason)
	}
	assertNoToken(r.t, no.Error())
	return no
}

// question waits for the nth message with buttons.
func (r *askRig) question(n int) (sentMessage, string) {
	r.t.Helper()
	waitFor(r.t, func() bool { return r.questions() >= n })
	return r.proposal()
}

func (r *askRig) questions() int {
	n := 0
	for _, m := range r.tg.sentMessages() {
		if m.Markup != nil {
			n++
		}
	}
	return n
}

func (r *askRig) press(m sentMessage, data string) {
	r.tg.push(press(alice, aliceDM, m.MessageID, data))
}

// read waits until everything pushed has been read and acted on: the offset
// moves past an update only then.
func (r *askRig) read(id int64) {
	r.t.Helper()
	waitFor(r.t, func() bool {
		r.tg.mu.Lock()
		defer r.tg.mu.Unlock()
		return r.tg.offsets[len(r.tg.offsets)-1] > id
	})
}

func (r *askRig) lastEdit() sentMessage {
	r.t.Helper()
	edits := r.tg.editedMessages()
	if len(edits) == 0 {
		r.t.Fatal("the message was not changed")
	}
	return edits[len(edits)-1]
}

// over checks that the phone says how it ended, with no buttons left.
func (r *askRig) over(says string) {
	r.t.Helper()
	m := r.lastEdit()
	if !strings.Contains(m.Text, says) || len(m.Markup.InlineKeyboard) != 0 {
		r.t.Errorf("want %q and no buttons, got %q %+v", says, m.Text, m.Markup)
	}
	if strings.Contains(m.Text, "Answer within") {
		r.t.Errorf("a question that is over still asks for an answer: %q", m.Text)
	}
}

func (r *askRig) state() askState {
	r.t.Helper()
	var st askState
	if err := json.Unmarshal([]byte(mustRead(r.t, filepath.Join(r.dir, askStateFile))), &st); err != nil {
		r.t.Fatal(err)
	}
	return st
}

func (r *askRig) decisions() string {
	var out []string
	for _, e := range r.entries() {
		out = append(out, string(e.Decision))
	}
	return strings.Join(out, " ")
}

func TestOnePressApprovesAWrite(t *testing.T) {
	r := newAskRig(t)
	r.onRequest(func(method string, _ http.ResponseWriter, _ *http.Request) bool {
		if method == "sendMessage" {
			// A process killed from here on has left both.
			if st := r.state(); st.Unapproved != 1 {
				t.Errorf("not counted before it was sent: %+v", st)
			}
			if got := r.decisions(); got != "proposed" {
				t.Errorf("not on record before it was sent: %q", got)
			}
		}
		return false
	})
	q := restart("plex")
	q.RunsOn, q.RanAt, q.Demo = "pi (192.168.0.4)", r.clock.Now().Add(-2*time.Minute), true
	res := ask(t, t.Context(), r.asker(), q)
	m, nonce := r.question(1)
	want := `🤖 An agent asks to run docker_restart

  name = "plex"
Restart a Docker container by name.

🖥 Runs on: pi (192.168.0.4), asked from macmini
🟡 Risk: write
👤 Asked by: "claude-ai 0.1.0" (not verified)
🔁 The same call ran at 13:58 UTC.
🧪 Demo: nothing real will change.

⏳ Answer within 5 minutes, by 14:05 UTC.`
	if m.Text != want || m.ChatID != alice {
		t.Errorf("sent to %d:\n%s", m.ChatID, m.Text)
	}
	r.press(m, "approve:"+nonce)
	ap := res.approved()

	if e := r.lastEntry(); r.decisions() != "proposed approved" || e.UserID != alice || e.UpdateID == 0 ||
		e.Tool != "docker_restart" || string(e.Args) != `{"name":"plex"}` || e.Client != "claude-ai 0.1.0" || e.Risk != "write" {
		t.Errorf("audited as %s, last %+v", r.decisions(), e)
	}
	if st := r.state(); st != (askState{}) {
		t.Errorf("an approval did not reset the count: %+v", st)
	}
	call, err := ap.Start()
	if err != nil || !reflect.DeepEqual(call, q.Call) {
		t.Errorf("handed over %+v, %v", call, err)
	}
	<-ap.shown
	r.over("Approved 14:00 UTC. Running now. If this line does not change, check homebutler actions.")
	ap.Finished("", nil)
	r.over("Approved 14:00 UTC. It ran.")
	ap.Finished("rolled_back", nil)
	r.over("It ended: rolled_back.")
	ap.Finished("what docker said", nil)
	r.over("It ran.")
	ap.Finished("", errors.New("docker said something"))
	r.over("Approved 14:00 UTC. ⚠️ It failed. The agent was told why.")

	// The random value is in the buttons and nowhere else.
	if audit := mustRead(t, r.audit); strings.Contains(audit+r.log.String()+m.Text, nonce) {
		t.Errorf("the buttons' value was written down:\n%s\n%s", audit, r.log.String())
	}
	assertNoToken(t, mustRead(t, r.audit))
}

func TestOnlyTheApproversPressOnThisQuestionCounts(t *testing.T) {
	r := newAskRig(t)
	res := ask(t, t.Context(), r.asker(), stop("vaultwarden"))
	m, nonce := r.question(1)

	inGroup := press(alice, group, m.MessageID, "confirm:"+nonce)
	asGroup := press(alice, aliceDM, m.MessageID, "confirm:"+nonce)
	asGroup.CallbackQuery.Message.Chat.Type = "group"
	noMessage := press(alice, aliceDM, m.MessageID, "confirm:"+nonce)
	noMessage.CallbackQuery.Message = nil
	notCounted := []tgUpdate{
		press(stranger, aliceDM, m.MessageID, "approve:"+nonce),
		press(stranger, stranger, m.MessageID, "approve:"+nonce),
		inGroup, asGroup, noMessage,
		press(alice, bobDM, m.MessageID, "approve:"+nonce),
		press(alice, aliceDM, m.MessageID+1, "approve:"+nonce),
		press(alice, aliceDM, m.MessageID, "approve:0123456789abcdef"),
		press(alice, aliceDM, m.MessageID, "approve:"),
		press(alice, aliceDM, m.MessageID, "approve"),
		press(alice, aliceDM, m.MessageID, nonce),
		press(alice, aliceDM, m.MessageID, "run:"+nonce),
		message(alice, aliceDM, "approve"),
	}
	var last int64
	for _, u := range notCounted {
		last = r.tg.push(u)
	}
	last = r.tg.pushRaw(last+1, json.RawMessage(fmt.Sprintf(`{"update_id":%d,"callback_query":"nonsense"}`, last+1)))
	r.tg.mu.Lock()
	r.tg.nextID = last
	r.tg.mu.Unlock()
	// Confirm first, on the right message with the right value, does nothing.
	last = r.tg.push(press(alice, aliceDM, m.MessageID, "confirm:"+nonce))
	r.read(last)
	if n := len(r.tg.editedMessages()); n != 0 {
		t.Fatalf("one of them counted: %+v", r.lastEdit())
	}

	// Approve asks for Confirm, however often it is pressed.
	r.press(m, "approve:"+nonce)
	last = r.tg.push(press(alice, aliceDM, m.MessageID, "approve:"+nonce))
	r.read(last)
	second := r.lastEdit()
	if n := len(r.tg.editedMessages()); n != 1 || !strings.Contains(second.Text, "press Confirm to run it") || !strings.Contains(second.Text, "Answer within") ||
		!strings.Contains(second.Text, "🔴 Risk: destructive") ||
		second.Markup.InlineKeyboard[0][0].Text != "Decline" || second.Markup.InlineKeyboard[0][1].Text != "Confirm" || second.Markup.InlineKeyboard[0][1].CallbackData != "confirm:"+nonce {
		t.Fatalf("%d edits, the last %+v %+v", n, second, second.Markup)
	}
	// The others count no more at the second step than at the first.
	for _, u := range notCounted {
		if u.CallbackQuery != nil {
			u.CallbackQuery.Data = strings.Replace(u.CallbackQuery.Data, "approve", "confirm", 1)
		}
		last = r.tg.push(u)
	}
	r.read(last)
	select {
	case <-res.done:
		t.Fatalf("ended: %v %v", res.ap, res.err)
	default:
	}
	if got := r.decisions(); got != "proposed" {
		t.Fatalf("on record: %s", got)
	}
	r.press(m, "confirm:"+nonce)
	if call, err := res.approved().Start(); err != nil || call.Tool != "docker_stop" {
		t.Errorf("%+v %v", call, err)
	}
	for _, a := range r.tg.callbackAnswers() {
		if a["callback_query_id"] != "cb" {
			t.Errorf("answered %+v", a)
		}
	}
}

// A press is used up with its question: the same one again, or on a server
// that serves everything twice, does nothing to the next.
func TestAPressIsNotUsedTwice(t *testing.T) {
	r := newAskRig(t)
	a := r.asker()
	first := ask(t, t.Context(), a, restart("plex"))
	m, nonce := r.question(1)
	r.press(m, "approve:"+nonce)
	ap := first.approved()
	if _, err := ap.Start(); err != nil {
		t.Fatal(err)
	}
	if call, err := ap.Start(); err == nil || call.Tool != "" {
		t.Errorf("one approval started twice: %+v", call)
	}

	r.tg.mu.Lock()
	r.tg.replay = true
	r.tg.mu.Unlock()
	next := ask(t, t.Context(), a, restart("plex"))
	m2, nonce2 := r.question(2)
	if nonce2 == nonce {
		t.Fatal("two questions have one value")
	}
	r.press(m, "approve:"+nonce)
	r.press(m2, "approve:"+nonce)
	r.press(m, "approve:"+nonce2)
	waitFor(t, func() bool { return len(r.tg.callbackAnswers()) > 6 })
	r.press(m2, "decline:"+nonce2)
	next.not(AskDeclined, "")
	r.over("Declined 14:00 UTC. Nothing was run.")
}

func TestWhatRunsIsWhatWasShown(t *testing.T) {
	r := newAskRig(t)
	q := Question{Call: mcp.Call{Tool: "backup_create", Risk: capability.RiskWrite,
		Args: map[string]any{"to": "/srv/a", "exclude": []any{"/srv/b"}}}}
	res := ask(t, t.Context(), r.asker(), q)
	m, nonce := r.question(1)
	q.Call.Args["to"] = "/etc"
	q.Call.Args["exclude"].([]any)[0] = "/etc"
	r.press(m, "approve:"+nonce)
	call, err := res.approved().Start()
	if err != nil || !reflect.DeepEqual(call.Args, map[string]any{"to": "/srv/a", "exclude": []any{"/srv/b"}}) {
		t.Errorf("%+v %v", call, err)
	}
}

func TestACallThatCannotBeShownIsNotAsked(t *testing.T) {
	r := newAskRig(t)
	for name, reason := range map[string]string{
		"a\u202eb":                 `argument "name": the request contains control`,
		strings.Repeat("a", 1<<10): "longer than a proposal can show in full",
	} {
		ask(t, t.Context(), r.asker(), stop(name)).not(AskRefused, reason)
	}
	bad := stop("web")
	bad.Call.Args["name"] = func() {}
	ask(t, t.Context(), r.asker(), bad).not(AskRefused, "cannot be shown")
	if n := len(r.tg.sentMessages()); n != 0 {
		t.Errorf("%d messages", n)
	}
	if _, err := os.Stat(r.dir); err == nil {
		t.Error("a call that is not asked about left files")
	}
}

// Everything that fails ends in the call not running, says why without the
// token, and does not count when no phone can have rung.
func TestAskingFailsClosed(t *testing.T) {
	const (
		rang    = true
		notRang = false
	)
	file := func(name string) func(r *askRig) {
		return func(r *askRig) {
			if err := os.MkdirAll(filepath.Join(r.dir, name), 0o700); err != nil {
				r.t.Fatal(err)
			}
		}
	}
	refusal := func(method string, code int, description string, retryAfter int) askHook {
		return func(m string, w http.ResponseWriter, _ *http.Request) bool {
			return m == method && refuse(w, code, description, retryAfter)
		}
	}
	answers := func(method string, code int, description string, retryAfter int) func(r *askRig) {
		return func(r *askRig) { r.onRequest(refusal(method, code, description, retryAfter)) }
	}
	later := func(code int, description string) func(r *askRig) askHook {
		return func(*askRig) askHook { return refusal("getUpdates", code, description, 0) }
	}
	for _, c := range []struct {
		what   string
		before func(r *askRig)         // breaks it before the question
		after  func(r *askRig) askHook // or once it is on the phone, before Approve
		rang   bool
		reason string
		audit  string
	}{
		{"401", answers("getUpdates", 401, "Unauthorized", 0), nil, notRang, "does not recognise mcp.approval.bot_token", ""},
		{"404", answers("getUpdates", 404, "Not Found", 0), nil, notRang, "does not recognise mcp.approval.bot_token", ""},
		{"a webhook", answers("getUpdates", 409, "Conflict: can't use getUpdates method while webhook is active", 0), nil,
			notRang, "mcp.approval.bot_token has to be a bot that nothing else uses", ""},
		{"429 before", answers("getUpdates", 429, "Too Many Requests: retry after 30", 30), nil, notRang, "retry after 30", ""},
		{"blocked", answers("sendMessage", 403, "Forbidden: bot was blocked by the user", 0), nil, notRang, "press Start, or mcp.approval.approver is not their user ID", "proposed refused"},
		{"never started", answers("sendMessage", 400, "Bad Request: chat not found", 0), nil, notRang, "press Start, or mcp.approval.approver is not their user ID", "proposed refused"},
		{"429 on sending", answers("sendMessage", 429, "Too Many Requests: retry after 30", 30), nil, notRang, "retry after 30", "proposed refused"},
		{"an error that quotes the token", answers("getUpdates", 400, "bad path /bot"+testToken, 0), nil, notRang, "[bot token]", ""},

		{"the lock", file(askLockFile), nil, notRang, askLockFile, ""},
		{"the state", file(askStateFile), nil, notRang, askStateFile, ""},
		{"the audit file", file(askAuditFile), nil, notRang, askAuditFile, ""},
		{"a state that is not one", func(r *askRig) {
			file("")(r)
			if err := os.WriteFile(filepath.Join(r.dir, askStateFile), []byte("nonsense"), 0o600); err != nil {
				r.t.Fatal(err)
			}
		}, nil, notRang, "is not a count of questions", ""},

		{"401 later", nil, later(401, "Unauthorized"), rang, "does not recognise mcp.approval.bot_token", "proposed refused"},
		{"another reader", nil, later(409, "Conflict: terminated by other getUpdates request"), rang,
			"has to be a bot that nothing else uses", "proposed refused"},
		{"no network", nil, func(r *askRig) askHook {
			return func(method string, w http.ResponseWriter, _ *http.Request) bool {
				if method != "getUpdates" {
					return false
				}
				r.advance(20 * time.Second)
				conn, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					_ = conn.Close()
				}
				return true
			}
		}, rang, "the owner's answer could not be read", "proposed refused"},
		{"the audit file later", nil, func(r *askRig) askHook { r.breakAudit(); return nil }, rang, "the owner's approval could not be recorded", ""},
	} {
		t.Run(c.what, func(t *testing.T) {
			r := newAskRig(t)
			if c.before != nil {
				c.before(r)
			}
			res := ask(t, t.Context(), r.asker(), restart("plex"))
			if c.after != nil {
				m, nonce := r.question(1)
				if hook := c.after(r); hook == nil {
					r.press(m, "approve:"+nonce)
				} else {
					// Pressed only once the hook is in the way: a poll that got
					// past it earlier would read the press.
					var once sync.Once
					r.onRequest(func(method string, w http.ResponseWriter, req *http.Request) bool {
						if method == "getUpdates" {
							once.Do(func() { r.press(m, "approve:"+nonce) })
						}
						return hook(method, w, req)
					})
				}
			}
			res.not(AskUnavailable, c.reason)
			if got := r.questions() > 0; got != c.rang {
				t.Errorf("rang: %v", got)
			}
			if st, err := r.asker().readState(); err == nil && (st.Unapproved == 1) != c.rang {
				t.Errorf("rang %v, and the count is %+v", c.rang, st)
			}
			if c.rang {
				r.over("Nothing was run: ")
				assertNoToken(t, r.lastEdit().HTML)
			}
			if c.audit != "" {
				if got := r.decisions(); got != c.audit {
					t.Errorf("on record: %s", got)
				}
				assertNoToken(t, mustRead(t, r.audit))
			}
			// Nothing is left behind that stops the next question.
			r.onRequest(nil)
			if c.what == "the audit file later" {
				r.fixAudit()
			}
			if c.before == nil || c.reason[0] == '[' {
				n := r.questions()
				again := ask(t, t.Context(), r.asker(), restart("plex"))
				m, nonce := r.question(n + 1)
				r.press(m, "approve:"+nonce)
				again.approved()
			}
		})
	}
}

// The audit file opens and takes nothing, as on a full disk.
func TestNothingIsAskedWithoutARecord(t *testing.T) {
	r := newAskRig(t)
	// Full, and what it would be renamed over cannot be replaced.
	if err := os.MkdirAll(filepath.Join(r.audit+".1", "in the way"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.audit, make([]byte, defaultAuditMaxBytes), 0o600); err != nil {
		t.Fatal(err)
	}
	ask(t, t.Context(), r.asker(), restart("web")).not(AskUnavailable, "audit log")
	if st := r.state(); len(r.tg.sentMessages()) != 0 || st.Unapproved != 0 {
		t.Errorf("%d messages, %+v", len(r.tg.sentMessages()), st)
	}
}

// A server that answers at once, with nothing or with the same update again,
// is not asked again at once.
func TestAServerThatDoesNotHoldThePollIsNotFlooded(t *testing.T) {
	for _, replay := range []bool{false, true} {
		r := newAskRig(t)
		r.tg.mu.Lock()
		r.tg.replay = replay
		r.tg.mu.Unlock()
		r.tg.push(press(stranger, stranger, 1, "approve:x"))
		a := r.asker()
		a.retry = 50 * time.Millisecond
		ctx, cancel := context.WithCancel(t.Context())
		res := ask(t, ctx, a, restart("web"))
		r.question(1)
		time.Sleep(300 * time.Millisecond)
		cancel()
		res.not(AskWithdrawn, "")
		r.tg.mu.Lock()
		n := len(r.tg.offsets)
		r.tg.mu.Unlock()
		if n > 15 {
			t.Errorf("replay %v: %d polls in 0.3 seconds", replay, n)
		}
	}
}

// The record has to be on disk, and not only written, before the call can run.
func TestAnApprovalIsSyncedFirst(t *testing.T) {
	r := newAskRig(t)
	a := r.asker()
	synced := ""
	a.syncAudit = func(f *os.File) error { synced = r.decisions(); return errors.New("no space left on device") }
	res := ask(t, t.Context(), a, restart("plex"))
	m, nonce := r.question(1)
	r.press(m, "approve:"+nonce)
	res.not(AskUnavailable, "no space left on device")
	if synced != "proposed approved" {
		t.Errorf("synced after %q", synced)
	}
}

// The network fails and comes back, and one 409 is what an older poll leaves.
func TestAShortFailureDoesNotEndTheQuestion(t *testing.T) {
	r := newAskRig(t)
	res := ask(t, t.Context(), r.asker(), restart("plex"))
	m, nonce := r.question(1)
	var mu sync.Mutex
	codes, limited, resumed := []int{409, 0, 409, 502, 429}, time.Time{}, time.Time{}
	r.onRequest(func(method string, w http.ResponseWriter, _ *http.Request) bool {
		if method != "getUpdates" {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		if len(codes) == 0 {
			if resumed.IsZero() {
				resumed = time.Now()
			}
			return false
		}
		code := codes[0]
		if codes = codes[1:]; code == 0 {
			return false
		}
		if code == 429 {
			limited = time.Now()
			return refuse(w, code, "Too Many Requests", 1)
		}
		return refuse(w, code, "no", 0)
	})
	waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return !resumed.IsZero() })
	r.press(m, "approve:"+nonce)
	res.approved()
	if d := resumed.Sub(limited); d < time.Second {
		t.Errorf("asked again %s after being told to wait a second", d)
	}
}

func TestAQuestionExpiresByEitherClock(t *testing.T) {
	for what, pass := range map[string]func(r *askRig){
		"the computer slept, or the clock was set forward": func(r *askRig) { r.clock.Advance(answerWithin) },
		"the clock was set back": func(r *askRig) {
			r.clock.Advance(-24 * time.Hour)
			r.mu.Lock()
			r.mono += answerWithin
			r.mu.Unlock()
		},
	} {
		t.Run(what, func(t *testing.T) {
			r := newAskRig(t)
			res := ask(t, t.Context(), r.asker(), stop("web"))
			m, nonce := r.question(1)
			r.press(m, "approve:"+nonce)
			waitFor(t, func() bool { return len(r.tg.editedMessages()) == 1 })
			// Telegram had the second press in time, and hands it over late.
			var once sync.Once
			r.onRequest(func(method string, w http.ResponseWriter, req *http.Request) bool {
				if method != "getUpdates" {
					return false
				}
				once.Do(func() {
					r.press(m, "confirm:"+nonce)
					pass(r)
				})
				return false
			})
			res.not(AskExpired, "")
			r.over("Expired. Nothing was run.")
			if got := r.decisions(); got != "proposed expired" {
				t.Errorf("on record: %s", got)
			}
		})
	}

	t.Run("not a moment early", func(t *testing.T) {
		r := newAskRig(t)
		res := ask(t, t.Context(), r.asker(), restart("web"))
		m, nonce := r.question(1)
		r.advance(answerWithin - time.Second)
		r.press(m, "approve:"+nonce)
		res.approved()
	})
}

func TestAnApprovalDoesNotStartLate(t *testing.T) {
	for _, late := range []bool{false, true} {
		r := newAskRig(t)
		res := ask(t, t.Context(), r.asker(), restart("plex"))
		m, nonce := r.question(1)
		r.press(m, "approve:"+nonce)
		ap := res.approved()
		r.clock.Advance(startWithin - time.Second)
		if late {
			r.clock.Advance(time.Second)
		}
		call, err := ap.Start()
		if (err != nil) != late || (call.Tool == "") != late {
			t.Errorf("late %v: %+v %v", late, call, err)
		}
		if late {
			ap.Finished("", nil)
			r.over("It could not start within 1 minute, so nothing was run.")
			if _, err := ap.Start(); err == nil {
				t.Error("started at the second try")
			}
		}
	}
}

// The message went out and its answer was lost. Its buttons cannot count, so
// the phone is told that, and the question counts as one asked.
func TestAQuestionThatMayHaveBeenSent(t *testing.T) {
	for what, answer := range map[string]func(w http.ResponseWriter){
		"a gateway's page": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, "<html>bad gateway</html>")
		},
		"Telegram's own failure": func(w http.ResponseWriter) { refuse(w, 500, "Internal Server Error", 0) },
		"no message in it":       func(w http.ResponseWriter) { ok(w, true) },
		"a closed connection": func(w http.ResponseWriter) {
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
		},
	} {
		t.Run(what, func(t *testing.T) { questionMayHaveBeenSent(t, answer) })
	}
}

func questionMayHaveBeenSent(t *testing.T, answer func(w http.ResponseWriter)) {
	r := newAskRig(t)
	a := r.asker()
	var lost atomicOnce
	r.onRequest(func(method string, w http.ResponseWriter, req *http.Request) bool {
		if method != "sendMessage" || !lost.first() {
			return false
		}
		r.tg.serve(httptest.NewRecorder(), req)
		answer(w)
		return true
	})
	res := ask(t, t.Context(), a, restart("plex"))
	res.not(AskUnavailable, "it is not known whether the question reached the owner")
	sent := r.tg.sentMessages()
	if len(sent) != 2 || sent[1].Markup != nil ||
		sent[1].Text != "⚠️ An agent asked to run docker_restart. If the question is above, its buttons do nothing. Nothing was run." {
		t.Fatalf("%+v", sent)
	}
	if st := r.state(); st.Unapproved != 1 || r.decisions() != "proposed refused" {
		t.Errorf("%+v, %s", st, r.decisions())
	}
	dead, deadNonce := r.proposal()

	// Pressed while the next question is open, it says so and does nothing.
	next := ask(t, t.Context(), a, restart("plex"))
	m, nonce := r.question(2)
	r.press(dead, "approve:"+deadNonce)
	waitFor(t, func() bool { return len(r.tg.callbackAnswers()) == 1 })
	if got := r.tg.callbackAnswers()[0]["text"]; got != "This question is over. Its buttons do nothing." {
		t.Errorf("answered %q", got)
	}
	r.press(m, "decline:"+nonce)
	next.not(AskDeclined, "")
}

type atomicOnce struct {
	mu   sync.Mutex
	done bool
}

func (o *atomicOnce) first() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	was := o.done
	o.done = true
	return !was
}

// The edit that shows Confirm worked and its answer was lost: Confirm counts,
// and Approve on its own still does not.
func TestAConfirmationWhoseEditSeemedToFail(t *testing.T) {
	r := newAskRig(t)
	res := ask(t, t.Context(), r.asker(), stop("web"))
	m, nonce := r.question(1)
	r.onRequest(func(method string, w http.ResponseWriter, req *http.Request) bool {
		return method == "editMessageText" && refuse(w, 502, "Bad Gateway", 0)
	})
	r.press(m, "approve:"+nonce)
	last := r.tg.push(press(alice, aliceDM, m.MessageID, "approve:"+nonce))
	r.read(last)
	if n := len(r.tg.callbackAnswers()); n != 2 {
		t.Fatalf("%d answers", n)
	}
	r.press(m, "confirm:"+nonce)
	res.approved()
}

// The buttons are taken away even when Telegram asks to wait first.
func TestTheLastEditIsTriedAgain(t *testing.T) {
	r := newAskRig(t)
	res := ask(t, t.Context(), r.asker(), restart("web"))
	m, nonce := r.question(1)
	var limited atomicOnce
	r.onRequest(func(method string, w http.ResponseWriter, _ *http.Request) bool {
		return method == "editMessageText" && limited.first() && refuse(w, 429, "Too Many Requests", 1)
	})
	r.press(m, "decline:"+nonce)
	res.not(AskDeclined, "")
	r.over("Declined 14:00 UTC. Nothing was run.")
}

func TestOneQuestionAtATime(t *testing.T) {
	r := newAskRig(t)
	a, b := r.asker(), r.asker() // two opens of a file conflict as two processes do
	first := ask(t, t.Context(), a, restart("one"))
	m, nonce := r.question(1)

	ctx, cancel := context.WithCancel(t.Context())
	gone := ask(t, ctx, b, restart("gone"))
	waitFor(t, func() bool { return b.waiting.Load() == 1 })
	cancel()
	gone.not(AskWithdrawn, "")

	var line []*asked
	for i := range maxWaiting {
		line = append(line, ask(t, t.Context(), b, restart(fmt.Sprintf("w%d", i))))
	}
	waitFor(t, func() bool { return b.waiting.Load() == maxWaiting })
	ask(t, t.Context(), b, restart("many")).not(AskBusy, "more calls are waiting")
	if n := r.questions(); n != 1 {
		t.Fatalf("%d questions are open", n)
	}

	r.press(m, "approve:"+nonce)
	first.approved()
	m, nonce = r.question(2) // one of the five
	r.advance(turnWithin)
	busy := 0
	for _, w := range line {
		select {
		case <-w.done:
		case <-time.After(200 * time.Millisecond):
			continue
		}
		w.not(AskBusy, "another question is on the owner's phone")
		busy++
	}
	if busy != maxWaiting-1 || r.questions() != 2 || b.waiting.Load() != 0 {
		t.Errorf("%d busy, %d questions, %d still in line", busy, r.questions(), b.waiting.Load())
	}
	r.press(m, "decline:"+nonce)
	for _, w := range line {
		w.ended()
	}
}

func TestThreeWithoutAnApprovePauseEveryProcess(t *testing.T) {
	r := newAskRig(t)
	a, b := r.asker(), r.asker()
	decline := func(from *Asker, n int) {
		t.Helper()
		res := ask(t, t.Context(), from, restart("web"))
		m, nonce := r.question(n)
		r.press(m, "decline:"+nonce)
		res.not(AskDeclined, "")
	}
	decline(a, 1)
	decline(b, 2)
	res := ask(t, t.Context(), a, restart("web"))
	m, nonce := r.question(3)
	r.press(m, "approve:"+nonce) // in between, one Approve starts the count again
	res.approved()

	decline(a, 4)
	decline(b, 5)
	r.over("Declined 14:00 UTC. Nothing was run.")
	res = ask(t, t.Context(), a, restart("web"))
	r.question(6)
	r.advance(answerWithin)
	res.not(AskExpired, "")
	r.over("Expired. Nothing was run. That was 3 in a row without an Approve, so nothing more is asked until 14:20 UTC.")

	r.advance(pauseFor - time.Second)
	for _, asker := range []*Asker{a, b} {
		no := ask(t, t.Context(), asker, restart("web")).not(AskBusy, "3 questions in a row are counted as not approved, so nothing is asked until 14:20 UTC")
		if !no.Until.Equal(time.Date(2026, 12, 22, 14, 20, 0, 0, time.UTC)) {
			t.Errorf("until %s", no.Until)
		}
	}
	if n := r.questions(); n != 6 {
		t.Fatalf("asked during the pause: %d", n)
	}
	r.advance(time.Second)
	decline(b, 7)
	if st := r.state(); st.Unapproved != 1 {
		t.Errorf("after the pause: %+v", st)
	}
}

// A pause written while the clock was years ahead does not last for years.
func TestAPauseFromAWrongClockEnds(t *testing.T) {
	r := newAskRig(t)
	a := r.asker()
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := a.saveState(askState{Unapproved: 3, PausedUntil: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	ask(t, t.Context(), a, restart("web")).not(AskBusy, "until")
	r.advance(pauseFor)
	res := ask(t, t.Context(), a, restart("web"))
	m, nonce := r.question(1)
	r.press(m, "approve:"+nonce)
	res.approved()
}

func TestAQuestionIsWithdrawnWithItsCaller(t *testing.T) {
	r := newAskRig(t)
	ctx, cancel := context.WithCancel(t.Context())
	a := r.asker()
	a.poll = 8 * time.Second // Telegram is holding a poll when it happens
	res := ask(t, ctx, a, restart("web"))
	r.question(1)
	waitFor(t, func() bool { return r.longPolls() == 1 })
	began := time.Now()
	cancel()
	res.not(AskWithdrawn, "")
	if d := time.Since(began); d > 4*time.Second {
		t.Errorf("held on for %s", d)
	}
	r.over("The program that asked has stopped. Nothing was run.")
	if st := r.state(); r.decisions() != "proposed withdrawn" || st.Unapproved != 1 {
		t.Errorf("%s, %+v", r.decisions(), st)
	}
}

// The caller goes away while a batch with the Approve in it is being handled.
func TestAnApproveAfterTheCallerLeftDoesNotCount(t *testing.T) {
	r := newAskRig(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	res := ask(t, ctx, r.asker(), restart("web"))
	m, nonce := r.question(1)
	var once sync.Once
	r.onRequest(func(method string, _ http.ResponseWriter, _ *http.Request) bool {
		switch method {
		case "getUpdates":
			once.Do(func() {
				r.press(m, "approve:of-another-question")
				r.press(m, "approve:"+nonce)
			})
		case "answerCallbackQuery":
			cancel()
		}
		return false
	})
	res.not(AskWithdrawn, "")
	if got := r.decisions(); got != "proposed withdrawn" {
		t.Errorf("on record: %s", got)
	}
}

const askHelperEnv = "HOMEBUTLER_TEST_ASK"

// TestAskHelper is another process, asking the parent's fake until it is
// killed.
func TestAskHelper(t *testing.T) {
	url, dir, ok := strings.Cut(os.Getenv(askHelperEnv), " ")
	if !ok {
		t.Skip("only for TestAKilledProcess")
	}
	a, err := NewAsker(AskOptions{Token: testToken, APIURL: url, Approver: alice, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.Ask(t.Context(), restart("web"))
	t.Fatal("answered: ", err)
}

// The question of a killed process counts, and the lock it held is free.
func TestAKilledProcess(t *testing.T) {
	r := newAskRig(t)
	r.clock.now = time.Now()
	a := r.asker()
	for n := 1; n <= maxUnapproved; n++ {
		cmd := exec.Command(os.Args[0], "-test.run=^TestAskHelper$")
		cmd.Env = append(os.Environ(), askHelperEnv+"="+r.url+" "+r.dir)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		r.question(n)
		if n == 1 {
			// While it lives, nothing else is asked.
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			ask(t, ctx, a, restart("other")).not(AskWithdrawn, "")
			cancel()
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if st := r.state(); st.Unapproved != n || r.questions() != n {
			t.Fatalf("after %d killed: %+v, %d questions", n, st, r.questions())
		}
	}
	ask(t, t.Context(), a, restart("other")).not(AskBusy, "3 questions in a row")
	r.advance(answerWithin + pauseFor)
	res := ask(t, t.Context(), a, restart("other"))
	m, nonce := r.question(maxUnapproved + 1)
	r.press(m, "approve:"+nonce)
	res.approved()
}

func TestTheApprovalFilesAreNotLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating a symlink needs a privilege on Windows")
	}
	for _, name := range []string{askLockFile, askStateFile, askAuditFile} {
		for _, dangling := range []bool{false, true} {
			r := newAskRig(t)
			if err := os.MkdirAll(r.dir, 0o700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(t.TempDir(), "elsewhere")
			if !dangling {
				if err := os.WriteFile(target, []byte(`{"unapproved":0}`), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(target, filepath.Join(r.dir, name)); err != nil {
				t.Fatal(err)
			}
			ask(t, t.Context(), r.asker(), restart("web")).not(AskUnavailable, "is a symbolic link")
			if len(r.tg.sentMessages()) != 0 {
				t.Errorf("%s: asked", name)
			}
			info, err := os.Stat(target)
			if dangling != (err != nil) {
				t.Errorf("%s: %v", name, err)
			}
			if err == nil && (mustRead(t, target) != `{"unapproved":0}` || info.Mode().Perm() != 0o644) {
				t.Errorf("%s: what the link names was changed", name)
			}
		}
	}
}

// What sudo or another account leaves here cannot be opened, or the directory
// cannot be written, and that is a reason not to ask.
func TestApprovalFilesThatAreNotOurs(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a file this user cannot open")
	}
	for _, name := range []string{askLockFile, askStateFile, askAuditFile, "."} {
		r := newAskRig(t)
		if err := os.MkdirAll(r.dir, 0o700); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0)
		if name == "." {
			mode = 0o500
			for _, f := range []string{askLockFile, askAuditFile} {
				if err := os.WriteFile(filepath.Join(r.dir, f), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
		} else if err := os.WriteFile(filepath.Join(r.dir, name), []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(r.dir, name)
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o700) })
		ask(t, t.Context(), r.asker(), restart("web")).not(AskUnavailable, "permission denied")
		if len(r.tg.sentMessages()) != 0 {
			t.Errorf("%s: asked", name)
		}
	}
}

func TestTheApprovalAuditFileRotates(t *testing.T) {
	r := newAskRig(t)
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.audit, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(r.audit, defaultAuditMaxBytes); err != nil {
		t.Fatal(err)
	}
	res := ask(t, t.Context(), r.asker(), restart("web"))
	m, nonce := r.question(1)
	r.press(m, "approve:"+nonce)
	res.approved()
	if got := r.decisions(); got != "proposed approved" {
		t.Errorf("in the new file: %s", got)
	}
}

// The longest question, with both ends of a destructive one, fits a message.
// The fake refuses one that does not.
func TestTheLongestQuestionIsShownWhole(t *testing.T) {
	r := newAskRig(t)
	long := strings.Repeat("&<>\"", 300)
	q := Question{Client: long, RunsOn: long, RanAt: r.clock.Now(), Demo: true, Call: mcp.Call{
		Tool: "install_update", Risk: capability.RiskDestructive, Args: map[string]any{"app": strings.Repeat("a", maxArgsBytes-len(`{"app":""}`))},
	}}
	a := r.asker()
	a.host = long
	res := ask(t, t.Context(), a, q)
	m, nonce := r.question(1)
	if !strings.Contains(m.Text, q.Call.Args["app"].(string)) || strings.Contains(m.Text, truncatedNote) {
		t.Errorf("cut: %s", m.Text)
	}
	if n := strings.Count(m.Text, "\n"); n != 11 {
		t.Errorf("%d lines:\n%s", n+1, m.Text)
	}
	r.press(m, "approve:"+nonce)
	r.press(m, "decline:"+nonce)
	res.not(AskDeclined, "")
}

func TestNewAskerNeedsATokenAndAPerson(t *testing.T) {
	good := AskOptions{Token: testToken, Approver: alice, Dir: t.TempDir()}
	for _, c := range []struct {
		change func(*AskOptions)
		says   string
	}{
		{func(o *AskOptions) { o.Token = "" }, "mcp.approval.bot_token"},
		{func(o *AskOptions) { o.Token = "123456:AAH secret" + testToken }, "mcp.approval.bot_token is not a bot token"},
		{func(o *AskOptions) { o.Token = testToken + "\n" }, "mcp.approval.bot_token is not a bot token"},
		{func(o *AskOptions) { o.Token = "changeme" }, "mcp.approval.bot_token is not a bot token"},
		{func(o *AskOptions) { o.Approver = 0 }, "mcp.approval.approver"},
		{func(o *AskOptions) { o.Approver = group }, "mcp.approval.approver"},
		{func(o *AskOptions) { o.Dir = "" }, "directory"},
	} {
		o := good
		c.change(&o)
		if _, err := NewAsker(o); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("want an error naming %s, got %v", c.says, err)
		} else {
			assertNoToken(t, err.Error())
		}
	}
	if _, err := NewAsker(good); err != nil {
		t.Error(err)
	}
}

// inOneBatch makes Telegram hand over all of these at once, as it does after
// polls that failed.
func (r *askRig) inOneBatch(m sentMessage, data ...string) {
	var once sync.Once
	r.onRequest(func(method string, _ http.ResponseWriter, _ *http.Request) bool {
		if method == "getUpdates" {
			once.Do(func() {
				for _, d := range data {
					r.press(m, d)
				}
			})
		}
		return false
	})
}

// Both were pressed before either was read. The person changed their mind, and
// the call has not run.
func TestADeclineBesideAnApproveWins(t *testing.T) {
	for _, c := range []struct {
		q    Question
		data []string
	}{
		{restart("plex"), []string{"approve:", "decline:"}},
		{restart("plex"), []string{"decline:", "approve:"}},
		{stop("plex"), []string{"approve:", "confirm:", "decline:"}},
	} {
		r := newAskRig(t)
		res := ask(t, t.Context(), r.asker(), c.q)
		m, nonce := r.question(1)
		for i := range c.data {
			c.data[i] += nonce
		}
		r.inOneBatch(m, c.data...)
		res.not(AskDeclined, "")
		r.over("Declined 14:00 UTC. Nothing was run.")
		if got := r.decisions(); got != "proposed declined" {
			t.Errorf("%v: on record: %s", c.data, got)
		}
	}

	// Only one that counts does.
	r := newAskRig(t)
	res := ask(t, t.Context(), r.asker(), restart("plex"))
	m, nonce := r.question(1)
	var once sync.Once
	r.onRequest(func(method string, _ http.ResponseWriter, _ *http.Request) bool {
		if method == "getUpdates" {
			once.Do(func() {
				r.press(m, "approve:"+nonce)
				r.press(m, "decline:of-another-question")
				r.tg.push(press(alice, aliceDM, m.MessageID+1, "decline:"+nonce))
				r.tg.push(press(alice, group, m.MessageID, "decline:"+nonce))
				r.tg.push(press(stranger, aliceDM, m.MessageID, "decline:"+nonce))
			})
		}
		return false
	})
	res.approved()
}

// A second reader that takes some of the polls may have taken the answer.
func TestAQuestionSomethingElseReadIsNotCalledExpired(t *testing.T) {
	r := newAskRig(t)
	polls := 0 // the asker polls one at a time
	r.onRequest(func(method string, w http.ResponseWriter, _ *http.Request) bool {
		if method != "getUpdates" || r.questions() == 0 {
			return false
		}
		r.advance(20 * time.Second)
		polls++
		return polls%2 == 0 && refuse(w, 409, "Conflict: terminated by other getUpdates request", 0)
	})
	ask(t, t.Context(), r.asker(), restart("plex")).not(AskUnavailable, "mcp.approval.bot_token has to be a bot that nothing else uses")
	r.over("Nothing was run: ")
}

// Only a call that says it is a write is approved by one press.
func TestEveryRiskButWriteTakesTwoPresses(t *testing.T) {
	for _, risk := range []capability.Risk{"", "read", "Write", "write ", "unheard of", capability.RiskDestructive} {
		r := newAskRig(t)
		q := restart("plex")
		q.Call.Risk = risk
		res := ask(t, t.Context(), r.asker(), q)
		m, nonce := r.question(1)
		r.press(m, "approve:"+nonce)
		r.read(r.tg.push(press(alice, aliceDM, m.MessageID, "approve:"+nonce)))
		if got := r.decisions(); got != "proposed" {
			t.Fatalf("risk %q: %s after Approve alone", risk, got)
		}
		r.press(m, "confirm:"+nonce)
		res.approved()
	}
}

// Approved while the directory takes no new file, as on a full disk. The count
// still starts again.
func TestAnApprovalResetsTheCountWithoutRoomForAFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory this user cannot write")
	}
	r := newAskRig(t)
	a := r.asker()
	for n := 1; n < maxUnapproved; n++ {
		res := ask(t, t.Context(), a, restart("web"))
		m, nonce := r.question(n)
		r.press(m, "decline:"+nonce)
		res.not(AskDeclined, "")
	}
	res := ask(t, t.Context(), a, restart("web"))
	m, nonce := r.question(maxUnapproved)
	t.Cleanup(func() { _ = os.Chmod(r.dir, 0o700) })
	if err := os.Chmod(r.dir, 0o500); err != nil {
		t.Fatal(err)
	}
	r.press(m, "approve:"+nonce)
	res.approved()
	if err := os.Chmod(r.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if st := r.state(); st != (askState{}) {
		t.Errorf("the count after an approval: %+v", st)
	}
	res = ask(t, t.Context(), a, restart("web"))
	m, nonce = r.question(maxUnapproved + 1)
	r.press(m, "decline:"+nonce)
	res.not(AskDeclined, "")
}

// The end of the third question cannot be written: the phone gives the time that
// is on file, which is the one that holds.
func TestThePauseThePhoneNamesIsTheOneThatHolds(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory this user cannot write")
	}
	r := newAskRig(t)
	a := r.asker()
	t.Cleanup(func() { _ = os.Chmod(r.dir, 0o700) })
	for n := 1; n <= maxUnapproved; n++ {
		res := ask(t, t.Context(), a, restart("web"))
		m, nonce := r.question(n)
		if n == maxUnapproved {
			if err := os.Chmod(r.dir, 0o500); err != nil {
				t.Fatal(err)
			}
		}
		r.press(m, "decline:"+nonce)
		res.not(AskDeclined, "")
	}
	r.over("so nothing more is asked until 14:20 UTC.")
	ask(t, t.Context(), a, restart("web")).not(AskBusy, "until 14:20 UTC")
}

// overwriteState changes a file only from what it is known to hold, and only to
// something that fits.
func TestOverwriteStateOnlyReplacesWhatItKnows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	for _, c := range []struct{ held, old, data, want string }{
		{"{\"n\":12}\n", `{"n":12}`, `{"n":0}`, "{\"n\":0} \n"},
		{"{\"n\":0} \n", `{"n":0}`, `{"n":1}`, "{\"n\":1} \n"},
		{"{\"n\":3}\n", `{"n":2}`, `{"n":0}`, ""},
		{"{\"n\":3}\n", `{"n":3}`, `{"n":10}`, ""},
	} {
		if err := os.WriteFile(path, []byte(c.held), 0o600); err != nil {
			t.Fatal(err)
		}
		err := overwriteState(path, []byte(c.old), []byte(c.data))
		if (err != nil) != (c.want == "") {
			t.Errorf("%q: %v", c.held, err)
		}
		if c.want == "" {
			c.want = c.held
		}
		if got := mustRead(t, path); got != c.want {
			t.Errorf("%q became %q", c.held, got)
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	link := path + ".link"
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := overwriteState(link, []byte(`{"n":3}`), []byte(`{"n":0}`)); err == nil {
		t.Error("wrote through a symbolic link")
	}
}

// An approval that did not become a run is never shown as one, whatever its
// caller does with it.
func TestAnApprovalThatDidNotRunIsNotCalledRun(t *testing.T) {
	approve := func(r *askRig) *Approval {
		res := ask(t, t.Context(), r.asker(), restart("plex"))
		m, nonce := r.question(1)
		r.press(m, "approve:"+nonce)
		return res.approved()
	}

	r := newAskRig(t)
	ap := approve(r)
	r.clock.Advance(-time.Hour)
	r.mu.Lock()
	r.mono += startWithin
	r.mu.Unlock()
	if _, err := ap.Start(); err == nil {
		t.Fatal("started late")
	}
	ap.Finished("", nil)
	r.over("Approved 14:00 UTC. ⚠️ It could not start within 1 minute, so nothing was run.")

	r = newAskRig(t)
	ap = approve(r)
	ap.Finished("", nil)
	r.over("Approved 14:00 UTC. ⚠️ It was not started, so nothing was run.")
	if call, err := ap.Start(); err == nil || call.Tool != "" {
		t.Errorf("started after the phone said that it was not: %+v", call)
	}
}

// Three declined: the pause counts from the last answer, and not from when the
// question could have ended.
func TestThePauseCountsFromTheAnswer(t *testing.T) {
	r := newAskRig(t)
	a := r.asker()
	for n := 1; n <= maxUnapproved; n++ {
		res := ask(t, t.Context(), a, restart("web"))
		m, nonce := r.question(n)
		if n == maxUnapproved {
			r.advance(time.Minute)
		}
		r.press(m, "decline:"+nonce)
		res.not(AskDeclined, "")
	}
	r.over("so nothing more is asked until 14:16 UTC.")
	r.advance(pauseFor - time.Second)
	no := ask(t, t.Context(), a, restart("web")).not(AskBusy, "until 14:16 UTC")
	if !no.Until.Equal(time.Date(2026, 12, 22, 14, 16, 0, 0, time.UTC)) {
		t.Errorf("until %s", no.Until)
	}
	r.advance(time.Second)
	res := ask(t, t.Context(), a, restart("web"))
	m, nonce := r.question(maxUnapproved + 1)
	r.press(m, "approve:"+nonce)
	res.approved()
}

// A proxy that quotes the request path with its colon escaped: the client's own
// redaction looks for the token as it is written.
func TestAnEscapedTokenIsHidden(t *testing.T) {
	quoted := "no such path /bot" + strings.Replace(testToken, ":", "%3A", 1) + "/x"
	for _, broken := range []string{"getUpdates", "sendMessage", "answerCallbackQuery"} {
		r := newAskRig(t)
		r.onRequest(func(method string, w http.ResponseWriter, _ *http.Request) bool {
			return method == broken && refuse(w, 400, quoted, 0)
		})
		res := ask(t, t.Context(), r.asker(), restart("plex"))
		if broken == "answerCallbackQuery" {
			m, nonce := r.question(1)
			r.press(m, "decline:"+nonce)
			res.not(AskDeclined, "")
			assertNoToken(t, r.log.String())
			if !strings.Contains(r.log.String(), "[bot token]") {
				t.Errorf("nothing was logged: %q", r.log.String())
			}
			continue
		}
		res.not(AskUnavailable, "[bot token]") // and not the token
		if broken == "sendMessage" {
			audit := mustRead(t, r.audit)
			assertNoToken(t, audit)
			if !strings.Contains(audit, "[bot token]") {
				t.Errorf("the reason is not on record: %s", audit)
			}
		}
	}
}
