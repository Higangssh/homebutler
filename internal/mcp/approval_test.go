package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/ledger"
)

// owner is an Approver whose answers a test gives.
type owner struct {
	mu    sync.Mutex
	asked []*askedOwner
	// always answers every question at once.
	always func(ApprovalQuestion) (Approval, error)
	// slowToLeave is how long Ask takes to return once it is withdrawn.
	slowToLeave time.Duration
}

type askedOwner struct {
	ApprovalQuestion
	answer chan func() (Approval, error)
}

func (o *owner) Ask(ctx context.Context, q ApprovalQuestion) (Approval, error) {
	a := &askedOwner{q, make(chan func() (Approval, error), 1)}
	o.mu.Lock()
	o.asked = append(o.asked, a)
	o.mu.Unlock()
	if o.always != nil {
		return o.always(q)
	}
	q.Opened(time.Now().Add(5 * time.Minute))
	select {
	case answer := <-a.answer:
		return answer()
	case <-ctx.Done():
		time.Sleep(o.slowToLeave)
		return nil, &NotApproved{Status: ApprovalUnavailable, Reason: "withdrawn"}
	}
}

func (o *owner) questions() []*askedOwner {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.asked)
}

// tapped is an approval good for a minute, as the real one is.
type tapped struct {
	call Call
	at   time.Time
	// refuses is what Start answers instead.
	refuses error
	// slow is how long Finished takes.
	slow time.Duration

	mu       sync.Mutex
	starts   int
	finished []string
}

func (a *tapped) Start() (Call, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.starts++
	switch {
	case a.refuses != nil:
		return Call{}, a.refuses
	case a.starts > 1:
		return Call{}, errors.New("used already")
	case time.Since(a.at) >= time.Minute:
		return Call{}, &NotApproved{Status: ApprovalUnavailable, Reason: "they approved it, but it could not start within 1 minute"}
	}
	return a.call, nil
}

func (a *tapped) Finished(status string, err error) {
	time.Sleep(a.slow)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.finished = append(a.finished, fmt.Sprintf("%s %v", status, err))
}

func (a *tapped) said() (starts int, finished string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.starts, strings.Join(a.finished, "; ")
}

// approve answers with one tap.
func (q *askedOwner) approve() *tapped {
	a := &tapped{call: q.Call, at: time.Now()}
	q.answer <- func() (Approval, error) { return a, nil }
	return a
}

func (q *askedOwner) refuse(status ApprovalStatus) {
	q.answer <- func() (Approval, error) { return nil, &NotApproved{Status: status, Reason: "a reason"} }
}

// client is an MCP client of a running server.
type client struct {
	t     *testing.T
	in    *io.PipeWriter
	ended chan error

	mu      sync.Mutex
	answers []answer
	broken  bool
	gone    io.Writer
}

type answer struct {
	ID     json.RawMessage `json:"id"`
	Error  *rpcError       `json:"error"`
	Result toolsCallResult `json:"result"`
}

func (a answer) text() string {
	if len(a.Result.Content) == 0 {
		return ""
	}
	return a.Result.Content[0].Text
}

func (a answer) status() ApprovalStatus {
	if a.Result.Meta.Approval == nil {
		return ""
	}
	return a.Result.Meta.Approval.Status
}

func (c *client) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gone != nil {
		return c.gone.Write(p)
	}
	if c.broken {
		return 0, errors.New("nobody reads this")
	}
	var a answer
	if err := json.Unmarshal(p, &a); err != nil {
		c.t.Errorf("not one answer a write: %q", p)
	}
	c.answers = append(c.answers, a)
	return len(p), nil
}

func connect(t *testing.T, s *Server, o *owner, from capability.Risk) *client {
	t.Helper()
	if err := s.SetApprover(o, from); err != nil {
		t.Fatal(err)
	}
	r, w := io.Pipe()
	c := &client{t: t, in: w, ended: make(chan error, 1)}
	s.in, s.out = r, c
	go func() { c.ended <- s.Run() }()
	t.Cleanup(func() { _ = w.Close() }) // for a test that failed
	return c
}

func (c *client) send(line string) {
	c.t.Helper()
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) call(id int, tool, args string) {
	c.t.Helper()
	c.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, tool, args))
}

func (c *client) cancel(id int) {
	c.t.Helper()
	c.send(fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":%d,"reason":"SdkError: Request timed out"}}`, id))
}

// got is every answer to id so far.
func (c *client) got(id int) []answer {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []answer
	for _, a := range c.answers {
		if string(a.ID) == fmt.Sprint(id) {
			out = append(out, a)
		}
	}
	return out
}

// answered waits for the one answer to id.
func (c *client) answered(id int) answer {
	c.t.Helper()
	for range 20000 {
		if got := c.got(id); len(got) > 0 {
			return got[0]
		}
		time.Sleep(time.Millisecond)
	}
	c.t.Fatalf("no answer to %d", id)
	return answer{}
}

// close ends the session and checks that nothing was answered twice.
func (c *client) close() error {
	c.t.Helper()
	_ = c.in.Close()
	return c.wait()
}

func (c *client) wait() error {
	c.t.Helper()
	var err error
	select {
	case err = <-c.ended:
	case <-time.After(5 * time.Minute):
		c.t.Fatal("the server did not end")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	seen := map[string]bool{}
	for _, a := range c.answers {
		if id := string(a.ID); id != "null" && seen[id] {
			c.t.Errorf("%s was answered twice", id)
		}
		seen[string(a.ID)] = true
	}
	return err
}

// pi is another server that counts what it is asked to run.
type pi struct {
	mu  sync.Mutex
	ran []string
	// slow holds the commands that begin with a word until the test lets go.
	slow map[string]chan struct{}
}

func (p *pi) commands() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.ran, "; ")
}

func (p *pi) server(t *testing.T) *Server {
	t.Helper()
	old := runRemote
	t.Cleanup(func() { runRemote = old })
	runRemote = func(srv *config.ServerConfig, args ...string) ([]byte, error) {
		p.mu.Lock()
		p.ran = append(p.ran, strings.Join(args[:len(args)-1], " "))
		hold := p.slow[args[0]]
		p.mu.Unlock()
		if hold != nil {
			<-hold
		}
		if args[len(args)-2] == "broken" {
			return nil, errors.New("no such container")
		}
		return []byte(`{"action":"restart","container":"web","status":"restarted"}`), nil
	}
	return NewServer(&config.Config{Servers: []config.ServerConfig{{Name: "pi", Host: "192.0.2.4"}}}, "test")
}

// inBubble runs a test on a clock that jumps ahead when everything waits. The
// signal package starts a goroutine for the whole process the first time it is
// used, which must not be one of the bubble.
func inBubble(t *testing.T, f func(*testing.T)) {
	t.Helper()
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGPIPE)
	signal.Stop(ch)
	synctest.Test(t, f)
}

const web = `{"name":"web","server":"pi"}`

// session is a client of a server that asks about writes, on a fake clock.
func session(t *testing.T, f func(t *testing.T, c *client, o *owner, p *pi)) {
	t.Helper()
	inBubble(t, func(t *testing.T) {
		p := &pi{slow: map[string]chan struct{}{}}
		o := &owner{}
		c := connect(t, p.server(t), o, capability.RiskWrite)
		f(t, c, o, p)
		if err := c.close(); err != nil {
			t.Errorf("Run: %v", err)
		}
	})
}

func (o *owner) only(t *testing.T) *askedOwner {
	t.Helper()
	synctest.Wait()
	if n := len(o.questions()); n != 1 {
		t.Fatalf("%d questions, want 1", n)
	}
	return o.questions()[0]
}

func (p *pi) want(t *testing.T, commands string) {
	t.Helper()
	synctest.Wait()
	if got := p.commands(); got != commands {
		t.Errorf("ran %q, want %q", got, commands)
	}
}

func (a answer) want(t *testing.T, status ApprovalStatus, text string) {
	t.Helper()
	if a.status() != status || !strings.Contains(a.text(), text) || a.Result.IsError != (status != ApprovalApproved) {
		t.Errorf("want %s with %q, got %s: %s", status, text, a.status(), a.text())
	}
}

// Whatever the owner did, short of approving it, no tool that asks does
// anything. Approved, it does it once and the ledger says so.
func TestNothingRunsWithoutApproval(t *testing.T) {
	used := func(q ApprovalQuestion, err error) *tapped {
		return &tapped{call: q.Call, at: time.Now(), refuses: err}
	}
	for _, c := range capability.Registry {
		name := c.Tool.Name
		if c.Risk == capability.RiskRead || name == "report" || name == "watch_check" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			s := harmless(t)
			args, _ := json.Marshal(actionArgs[name])
			var last *tapped
			o := &owner{}
			client := connect(t, s, o, capability.RiskWrite)
			for i, no := range []struct {
				status ApprovalStatus
				answer func(ApprovalQuestion) (Approval, error)
			}{
				{ApprovalDeclined, func(ApprovalQuestion) (Approval, error) {
					return nil, &NotApproved{Status: ApprovalDeclined}
				}},
				{ApprovalExpired, func(ApprovalQuestion) (Approval, error) {
					return nil, &NotApproved{Status: ApprovalExpired}
				}},
				{ApprovalBusy, func(ApprovalQuestion) (Approval, error) {
					return nil, &NotApproved{Status: ApprovalBusy}
				}},
				{ApprovalUnavailable, func(ApprovalQuestion) (Approval, error) {
					return nil, &NotApproved{Status: ApprovalUnavailable}
				}},
				// A mistake in an Approver is not an approval either.
				{ApprovalUnavailable, func(q ApprovalQuestion) (Approval, error) {
					return used(q, nil), &NotApproved{Status: ApprovalApproved}
				}},
				{ApprovalUnavailable, func(ApprovalQuestion) (Approval, error) { return nil, errors.New("no network") }},
				{ApprovalUnavailable, func(ApprovalQuestion) (Approval, error) { return nil, nil }},
				{ApprovalUnavailable, func(q ApprovalQuestion) (Approval, error) {
					last = used(q, errors.New("too late"))
					return last, nil
				}},
			} {
				o.always = no.answer
				client.call(i, name, string(args))
				client.answered(i).want(t, no.status, "Not run")
			}
			if got := recordedActions(t); len(got) != 0 {
				t.Fatalf("not approved, and did %+v", got)
			}
			if n := len(o.questions()); n != 8 {
				t.Errorf("%d questions, want 8", n)
			}

			o.always = func(q ApprovalQuestion) (Approval, error) { return used(q, nil), nil }
			client.call(100, name, string(args))
			// Some fail on a machine with nothing on it, which is an end too.
			if a := client.answered(100); a.status() != ApprovalApproved {
				t.Errorf("%s: %s", a.status(), a.text())
			}
			if got := recordedActions(t); len(got) != 1 || got[0].Tool != name || got[0].ApprovedBy != ledger.ApprovedOnTelegram {
				t.Errorf("approved once, and did %+v", got)
			}
			if err := client.close(); err != nil {
				t.Error(err)
			}
			if _, finished := last.said(); finished != " too late" {
				t.Errorf("an approval that did not start was told %q", finished)
			}
		})
	}
}

// The same call joins the question, then the run, and after that asks anew.
func TestOneApprovalRunsOnce(t *testing.T) {
	session(t, func(t *testing.T, c *client, o *owner, p *pi) {
		p.slow["docker"] = make(chan struct{})
		began := time.Now()
		c.call(1, "docker_restart", web)
		// The order of arguments and one that says nothing make no other call.
		c.call(2, "docker_restart", `{"server":"pi","name":"web"}`)
		c.call(3, "docker_stop", web)
		synctest.Wait()
		if n := len(o.questions()); n != 2 {
			t.Fatalf("%d questions, want one for each tool", n)
		}
		stop := slices.IndexFunc(o.questions(), func(q *askedOwner) bool { return q.Call.Tool == "docker_stop" })
		tap := o.questions()[1-stop].approve()
		p.want(t, "docker restart web")
		c.call(4, "docker_restart", web)
		synctest.Wait()
		if len(c.got(1))+len(c.got(4)) != 0 {
			t.Error("answered before it had run")
		}
		close(p.slow["docker"])
		for _, id := range []int{1, 2, 4} {
			c.answered(id).want(t, ApprovalApproved, `"status":"restarted"`)
		}
		p.want(t, "docker restart web")
		if starts, finished := tap.said(); starts != 1 || finished != "restarted <nil>" {
			t.Errorf("%d starts, and the owner was told %q", starts, finished)
		}

		c.call(5, "docker_restart", web)
		synctest.Wait()
		again := o.questions()[2]
		if len(o.questions()) != 3 || !again.RanAt.Equal(began) {
			t.Errorf("%d questions, the last says it ran at %v, want %v", len(o.questions()), again.RanAt, began)
		}
		again.refuse(ApprovalDeclined)
		c.answered(5).want(t, ApprovalDeclined, "the owner declined docker_restart on their phone. Do not try it again")
		p.want(t, "docker restart web")

		time.Sleep(keepFor)
		c.call(6, "docker_restart", web)
		synctest.Wait()
		if late := o.questions()[3]; !late.RanAt.IsZero() {
			t.Errorf("still says it ran at %v", late.RanAt)
		}
	})
}

func TestACallThatFailedIsToldSo(t *testing.T) {
	session(t, func(t *testing.T, c *client, o *owner, p *pi) {
		c.call(1, "docker_restart", `{"name":"broken","server":"pi"}`)
		tap := o.only(t).approve()
		a := c.answered(1)
		if a.status() != ApprovalApproved || !a.Result.IsError || a.text() != "no such container" {
			t.Errorf("%s: %s", a.status(), a.text())
		}
		synctest.Wait()
		if _, finished := tap.said(); finished != " no such container" {
			t.Errorf("the owner was told %q", finished)
		}
	})
}

// Two clients that give other names do not get each other's answers.
func TestAnotherClientsCallIsAnotherQuestion(t *testing.T) {
	session(t, func(t *testing.T, c *client, o *owner, p *pi) {
		for id, name := range []string{"one", "two"} {
			c.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/clientInfo":{"name":%q}},"name":"docker_restart","arguments":%s}}`,
				id, name, web))
		}
		synctest.Wait()
		var names []string
		for _, q := range o.questions() {
			names = append(names, q.Client)
		}
		slices.Sort(names)
		if !reflect.DeepEqual(names, []string{"one", "two"}) {
			t.Errorf("asked for %v", names)
		}
	})
}

// The question is what will run, and says where.
func TestWhatTheOwnerIsAsked(t *testing.T) {
	session(t, func(t *testing.T, c *client, o *owner, p *pi) {
		c.send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"clientInfo":{"name":"some-agent","version":"1.2"}}}`)
		c.call(2, "docker_restart", `{"name":"web","server":"pi","broadcast":null}`)
		if a := c.answered(2); a.status() != "" || a.text() != `tool "docker_restart" has no argument "broadcast"` {
			t.Errorf("%s: %s", a.status(), a.text())
		}
		c.call(3, "docker_restart", web)
		q := o.only(t)
		q.Opened = nil
		want := ApprovalQuestion{Client: "some-agent 1.2", RunsOn: "pi (192.0.2.4)",
			Call: Call{Tool: "docker_restart", Args: map[string]any{"name": "web", "server": "pi"}, Risk: capability.RiskWrite}}
		if !reflect.DeepEqual(q.ApprovalQuestion, want) {
			t.Errorf("asked %+v\nwant %+v", q.ApprovalQuestion, want)
		}
	})
	inBubble(t, func(t *testing.T) {
		o := &owner{}
		c := connect(t, NewServer(&config.Config{}, "test", true), o, capability.RiskWrite)
		c.call(1, "docker_stop", `{"name":"web","server":""}`)
		if q := o.only(t); !q.Demo || q.RunsOn != "" || len(q.Call.Args) != 1 {
			t.Errorf("asked %+v", q.ApprovalQuestion)
		}
		_ = c.close()
	})
}

// What could not run as it reads is refused before anybody's phone rings, and
// so is a call nobody could be told about.
func TestSomeCallsAreNotAskedAbout(t *testing.T) {
	session(t, func(t *testing.T, c *client, o *owner, p *pi) {
		c.call(1, "docker_restart", `{"name":["web"],"server":"pi"}`)
		if a := c.answered(1); !a.Result.IsError || !strings.Contains(a.text(), `"name" must be a string`) {
			t.Errorf("%s", a.text())
		}
		c.call(2, "no_such_tool", `{}`)
		if a := c.answered(2); a.text() != "unknown tool: no_such_tool" {
			t.Errorf("%s", a.text())
		}
		for _, id := range []string{"", `"id":null,`} {
			c.send(`{"jsonrpc":"2.0",` + id + `"method":"tools/call","params":{"name":"docker_restart","arguments":` + web + `}}`)
		}
		synctest.Wait()
		c.mu.Lock()
		refused := c.answers[2:]
		c.mu.Unlock()
		if len(refused) != 2 || refused[0].Error == nil || refused[1].Error == nil || refused[1].Error.Code != -32600 {
			t.Errorf("a call without an id: %+v", refused)
		}
		if n := len(o.questions()); n != 0 {
			t.Errorf("%d questions", n)
		}
		p.want(t, "")
	})
}

// A read that takes minutes, or the approved run, does not keep a held call or
// a ping waiting.
func TestAHeldCallIsAnsweredInTime(t *testing.T) {
	session(t, func(t *testing.T, c *client, o *owner, p *pi) {
		p.slow["status"], p.slow["docker"] = make(chan struct{}), make(chan struct{})
		c.call(1, "docker_restart", web)
		q := o.only(t)
		until := time.Now().Add(5 * time.Minute)
		c.call(2, "system_status", `{"server":"pi"}`)
		p.want(t, "status")

		time.Sleep(holdFor - time.Millisecond)
		synctest.Wait()
		if len(c.got(1)) != 0 {
			t.Fatal("answered early")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if len(c.got(1)) != 1 {
			t.Fatal("not answered after 45 seconds")
		}
		a := c.got(1)[0]
		a.want(t, ApprovalWaiting, fmt.Sprintf("until %s. Call docker_restart again now with exactly the same arguments to wait for the answer, and keep doing that until it changes, up to 6 more times.", until.Local().Format("15:04 MST")))
		if got, want := a.Result.Meta.Approval.ExpiresAt, until.UTC().Format(time.RFC3339); got != want {
			t.Errorf("expires_at %q, want %q", got, want)
		}

		c.call(3, "docker_restart", web)
		close(p.slow["status"])
		c.answered(2)
		q.approve()
		p.want(t, "status; docker restart web")
		c.send(`{"jsonrpc":"2.0","id":4,"method":"ping"}`)
		synctest.Wait()
		if len(c.got(4)) != 1 {
			t.Error("a ping waited for the run")
		}
		time.Sleep(holdFor)
		synctest.Wait()
		if len(c.got(3)) != 1 {
			t.Fatal("not answered while it was running")
		}
		c.got(3)[0].want(t, ApprovalRunning, "The owner approved docker_restart and it is running.")

		// It ends while nobody waits. The next call gets that, once.
		close(p.slow["docker"])
		synctest.Wait()
		c.call(5, "docker_restart", web)
		c.answered(5).want(t, ApprovalApproved, "restarted")
		p.want(t, "status; docker restart web")
		c.call(6, "docker_restart", web)
		synctest.Wait()
		if n := len(o.questions()); n != 2 {
			t.Errorf("%d questions, want a second one after the result was given", n)
		}
	})
}

func TestTheLastWaitIsOneMoreTime(t *testing.T) {
	inBubble(t, func(t *testing.T) {
		s := (&pi{}).server(t)
		for left, want := range map[time.Duration]string{holdFor: "up to 1 more time.", holdFor + time.Second: "up to 2 more times."} {
			got := s.unfinished(&question{call: Call{Tool: "docker_restart"}, until: time.Now().Add(left)})
			if !strings.Contains(got.Content[0].Text, want) {
				t.Errorf("%s left: %s", left, got.Content[0].Text)
			}
		}
	})
}

// A question that waits behind another one has no time to name.
func TestACallThatWaitsForItsTurn(t *testing.T) {
	inBubble(t, func(t *testing.T) {
		p := &pi{}
		o := &owner{always: func(ApprovalQuestion) (Approval, error) {
			time.Sleep(holdFor + time.Second)
			return nil, &NotApproved{Status: ApprovalBusy, Reason: "another question is on the owner's phone"}
		}}
		c := connect(t, p.server(t), o, capability.RiskWrite)
		c.call(1, "docker_restart", web)
		time.Sleep(holdFor)
		a := c.answered(1)
		a.want(t, ApprovalWaiting, "waiting for its turn")
		if a.Result.Meta.Approval.ExpiresAt != "" {
			t.Error("names a time")
		}
		// That nobody was asked is not kept: calling again asks.
		time.Sleep(2 * time.Second)
		c.call(2, "docker_restart", web)
		synctest.Wait()
		if len(c.got(2)) != 0 || len(o.questions()) != 2 {
			t.Errorf("%d questions", len(o.questions()))
		}
		time.Sleep(holdFor - time.Second)
		_ = c.close()
	})
}

func TestWhatIsSaidOfAPause(t *testing.T) {
	s, _ := newTestServer()
	until := time.Date(2026, 12, 22, 5, 20, 0, 0, time.UTC)
	r := s.notRun("docker_stop", &NotApproved{Status: ApprovalBusy, Reason: "nothing is asked for a while", Until: until})
	want := "Not run and not asked: nothing is asked for a while. Try again after " + until.Local().Format("15:04 MST") + "."
	if r.Content[0].Text != want || r.Meta.Approval.ExpiresAt != "2026-12-22T05:20:00Z" {
		t.Errorf("%s %+v", r.Content[0].Text, r.Meta.Approval)
	}
	r = s.notRun("docker_stop", &NotApproved{Status: ApprovalUnavailable, Reason: "the token is wrong."})
	want = "Not run: the owner has to approve docker_stop on Telegram first, and the token is wrong. Tell the owner. Do not do it another way."
	if r.Content[0].Text != want {
		t.Error(r.Content[0].Text)
	}
}

// Time spent behind a slow read counts: the call does not run a minute after
// the owner pressed Approve.
func TestALateStartDoesNotRun(t *testing.T) {
	session(t, func(t *testing.T, c *client, o *owner, p *pi) {
		p.slow["status"] = make(chan struct{})
		c.call(1, "system_status", `{"server":"pi"}`)
		p.want(t, "status")
		c.call(2, "docker_restart", web)
		// Calls that were already waiting do not go before it.
		c.call(3, "alerts", `{"server":"pi"}`)
		tap := o.only(t).approve()
		time.Sleep(time.Minute)
		close(p.slow["status"])
		c.answered(3)
		p.want(t, "status; alerts")
		c.answered(2).want(t, ApprovalRunning, "it runs next")
		starts, finished := tap.said()
		if starts != 1 || !strings.Contains(finished, "could not start") {
			t.Errorf("%d starts, and the owner was told %q", starts, finished)
		}
		c.call(4, "docker_restart", web)
		c.answered(4).want(t, ApprovalUnavailable, "they approved it, but it could not start within 1 minute")
	})
}

func TestAnApprovedCallGoesBeforeWaitingReads(t *testing.T) {
	session(t, func(t *testing.T, c *client, o *owner, p *pi) {
		p.slow["status"] = make(chan struct{})
		c.call(1, "system_status", `{"server":"pi"}`)
		c.call(2, "docker_restart", web)
		c.call(3, "alerts", `{"server":"pi"}`)
		o.only(t).approve()
		synctest.Wait()
		close(p.slow["status"])
		c.answered(3)
		p.want(t, "status; docker restart web; alerts")
	})
}

// A cancel lets go of the request and not of the question.
func TestACancelledCallIsStillAsked(t *testing.T) {
	session(t, func(t *testing.T, c *client, o *owner, p *pi) {
		p.slow["docker"] = make(chan struct{})
		c.call(1, "docker_restart", web)
		o.only(t)
		c.cancel(1)
		c.call(2, "docker_restart", web)
		q := o.only(t)
		c.cancel(2)
		// The other calls of a client that cancels are not touched.
		c.call(3, "docker_restart", web)
		c.cancel(1)
		q.approve()
		p.want(t, "docker restart web")
		time.Sleep(holdFor)
		c.answered(3).want(t, ApprovalRunning, "")
		c.call(5, "docker_restart", web)
		c.cancel(5)
		synctest.Wait()
		close(p.slow["docker"])
		synctest.Wait()
		if len(c.got(1))+len(c.got(2))+len(c.got(5)) != 0 {
			t.Error("a cancelled request was answered")
		}
		c.call(4, "docker_restart", web)
		c.answered(4).want(t, ApprovalApproved, "restarted")
		p.want(t, "docker restart web")
	})
}

// An answer that came while nobody waited is given once, and not when it is
// old.
func TestAnOutcomeIsKeptForAWhile(t *testing.T) {
	for _, status := range []ApprovalStatus{ApprovalDeclined, ApprovalExpired, ApprovalUnavailable} {
		session(t, func(t *testing.T, c *client, o *owner, p *pi) {
			unheard := func(id int) {
				c.call(id, "docker_restart", web)
				synctest.Wait()
				c.cancel(id)
				synctest.Wait()
				o.questions()[len(o.questions())-1].refuse(status)
				synctest.Wait()
			}
			unheard(1)
			time.Sleep(keepFor - time.Second)
			c.call(2, "docker_restart", web)
			c.answered(2).want(t, status, "Not run")
			if n := len(c.answered(2).Result.Content); n != 1 {
				t.Errorf("%d texts for a call that did not run", n)
			}
			unheard(3)
			if n := len(o.questions()); n != 2 {
				t.Fatalf("%d questions, want 2: the outcome was given twice", n)
			}
			time.Sleep(keepFor)
			c.call(4, "docker_restart", web)
			synctest.Wait()
			if len(c.got(4)) != 0 || len(o.questions()) != 3 {
				t.Errorf("an old outcome was given, after %d questions", len(o.questions()))
			}
			p.want(t, "")
		})
	}
}

// A result nobody heard may be ten minutes old when it is given. The agent has
// to know that nothing ran for the call it has just made.
func TestAKeptResultSaysHowOldItIs(t *testing.T) {
	for name, text := range map[string]string{
		"web":    `{"action":"restart","container":"web","status":"restarted"}`,
		"broken": "no such container",
	} {
		session(t, func(t *testing.T, c *client, o *owner, p *pi) {
			args := fmt.Sprintf(`{"name":%q,"server":"pi"}`, name)
			p.slow["docker"] = make(chan struct{})
			c.call(1, "docker_restart", args)
			q := o.only(t)
			c.cancel(1)
			q.approve()
			synctest.Wait()
			time.Sleep(3 * time.Minute)
			close(p.slow["docker"])
			synctest.Wait()

			time.Sleep(keepFor - time.Second)
			c.call(2, "docker_restart", args)
			kept := c.answered(2)
			if kept.status() != ApprovalApproved || kept.text() != text {
				t.Errorf("not the result as it was: %s: %s", kept.status(), kept.text())
			}
			if n := len(kept.Result.Content); n != 2 {
				t.Fatalf("%d texts, want the result and its age", n)
			}
			for _, want := range []string{"That result is 9m59s old", "docker_restart ran once", "did not run it again", "the owner is asked again"} {
				if note := kept.Result.Content[1].Text; !strings.Contains(note, want) {
					t.Errorf("%q is not in %q", want, note)
				}
			}
			o.only(t)

			// One that is heard as it ends is not old.
			c.call(3, "docker_restart", args)
			synctest.Wait()
			o.questions()[1].approve()
			if n := len(c.answered(3).Result.Content); n != 1 {
				t.Errorf("%d texts for a result that is new", n)
			}
			p.want(t, "docker restart "+name+"; docker restart "+name)
		})
	}
}

// The client leaves with a question open, with an approval that has not been
// used, and with a run under way.
func TestTheClientLeaves(t *testing.T) {
	t.Run("waiting", func(t *testing.T) {
		inBubble(t, func(t *testing.T) {
			p, o := &pi{}, &owner{slowToLeave: 3 * time.Second}
			c := connect(t, p.server(t), o, capability.RiskWrite)
			c.call(1, "docker_restart", web)
			c.call(2, "system_status", `{"server":"pi"}`)
			c.call(3, "alerts", `{"server":"pi"}`)
			o.only(t)
			began := time.Now()
			if err := c.close(); err != nil {
				t.Error(err)
			}
			if d := time.Since(began); d != 3*time.Second {
				t.Errorf("ended after %s, want when the question was off the phone", d)
			}
			c.answered(1).want(t, ApprovalUnavailable, "withdrawn")
			c.answered(2)
			c.answered(3)
			p.want(t, "status; alerts")
		})
	})
	t.Run("approved and not started", func(t *testing.T) {
		inBubble(t, func(t *testing.T) {
			p, o := &pi{slow: map[string]chan struct{}{"status": make(chan struct{})}}, &owner{}
			c := connect(t, p.server(t), o, capability.RiskWrite)
			c.call(1, "system_status", `{"server":"pi"}`)
			c.call(2, "docker_restart", web)
			tap := o.only(t).approve()
			synctest.Wait()
			_ = c.in.Close()
			synctest.Wait()
			close(p.slow["status"])
			if err := c.wait(); err != nil {
				t.Error(err)
			}
			p.want(t, "status")
			if starts, finished := tap.said(); starts != 0 || finished == "" {
				t.Errorf("%d starts, and the owner was told %q", starts, finished)
			}
		})
	})
	t.Run("approved as it left", func(t *testing.T) {
		inBubble(t, func(t *testing.T) {
			p, o := &pi{}, &owner{}
			var tap *tapped
			left := make(chan struct{})
			o.always = func(q ApprovalQuestion) (Approval, error) {
				<-left
				tap = &tapped{call: q.Call, at: time.Now()}
				return tap, nil
			}
			c := connect(t, p.server(t), o, capability.RiskWrite)
			c.call(1, "docker_restart", web)
			synctest.Wait()
			_ = c.in.Close()
			synctest.Wait()
			close(left)
			if err := c.wait(); err != nil {
				t.Error(err)
			}
			p.want(t, "")
			if starts, finished := tap.said(); starts != 0 || finished == "" {
				t.Errorf("%d starts, and the owner was told %q", starts, finished)
			}
		})
	})
	t.Run("running", func(t *testing.T) {
		inBubble(t, func(t *testing.T) {
			p, o := &pi{slow: map[string]chan struct{}{"docker": make(chan struct{})}}, &owner{}
			c := connect(t, p.server(t), o, capability.RiskWrite)
			c.call(1, "docker_restart", web)
			q := o.only(t)
			tap := &tapped{call: q.Call, at: time.Now(), slow: 20 * time.Second}
			q.answer <- func() (Approval, error) { return tap, nil }
			p.want(t, "docker restart web")
			_ = c.in.Close()
			time.Sleep(time.Minute)
			select {
			case <-c.ended:
				t.Fatal("ended in the middle of the run")
			default:
			}
			close(p.slow["docker"])
			if err := c.wait(); err != nil {
				t.Error(err)
			}
			// Nobody can call again, so it was not told to.
			c.answered(1).want(t, ApprovalApproved, "restarted")
			if starts, finished := tap.said(); starts != 1 || finished != "restarted <nil>" {
				t.Errorf("%d starts, and the owner was told %q before the process ended", starts, finished)
			}
		})
	})
	t.Run("without closing stdin", func(t *testing.T) {
		inBubble(t, func(t *testing.T) {
			p, o := &pi{}, &owner{}
			c := connect(t, p.server(t), o, capability.RiskWrite)
			c.call(1, "docker_restart", web)
			o.only(t)
			c.mu.Lock()
			c.broken = true
			c.mu.Unlock()
			c.send(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
			if err := c.wait(); err == nil || !strings.Contains(err.Error(), "nobody reads this") {
				t.Errorf("%v", err)
			}
			p.want(t, "")
			_ = c.in.Close()
		})
	})
	t.Run("without closing stdin, and a call after that", func(t *testing.T) {
		inBubble(t, func(t *testing.T) {
			p := &pi{slow: map[string]chan struct{}{"docker": make(chan struct{})}}
			c := connect(t, p.server(t), &owner{}, capability.RiskDestructive) // a restart is not asked about
			c.call(1, "docker_restart", web)
			p.want(t, "docker restart web")
			c.mu.Lock()
			c.broken = true
			c.mu.Unlock()
			c.send(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
			synctest.Wait()
			c.call(3, "docker_restart", `{"name":"db","server":"pi"}`)
			synctest.Wait()
			close(p.slow["docker"])
			if err := c.wait(); err == nil {
				t.Error("no error")
			}
			_ = c.in.Close()
			p.want(t, "docker restart web")
		})
	})
	t.Run("in the middle of a line that is too long", func(t *testing.T) {
		inBubble(t, func(t *testing.T) {
			p, o := &pi{}, &owner{}
			c := connect(t, p.server(t), o, capability.RiskWrite)
			c.call(1, "docker_restart", web)
			o.only(t)
			go func() { _, _ = c.in.Write(bytes.Repeat([]byte("x"), 2<<20)) }()
			if err := c.wait(); err == nil {
				t.Error("no error")
			}
			_ = c.in.Close()
			p.want(t, "")
		})
	})
}

// slowReader is a client that leaves the first answer in the pipe for a while.
type slowReader struct {
	once          sync.Once
	reached, read chan struct{}
}

func (r *slowReader) Write(p []byte) (int, error) {
	r.once.Do(func() { close(r.reached) })
	<-r.read
	return len(p), nil
}

// Some clients end a server with a signal and not by closing stdin. In a
// process of its own, which the signal would end without the server.
func TestASignalWithdrawsTheQuestionAndLetsARunEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process cannot send itself one there")
	}
	const inChild = "HOMEBUTLER_TEST_SIGNAL_APPROVAL"
	if os.Getenv(inChild) == "" {
		child := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.timeout=1m")
		child.Env = append(os.Environ(), inChild+"=1")
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	self, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	send := func(s os.Signal) {
		if err := self.Signal(s); err != nil {
			t.Fatal(err)
		}
	}
	eventually := func(what string, ok func() bool) {
		t.Helper()
		for range 5000 {
			if ok() {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("never: %s", what)
	}

	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		p, o := &pi{}, &owner{}
		c := connect(t, p.server(t), o, capability.RiskWrite)
		c.call(1, "docker_restart", web)
		eventually("asked", func() bool { return len(o.questions()) == 1 })
		send(sig)
		if err := c.wait(); !errors.Is(err, backup.ErrInterrupted) {
			t.Errorf("%s: %v", sig, err)
		}
		c.answered(1).want(t, ApprovalUnavailable, "withdrawn")
		p.wantNow(t, "")
	}

	p, o := &pi{slow: map[string]chan struct{}{"docker": make(chan struct{})}}, &owner{}
	c := connect(t, p.server(t), o, capability.RiskWrite)
	c.call(1, "docker_restart", web)
	eventually("asked", func() bool { return len(o.questions()) == 1 })
	tap := o.questions()[0].approve()
	eventually("running", func() bool { return p.commands() != "" })
	c.call(2, "system_status", `{"server":"pi"}`)
	send(syscall.SIGINT)
	time.Sleep(100 * time.Millisecond)
	send(syscall.SIGTERM)
	time.Sleep(100 * time.Millisecond)
	select {
	case <-c.ended:
		t.Fatal("ended in the middle of the run")
	default:
	}
	close(p.slow["docker"])
	if err := c.wait(); !errors.Is(err, backup.ErrInterrupted) {
		t.Errorf("%v", err)
	}
	c.answered(1).want(t, ApprovalApproved, "restarted")
	p.wantNow(t, "docker restart web") // and not the read after it
	if _, finished := tap.said(); finished != "restarted <nil>" {
		t.Errorf("the owner was told %q", finished)
	}

	// The run ends while the loop is held up by a client that reads slowly, and
	// after a signal. Which of the two the loop is told first is chance, and the
	// next call must not start either way.
	delivered := make(chan os.Signal, 1)
	signal.Notify(delivered, syscall.SIGINT)
	for range 20 {
		p := &pi{slow: map[string]chan struct{}{"docker": make(chan struct{})}}
		c := connect(t, p.server(t), &owner{}, capability.RiskDestructive) // a restart is not asked about
		c.call(1, "docker_restart", web)
		eventually("running", func() bool { return p.commands() != "" })
		c.call(2, "docker_restart", `{"name":"db","server":"pi"}`)
		stdout := &slowReader{reached: make(chan struct{}), read: make(chan struct{})}
		c.mu.Lock()
		c.gone = stdout
		c.mu.Unlock()
		c.send(`{"jsonrpc":"2.0","id":3,"method":"ping"}`)
		<-stdout.reached
		send(syscall.SIGINT)
		<-delivered
		close(p.slow["docker"])
		time.Sleep(20 * time.Millisecond) // until the run waits to say that it ended
		close(stdout.read)
		if err := c.wait(); !errors.Is(err, backup.ErrInterrupted) {
			t.Errorf("%v", err)
		}
		p.wantNow(t, "docker restart web")
	}
	signal.Stop(delivered)

	// nohup is a process that was started ignoring one.
	signal.Ignore(syscall.SIGHUP)
	p, o = &pi{}, &owner{}
	c = connect(t, p.server(t), o, capability.RiskWrite)
	c.call(1, "docker_restart", web)
	eventually("asked", func() bool { return len(o.questions()) == 1 })
	send(syscall.SIGHUP)
	time.Sleep(100 * time.Millisecond)
	o.questions()[0].approve()
	c.answered(1).want(t, ApprovalApproved, "restarted")
	if err := c.close(); err != nil {
		t.Error(err)
	}

	// A read is not worth waiting for.
	p, o = &pi{slow: map[string]chan struct{}{"status": make(chan struct{})}}, &owner{}
	c = connect(t, p.server(t), o, capability.RiskWrite)
	c.call(1, "system_status", `{"server":"pi"}`)
	eventually("reading", func() bool { return p.commands() != "" })
	send(syscall.SIGINT)
	if err := c.wait(); !errors.Is(err, backup.ErrInterrupted) {
		t.Errorf("%v", err)
	}
	close(p.slow["status"])
}

// A write to a client that has gone ends a Go program that does not say
// otherwise, and here it would be in the middle of a run.
func TestAClientThatIsGoneDoesNotCutOffARun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("there is no SIGPIPE there")
	}
	const inChild, finished = "HOMEBUTLER_TEST_SIGPIPE", 7
	if os.Getenv(inChild) == "" {
		child := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.timeout=1m")
		child.Env = append(os.Environ(), inChild+"=1")
		out, err := child.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		_ = out.Close()
		_ = child.Wait()
		if code := child.ProcessState.ExitCode(); code != finished {
			t.Errorf("%s", child.ProcessState)
		}
		return
	}
	p, o := &pi{slow: map[string]chan struct{}{"docker": make(chan struct{})}}, &owner{}
	o.always = func(q ApprovalQuestion) (Approval, error) { return &tapped{call: q.Call, at: time.Now()}, nil }
	c := connect(t, p.server(t), o, capability.RiskWrite)
	c.gone = os.Stdout // where the signal comes from
	c.call(1, "docker_restart", web)
	for p.commands() == "" {
		time.Sleep(time.Millisecond)
	}
	go func() { // nobody reads on after the first that cannot be answered
		for i := range 20 {
			c.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"ping"}`, i))
			time.Sleep(5 * time.Millisecond)
		}
	}()
	time.Sleep(200 * time.Millisecond)
	close(p.slow["docker"])
	if <-c.ended != nil {
		os.Exit(finished)
	}
}

// Lines go from one goroutine to another, and the buffer they are read into is
// used again.
func TestManyLongLinesArriveWhole(t *testing.T) {
	c := connect(t, NewServer(&config.Config{}, "test", true), &owner{}, capability.RiskWrite)
	for id := range 40 {
		c.send(fmt.Sprintf(`{"jsonrpc":"2.0","method":"ping","params":{"padding":%q},"id":%d}`, strings.Repeat("x", 300_000), id))
	}
	for id := range 40 {
		c.answered(id)
	}
	_ = c.close()
}

// wantNow is want outside a bubble, for a server that has ended.
func (p *pi) wantNow(t *testing.T, commands string) {
	t.Helper()
	if got := p.commands(); got != commands {
		t.Errorf("ran %q, want %q", got, commands)
	}
}

// What changes nothing the owner cares about does not ring their phone, and
// report is kept from being one that does.
func TestWhatIsNeverAsked(t *testing.T) {
	s := harmless(t)
	o := &owner{always: func(ApprovalQuestion) (Approval, error) { return nil, errors.New("asked") }}
	c := connect(t, s, o, capability.RiskWrite)
	calls := [][2]string{
		{"watch_check", `{}`}, {"install_list", `{}`}, {"report", `{"keep":1,"no_save":false}`},
		{"install_update", `{"app":"vaultwarden","dry_run":true}`},
	}
	for id, call := range calls {
		c.call(id, call[0], call[1])
		if a := c.answered(id); a.Result.IsError || a.status() != "" {
			t.Errorf("%s: %s", call[0], a.text())
		}
	}
	if n := len(o.questions()); n != 0 {
		t.Errorf("%d questions", n)
	}
	snapshots := filepath.Join(os.Getenv("HOME"), ".homebutler", "reports", "snapshots")
	if saved, _ := os.ReadDir(snapshots); len(saved) != 0 {
		t.Errorf("report saved %d snapshots", len(saved))
	}
	c.call(10, "install_update", `{"app":"vaultwarden","dry_run":"true"}`)
	if a := c.answered(10); !strings.Contains(a.text(), "must be true or false") {
		t.Errorf("a dry run that is not one: %s", a.text())
	}
	_ = c.close()

	// Asked about destructive calls only, writes run and report saves.
	c = connect(t, s, o, capability.RiskDestructive)
	c.call(1, "docker_restart", `{"name":"web"}`)
	c.call(2, "report", `{}`)
	c.call(3, "docker_stop", `{"name":"web"}`)
	if a := c.answered(1); a.Result.IsError || a.status() != "" {
		t.Errorf("a write: %s", a.text())
	}
	c.answered(2)
	c.answered(3).want(t, ApprovalUnavailable, "asked")
	if got := recordedActions(t); len(got) != 1 || got[0].Tool != "docker_restart" || got[0].ApprovedBy != "" {
		t.Errorf("recorded %+v", got)
	}
	if saved, _ := os.ReadDir(snapshots); len(saved) != 1 {
		t.Errorf("report saved %d snapshots, want 1", len(saved))
	}
	_ = c.close()
}

// A tool above --max-risk is refused, not asked about.
func TestTheCeilingComesBeforeTheQuestion(t *testing.T) {
	p, o := &pi{}, &owner{always: func(ApprovalQuestion) (Approval, error) { return nil, errors.New("asked") }}
	s := p.server(t)
	_ = s.SetMaxRisk(capability.RiskWrite)
	c := connect(t, s, o, capability.RiskWrite)
	c.call(1, "docker_stop", web)
	if a := c.answered(1); !strings.Contains(a.text(), "--max-risk write") || len(o.questions()) != 0 {
		t.Errorf("%s, %d questions", a.text(), len(o.questions()))
	}
	_ = c.close()
}

// The list is the registry's, but for what it says about asking.
func TestTheListSaysWhatAsks(t *testing.T) {
	for from, ask := range map[capability.Risk][]capability.Risk{
		capability.RiskWrite:       {capability.RiskWrite, capability.RiskDestructive},
		capability.RiskDestructive: {capability.RiskDestructive},
	} {
		s, _ := newTestServer()
		if err := s.SetApprover(&owner{}, from); err != nil {
			t.Fatal(err)
		}
		if s.toolsCacheScope() != "private" {
			t.Error("a list that says who asks is public to caches")
		}
		listed := s.listedTools()
		if len(listed) != len(capability.Registry) {
			t.Fatalf("%d tools", len(listed))
		}
		for i, want := range capability.Definitions() {
			got := listed[i]
			c, _ := capability.For(want.Name)
			switch asks := slices.Contains(ask, c.Risk); {
			case got.Name == "report" && asks:
				if !got.Annotations.ReadOnlyHint || strings.Contains(got.Description, "--max-risk") ||
					!strings.Contains(got.Description, "never saves") || !strings.Contains(got.InputSchema.Properties["no_save"].Description, "Always true") {
					t.Errorf("report is listed as %+v", got)
				}
				continue
			case got.Name == "install_update":
				want.Description += ". Asks the owner on their phone first, unless dry_run is true"
			case asks && got.Name != "watch_check":
				want.Description += ". Asks the owner on their phone first"
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("asking from %s, %s is listed as %q, want %q and nothing else changed", from, got.Name, got.Description, want.Description)
			}
		}
	}
	// Below the ceiling it is that which is named.
	s, _ := newTestServer()
	_ = s.SetApprover(&owner{}, capability.RiskWrite)
	_ = s.SetMaxRisk(capability.RiskRead)
	for _, d := range s.listedTools() {
		if d.Name == "report" && d.Description != readModeDescriptions["report"] {
			t.Error(d.Description)
		}
	}
}

func TestAnApproverHasToBeOne(t *testing.T) {
	s, _ := newTestServer()
	if s.SetApprover(nil, capability.RiskWrite) == nil {
		t.Error("took nobody")
	}
	for _, risk := range []capability.Risk{"", "read", "Write"} {
		if s.SetApprover(&owner{}, risk) == nil {
			t.Errorf("took %q", risk)
		}
	}
	if s.approver != nil {
		t.Error("kept one it refused")
	}
}
