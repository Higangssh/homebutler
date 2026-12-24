package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// These run the binary as an MCP client does, with a fake Telegram on loopback
// and a docker on its PATH that writes down what it was told. What each part
// does on its own is tested beside it; this is that they are joined.

const (
	approvalSecret = "AAH-not-a-real-token"
	approvalToken  = "7654321:" + approvalSecret
	approvalOwner  = 123456789
	approvalBlock  = "mcp:\n  approval:\n    bot_token: \"" + approvalToken + "\"\n    approver: 123456789\n"
)

// shortWait is what the build for the test of an expiry waits instead of five
// minutes. Nothing else about that binary is different.
const shortWait = 2 * time.Second

var builds struct {
	sync.Once
	dir, normal, short string
	err                error
}

func TestMain(m *testing.M) {
	code := m.Run()
	if builds.dir != "" {
		_ = os.RemoveAll(builds.dir)
	}
	os.Exit(code)
}

func built(t *testing.T) (normal, short string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as docker")
	}
	if testing.Short() {
		t.Skip("builds the binary")
	}
	builds.Do(func() {
		if builds.dir, builds.err = os.MkdirTemp("", "homebutler-e2e-"); builds.err != nil {
			return
		}
		builds.normal, builds.short = filepath.Join(builds.dir, "homebutler"), filepath.Join(builds.dir, "homebutler-short")
		for path, flags := range map[string]string{
			builds.normal: "", builds.short: "-X github.com/Higangssh/homebutler/cmd.answerWithin=" + shortWait.String(),
		} {
			if out, err := exec.Command("go", "build", "-ldflags", flags, "-o", path, ".").CombinedOutput(); err != nil {
				builds.err = fmt.Errorf("go build: %w\n%s", err, out)
				return
			}
		}
	})
	if builds.err != nil {
		t.Fatal(builds.err)
	}
	return builds.normal, builds.short
}

type button struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

type phoneMessage struct {
	ID      int64  `json:"message_id"`
	To      int64  `json:"chat_id"`
	Text    string `json:"text"`
	Buttons struct {
		Rows [][]button `json:"inline_keyboard"`
	} `json:"reply_markup"`
}

func (m phoneMessage) button(t *testing.T, text string) string {
	t.Helper()
	for _, row := range m.Buttons.Rows {
		for _, b := range row {
			if strings.HasPrefix(b.Text, text) {
				return b.Data
			}
		}
	}
	t.Fatalf("no %s button on %+v", text, m)
	return ""
}

// phone is Telegram and the owner's phone.
type phone struct {
	t   *testing.T
	url string

	mu       sync.Mutex
	messages []phoneMessage // as they read now
	updates  []map[string]any
	requests int
	refuse   int // the error code every request is answered with, or 0
}

func newPhone(t *testing.T) *phone {
	p := &phone{t: t}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	t.Cleanup(srv.CloseClientConnections)
	p.url = srv.URL
	return p
}

func (p *phone) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	answer := func(result any) { _ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result}) }
	method, ok := strings.CutPrefix(r.URL.Path, "/bot"+approvalToken+"/")
	body, _ := io.ReadAll(r.Body)
	p.mu.Lock()
	p.requests++
	refuse := p.refuse
	p.mu.Unlock()
	if !ok || refuse != 0 {
		w.WriteHeader(max(refuse, http.StatusNotFound))
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": refuse, "description": "refused"})
		return
	}
	var m phoneMessage
	_ = json.Unmarshal(body, &m)
	switch method {
	case "getUpdates":
		var q struct{ Offset, Timeout int }
		_ = json.Unmarshal(body, &q)
		end := time.Now().Add(time.Duration(q.Timeout) * time.Second)
		for {
			p.mu.Lock()
			if q.Offset >= 0 {
				p.updates = slices.DeleteFunc(p.updates, func(u map[string]any) bool { return u["update_id"].(int) < q.Offset })
			}
			waiting := slices.Clone(p.updates)
			p.mu.Unlock()
			if len(waiting) > 0 || !time.Now().Before(end) || r.Context().Err() != nil {
				answer(waiting)
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	case "sendMessage":
		p.mu.Lock()
		m.ID = int64(len(p.messages) + 1)
		p.messages = append(p.messages, m)
		p.mu.Unlock()
		answer(map[string]any{"message_id": m.ID, "chat": map[string]any{"id": m.To}})
	case "editMessageText":
		p.mu.Lock()
		p.messages[m.ID-1] = m
		p.mu.Unlock()
		answer(true)
	default:
		answer(true)
	}
}

func (p *phone) press(from int64, m phoneMessage, data string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	id := 1000 + p.requests*10 + len(p.updates)
	p.updates = append(p.updates, map[string]any{"update_id": id, "callback_query": map[string]any{
		"id": strconv.Itoa(id), "from": map[string]any{"id": from}, "data": data,
		"message": map[string]any{"message_id": m.ID, "chat": map[string]any{"id": m.To, "type": "private"}}}})
}

func (p *phone) all() []phoneMessage {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.messages)
}

// open is the messages that still have buttons.
func (p *phone) open() (out []phoneMessage) {
	for _, m := range p.all() {
		if len(m.Buttons.Rows) > 0 {
			out = append(out, m)
		}
	}
	return out
}

// question waits for the nth message, and for it to have buttons.
func (p *phone) question(n int) phoneMessage {
	p.t.Helper()
	soon(p.t, fmt.Sprintf("question %d", n), func() bool { return len(p.all()) >= n })
	m := p.all()[n-1]
	if m.To != approvalOwner {
		p.t.Fatalf("asked %d", m.To)
	}
	return m
}

// says waits until message n reads want.
func (p *phone) says(n int, want string) {
	p.t.Helper()
	soon(p.t, "the phone to say "+want, func() bool {
		m := p.all()
		return len(m) >= n && strings.Contains(m[n-1].Text, want)
	})
}

func soon(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited in vain for %s", what)
		}
	}
}

// household is one user of one machine.
type household struct {
	t                 *testing.T
	home, work, bin   string
	config, dockerLog string
	phone             *phone
	env               []string
}

func newHousehold(t *testing.T, config string) *household {
	t.Helper()
	root := t.TempDir()
	h := &household{t: t, home: filepath.Join(root, "home"), work: filepath.Join(root, "work"), bin: filepath.Join(root, "bin"),
		config: filepath.Join(root, "config.yaml"), dockerLog: filepath.Join(root, "docker.log"), phone: newPhone(t)}
	for _, dir := range []string{h.home, h.work, h.bin} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h.write(filepath.Join(h.bin, "docker"), "#!/bin/sh\ncase \"$1\" in restart|stop) echo \"$*\" >>'"+h.dockerLog+"' ;; esac\n", 0o755)
	if config != "" {
		h.write(h.config, config, 0o600)
	}
	h.env = []string{"HOME=" + h.home, "PATH=" + h.bin + ":/usr/bin:/bin", "DOCKER_HOST=unix:///nonexistent", "TMPDIR=" + root}
	return h
}

func (h *household) write(path, content string, mode fs.FileMode) {
	h.t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		h.t.Fatal(err)
	}
}

// docker is what docker was told, one command a line.
func (h *household) docker() string {
	data, err := os.ReadFile(h.dockerLog)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		h.t.Fatal(err)
	}
	return strings.ReplaceAll(strings.TrimSpace(string(data)), "\n", ", ")
}

func (h *household) audit() (decisions []string) {
	data, _ := os.ReadFile(filepath.Join(h.home, ".homebutler", "approval", "audit.jsonl"))
	for line := range strings.Lines(string(data)) {
		var e struct{ Decision string }
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			h.t.Fatal(err)
		}
		decisions = append(decisions, e.Decision)
	}
	return decisions
}

type toolAnswer struct {
	ID     int `json:"id"`
	Result struct {
		Content []struct{ Text string }
		IsError bool
		Meta    struct {
			Approval struct{ Status string } `json:"dev.homebutler/approval"`
		} `json:"_meta"`
		Tools []struct{ Name, Description string }
	}
}

func (a toolAnswer) want(t *testing.T, status, text string) {
	t.Helper()
	if a.Result.Meta.Approval.Status != status || len(a.Result.Content) == 0 || !strings.Contains(a.Result.Content[0].Text, text) ||
		a.Result.IsError != (status != "" && status != "approved") {
		t.Fatalf("want %q with %q, got %+v", status, text, a.Result)
	}
}

// server is a running homebutler mcp with a client.
type server struct {
	h      *household
	cmd    *exec.Cmd
	in     io.WriteCloser
	stderr *output
	stdout *output
	ended  chan error

	mu      sync.Mutex
	answers map[int]toolAnswer
}

// output is what a process wrote, read while it still writes.
type output struct {
	mu sync.Mutex
	b  strings.Builder
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}

func (h *household) start(binary string, args ...string) *server {
	h.t.Helper()
	s := &server{h: h, cmd: exec.Command(binary, args...), stderr: &output{}, stdout: &output{}, ended: make(chan error, 1), answers: map[int]toolAnswer{}}
	s.cmd.Dir, s.cmd.Env, s.cmd.Stderr = h.work, h.env, s.stderr
	in, err := s.cmd.StdinPipe()
	if err != nil {
		h.t.Fatal(err)
	}
	s.in = in
	out, err := s.cmd.StdoutPipe()
	if err != nil {
		h.t.Fatal(err)
	}
	if err := s.cmd.Start(); err != nil {
		h.t.Fatal(err)
	}
	go func() {
		lines := bufio.NewScanner(io.TeeReader(out, s.stdout))
		lines.Buffer(nil, 1<<20)
		for lines.Scan() {
			var a toolAnswer
			if err := json.Unmarshal(lines.Bytes(), &a); err != nil {
				h.t.Errorf("not an answer: %s", lines.Text())
			}
			s.mu.Lock()
			s.answers[a.ID] = a
			s.mu.Unlock()
		}
		s.ended <- s.cmd.Wait()
	}()
	h.t.Cleanup(func() {
		_ = s.cmd.Process.Kill()
		if strings.Contains(s.stderr.String()+s.stdout.String(), approvalSecret) {
			h.t.Errorf("the token was printed:\n%s\n%s", s.stderr, s.stdout)
		}
	})
	return s
}

// mcp is start for a server on h's config and phone.
func (h *household) mcp(binary string, flags ...string) *server {
	h.t.Helper()
	return h.start(binary, append([]string{"--config", h.config, "mcp", "--api-url", h.phone.url}, flags...)...)
}

func (s *server) send(id int, method, params string) {
	s.h.t.Helper()
	if _, err := fmt.Fprintf(s.in, `{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`+"\n", id, method, params); err != nil {
		s.h.t.Fatalf("%v\n%s", err, s.stderr)
	}
}

func (s *server) call(id int, tool, args string) {
	s.h.t.Helper()
	s.send(id, "tools/call", fmt.Sprintf(`{"name":%q,"arguments":%s}`, tool, args))
}

func (s *server) has(id int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.answers[id]
	return ok
}

func (s *server) answer(id int) toolAnswer {
	s.h.t.Helper()
	soon(s.h.t, fmt.Sprintf("the answer to %d (%s)", id, s.stderr), func() bool { return s.has(id) })
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.answers[id]
}

// close is the client going away.
func (s *server) close() error {
	s.h.t.Helper()
	_ = s.in.Close()
	select {
	case err := <-s.ended:
		return err
	case <-time.After(20 * time.Second):
		s.h.t.Fatal("the server did not end")
		return nil
	}
}

const restartWeb = `{"name":"web"}`

func TestApproveOnThePhoneRunsIt(t *testing.T) {
	homebutler, _ := built(t)
	h := newHousehold(t, approvalBlock)
	s := h.mcp(homebutler)
	s.send(1, "initialize", `{"protocolVersion":"2025-06-18","clientInfo":{"name":"some-agent","version":"2"}}`)
	s.call(2, "docker_restart", restartWeb)
	q := h.phone.question(1)
	for _, want := range []string{"docker_restart", "web", "some-agent 2"} {
		if !strings.Contains(q.Text, want) {
			t.Errorf("the question does not say %s: %s", want, q.Text)
		}
	}

	// Reads do not wait for the owner, and somebody else's press is nothing.
	s.call(3, "config_validate", `{}`)
	s.answer(3).want(t, "", `"valid":true`)
	h.phone.press(5, q, q.button(t, "Approve"))
	s.call(4, "watch_list", `{}`)
	s.answer(4)
	if s.has(2) || h.docker() != "" {
		t.Fatalf("ran before the owner answered: %s", h.docker())
	}

	h.phone.press(approvalOwner, q, q.button(t, "Approve"))
	s.answer(2).want(t, "approved", `"status":"ok"`)
	h.phone.says(1, "It ended: ok.")
	if err := s.close(); err != nil {
		t.Errorf("ended with %v", err)
	}
	if got := h.docker(); got != "restart web" {
		t.Errorf("docker was told %q", got)
	}
	if got := h.audit(); !slices.Equal(got, []string{"proposed", "approved"}) {
		t.Errorf("the audit file says %v", got)
	}
	if out := s.stderr.String(); strings.Count(out, "\n") != 1 || !strings.Contains(out, "write and destructive tools run only after the owner approves them") {
		t.Errorf("stderr:\n%s", out)
	}
	actions := exec.Command(homebutler, "actions")
	actions.Dir, actions.Env = h.work, h.env
	if out, err := actions.CombinedOutput(); err != nil || !strings.Contains(string(out), "approved on telegram") {
		t.Errorf("homebutler actions: %v\n%s", err, out)
	}
}

func TestADestructiveCallTakesTwoPresses(t *testing.T) {
	homebutler, _ := built(t)
	h := newHousehold(t, approvalBlock+"    min_risk: destructive\n")
	s := h.mcp(homebutler, "--require-approval")
	s.call(1, "docker_restart", restartWeb)
	s.answer(1).want(t, "", `"status":"ok"`) // below min_risk, which --require-approval leaves as it is
	s.call(2, "docker_stop", restartWeb)
	q := h.phone.question(1)
	h.phone.press(approvalOwner, q, q.button(t, "Approve"))
	h.phone.says(1, "press Confirm")
	if s.has(2) || h.docker() != "restart web" {
		t.Fatalf("one press was enough: %s", h.docker())
	}
	h.phone.press(approvalOwner, q, h.phone.open()[0].button(t, "Confirm"))
	s.answer(2).want(t, "approved", `"status":"ok"`)
	if got := h.docker(); got != "restart web, stop web" {
		t.Errorf("docker was told %q", got)
	}
	if !strings.Contains(s.stderr.String(), "approval: destructive tools run only after") {
		t.Errorf("stderr:\n%s", s.stderr)
	}
}

func TestDeclineOnThePhone(t *testing.T) {
	homebutler, _ := built(t)
	h := newHousehold(t, approvalBlock)
	s := h.mcp(homebutler)
	s.call(1, "docker_restart", restartWeb)
	q := h.phone.question(1)
	h.phone.press(approvalOwner, q, q.button(t, "Decline"))
	s.answer(1).want(t, "declined", "the owner declined docker_restart")
	h.phone.says(1, "Declined")
	h.phone.press(approvalOwner, q, q.button(t, "Approve")) // on a phone that still shows it
	if _ = s.close(); h.docker() != "" {
		t.Errorf("docker was told %q", h.docker())
	}
}

func TestNobodyAnswersThePhone(t *testing.T) {
	_, short := built(t)
	h := newHousehold(t, approvalBlock)
	s := h.mcp(short)
	s.call(1, "docker_restart", restartWeb)
	q := h.phone.question(1)
	s.answer(1).want(t, "expired", "nobody answered")
	h.phone.says(1, "Expired. Nothing was run.")
	h.phone.press(approvalOwner, q, q.button(t, "Approve"))
	s.call(2, "docker_restart", restartWeb) // a new question, that reads the old press
	h.phone.question(2)
	s.answer(2).want(t, "expired", "nobody answered")
	if h.docker() != "" {
		t.Errorf("docker was told %q", h.docker())
	}
}

// The docs tell the owner to do this when they are locked out.
func TestDeletingTheCountEndsThePause(t *testing.T) {
	homebutler, _ := built(t)
	h := newHousehold(t, approvalBlock)
	s := h.mcp(homebutler)
	for i := 1; i <= 3; i++ {
		s.call(i, "docker_restart", restartWeb)
		q := h.phone.question(i)
		h.phone.press(approvalOwner, q, q.button(t, "Decline"))
		s.answer(i).want(t, "declined", "")
	}
	s.call(4, "docker_restart", restartWeb)
	s.answer(4).want(t, "busy", "3 questions in a row")
	if err := os.Remove(filepath.Join(h.home, ".homebutler", "approval", "state.json")); err != nil {
		t.Fatal(err)
	}
	s.call(5, "docker_restart", restartWeb)
	h.phone.question(4)
}

func TestTheClientLeavesWhileThePhoneAsks(t *testing.T) {
	homebutler, _ := built(t)
	h := newHousehold(t, approvalBlock)
	s := h.mcp(homebutler)
	s.call(1, "docker_restart", restartWeb)
	h.phone.question(1)
	if err := s.close(); err != nil {
		t.Errorf("ended with %v", err)
	}
	if left := h.phone.open(); len(left) != 0 {
		t.Errorf("the question is still open: %+v", left)
	}
	if got := h.audit(); !slices.Equal(got, []string{"proposed", "withdrawn"}) || h.docker() != "" {
		t.Errorf("the audit file says %v, docker was told %q", got, h.docker())
	}
}

// A question lives in the process that asked it.
func TestKilledWhileThePhoneAsks(t *testing.T) {
	homebutler, _ := built(t)
	h := newHousehold(t, approvalBlock)
	s := h.mcp(homebutler)
	s.call(1, "docker_restart", restartWeb)
	old := h.phone.question(1)
	if err := s.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-s.ended

	next := h.mcp(homebutler)
	h.phone.press(approvalOwner, old, old.button(t, "Approve"))
	next.call(1, "docker_restart", restartWeb)
	q := h.phone.question(2)
	h.phone.press(approvalOwner, old, old.button(t, "Approve"))
	next.call(2, "watch_list", `{}`)
	next.answer(2)
	if next.has(1) || h.docker() != "" {
		t.Fatalf("a press on a dead question ran it: %q", h.docker())
	}
	h.phone.press(approvalOwner, q, q.button(t, "Approve"))
	next.answer(1).want(t, "approved", `"status":"ok"`)
	if got := h.docker(); got != "restart web" {
		t.Errorf("docker was told %q", got)
	}
}

func TestTwoServersAskOneAtATime(t *testing.T) {
	homebutler, _ := built(t)
	h := newHousehold(t, approvalBlock)
	servers := []*server{h.mcp(homebutler), h.mcp(homebutler)}
	for i, s := range servers {
		s.call(1, "docker_restart", fmt.Sprintf(`{"name":"web%d"}`, i))
	}
	first := h.phone.question(1)
	time.Sleep(time.Second) // several looks at the lock
	if n := len(h.phone.all()); n != 1 {
		t.Fatalf("%d questions at once", n)
	}
	h.phone.press(approvalOwner, first, first.button(t, "Approve"))
	second := h.phone.question(2)
	h.phone.press(approvalOwner, second, second.button(t, "Decline"))
	asked := map[string]string{"approved": first.Text, "declined": second.Text}
	for i, s := range servers {
		status := s.answer(1).Result.Meta.Approval.Status
		if !strings.Contains(asked[status], fmt.Sprintf("web%d", i)) {
			t.Errorf("server %d was told %q, which was the answer about something else", i, status)
		}
	}
	if got := h.docker(); strings.Count(got, "restart") != 1 {
		t.Errorf("docker was told %q", got)
	}
}

func TestDemoAsksLikeTheRealThing(t *testing.T) {
	homebutler, _ := built(t)
	h := newHousehold(t, approvalBlock)
	s := h.mcp(homebutler, "--demo")
	s.call(1, "docker_restart", restartWeb)
	q := h.phone.question(1)
	if !strings.Contains(q.Text, "Demo: nothing real will change.") {
		t.Errorf("the question: %s", q.Text)
	}
	h.phone.press(approvalOwner, q, q.button(t, "Approve"))
	s.answer(1).want(t, "approved", `"status":"restarted"`)
	if h.docker() != "" {
		t.Errorf("docker was told %q", h.docker())
	}
}

// refuses is a server that answers reads and changes nothing, and says reason.
func (s *server) refuses(reason string) {
	s.h.t.Helper()
	s.send(1, "tools/list", `{}`)
	if n := len(s.answer(1).Result.Tools); n == 0 {
		s.h.t.Error("no tools are listed")
	}
	s.call(2, "watch_list", `{}`)
	s.answer(2).want(s.h.t, "", "")
	s.call(3, "report", `{}`) // which would ask, if it saved
	if got := s.answer(3).Result; got.IsError || !strings.Contains(got.Content[0].Text, `"snapshot_saved":false`) {
		s.h.t.Errorf("report: %+v", got)
	}
	s.call(4, "docker_restart", restartWeb)
	s.answer(4).want(s.h.t, "unavailable", reason)
	s.call(5, "docker_stop", restartWeb)
	s.answer(5).want(s.h.t, "unavailable", reason)
	if err := s.close(); err != nil {
		s.h.t.Errorf("ended with %v", err)
	}
	if !strings.Contains(s.stderr.String(), "every write and destructive tool is refused: ") || !strings.Contains(s.stderr.String(), reason) {
		s.h.t.Errorf("stderr does not say why:\n%s", s.stderr)
	}
	if s.h.docker() != "" || len(s.h.phone.all()) != 0 {
		s.h.t.Errorf("docker was told %q, the phone says %+v", s.h.docker(), s.h.phone.all())
	}
}

func TestAProblemInTheBlockRefusesEveryChange(t *testing.T) {
	homebutler, _ := built(t)
	for name, tt := range map[string]struct{ config, reason string }{
		"a bare mcp":         {"mcp:\n", "mcp: It is there, but it is not a section"},
		"mcp: yes":           {"mcp: yes\n", "mcp: It is there, but it is not a section"},
		"approval misspelt":  {strings.Replace(approvalBlock, "approval:", "aproval:", 1), "field aproval is not one that mcp has"},
		"a key misspelt":     {approvalBlock + "    minrisk: destructive\n", "field minrisk is not one that mcp.approval has"},
		"no token":           {"mcp:\n  approval:\n    approver: 5\n", "mcp.approval.bot_token: There is no token"},
		"the token of chat":  {approvalBlock + "notify:\n  telegram:\n    bot_token: \"" + approvalToken + "\"\n    chat_id: \"1\"\n", "mcp.approval.bot_token: It is the bot of notify.telegram.bot_token"},
		"no approver":        {"mcp:\n  approval:\n    bot_token: \"" + approvalToken + "\"\n", "mcp.approval.approver: There is no Telegram user to ask"},
		"a group":            {strings.Replace(approvalBlock, "123456789", "-100123", 1), "mcp.approval.approver: It is not one Telegram user ID"},
		"min_risk read":      {approvalBlock + "    min_risk: read\n", "mcp.approval.min_risk: It is not a class"},
		"after a --- line":   {"servers: []\n---\n" + approvalBlock, "mcp: It follows a --- line"},
		"the bot approves":   {strings.Replace(approvalBlock, "123456789", "7654321", 1), "mcp.approval.approver: It is the number the bot token starts with"},
		"with destructive":   {"mcp:\n  approval:\n    min_risk: destructive\n", "mcp.approval.bot_token: There is no token"},
		"not a token at all": {strings.Replace(approvalBlock, "7654321:", "", 1), "mcp.approval.bot_token: It is not a bot token"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHousehold(t, tt.config)
			h.mcp(homebutler).refuses(tt.reason)
		})
	}
	t.Run("a file of the working directory", func(t *testing.T) {
		t.Parallel()
		h := newHousehold(t, "")
		h.write(filepath.Join(h.work, "homebutler.yaml"), approvalBlock, 0o600)
		h.start(homebutler, "mcp", "--api-url", h.phone.url).refuses("./homebutler.yaml")
	})
}

// The default config is where a client that names none has its approval. One that
// cannot be looked at is not one that is not there.
func TestAHomeThatCannotBeReadRefusesEveryChange(t *testing.T) {
	homebutler, _ := built(t)
	if os.Getuid() == 0 {
		t.Skip("root can read it")
	}
	for name, cwd := range map[string]string{"alone": "", "with a file of the working directory": "servers: []\n"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHousehold(t, "")
			dir := h.homeConfig(approvalBlock)
			if cwd != "" {
				h.write(filepath.Join(h.work, "homebutler.yaml"), cwd, 0o600)
			}
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			h.start(homebutler, "mcp", "--api-url", h.phone.url).refuses("cannot be looked at (permission denied)")
		})
	}
}

// homeConfig writes the default config of h and returns its folder.
func (h *household) homeConfig(content string) string {
	h.t.Helper()
	dir := filepath.Join(h.home, ".config", "homebutler")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.t.Fatal(err)
	}
	h.write(filepath.Join(dir, "config.yaml"), content, 0o600)
	return dir
}

// Both wizards write the config anew, and the server after that has to ask as
// the one before did.
func TestAWizardKeepsTheApproval(t *testing.T) {
	homebutler, _ := built(t)
	const server = "servers:\n  - {name: here, host: 127.0.0.1, local: true}\n"
	for name, tt := range map[string]struct {
		config, answers string
		args            []string
	}{
		"init":              {approvalBlock, "\nn\ny\n", []string{"init"}},
		"init, add servers": {server + approvalBlock, "1\ny\nnas\n127.0.0.1\n\n1\nkey\n/none\nn\ny\n", []string{"init"}},
		"init, start fresh": {server + approvalBlock, "2\ny\n\nn\ny\n", []string{"init"}},
		"alerts init":       {approvalBlock, "y\n", []string{"alerts", "init"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHousehold(t, "")
			path := filepath.Join(h.homeConfig(tt.config), "config.yaml")
			before, _ := os.ReadFile(path)
			out, err := h.wizard(homebutler, tt.answers, tt.args...)
			if err != nil || !strings.Contains(out, "The mcp block of the file is kept.") {
				t.Fatalf("%v\n%s", err, out)
			}
			if after, _ := os.ReadFile(path); string(after) == string(before) {
				t.Fatalf("nothing was written:\n%s", out)
			}
			s := h.start(homebutler, "mcp", "--api-url", h.phone.url)
			s.call(1, "docker_restart", restartWeb)
			q := h.phone.question(1)
			h.phone.press(approvalOwner, q, q.button(t, "Approve"))
			s.answer(1).want(t, "approved", `"status":"ok"`)
		})
	}

	// What cannot be read cannot be kept.
	for name, tt := range map[string]struct {
		config string
		mode   fs.FileMode
		args   []string
	}{
		"init, open to others":        {approvalBlock, 0o644, []string{"init"}},
		"init, not YAML":              {"mcp:\n\tapproval:\n", 0o600, []string{"init"}},
		"alerts init, open to others": {approvalBlock, 0o644, []string{"alerts", "init"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHousehold(t, "")
			path := filepath.Join(h.homeConfig(tt.config), "config.yaml")
			if err := os.Chmod(path, tt.mode); err != nil {
				t.Fatal(err)
			}
			out, err := h.wizard(homebutler, "y\nn\ny\n", tt.args...)
			if err == nil || !strings.Contains(out, "not writing over "+path) {
				t.Errorf("%v\n%s", err, out)
			}
			if after, _ := os.ReadFile(path); string(after) != tt.config {
				t.Errorf("the file is now\n%s", after)
			}
		})
	}
	t.Run("init, not YAML and no approval", func(t *testing.T) {
		t.Parallel()
		h := newHousehold(t, "")
		h.homeConfig("alerts:\n\tcpu: 5\n")
		if out, err := h.wizard(homebutler, "\nn\ny\n", "init"); err != nil || strings.Contains(out, "mcp block") {
			t.Errorf("%v\n%s", err, out)
		}
	})
}

func (h *household) wizard(binary, answers string, args ...string) (string, error) {
	cmd := exec.Command(binary, args...)
	cmd.Dir, cmd.Env, cmd.Stdin = h.work, h.env, strings.NewReader(answers)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// A block that can be used is not enough without a place for the records: a
// count of questions in the working directory limits nothing.
func TestNoHomeRefusesEveryChange(t *testing.T) {
	homebutler, _ := built(t)
	for name, home := range map[string]string{"none": "", "empty": "HOME=", "relative": "HOME=here"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHousehold(t, approvalBlock)
			if h.env = h.env[1:]; home != "" {
				h.env = append(h.env, home)
			}
			s := h.mcp(homebutler)
			s.call(1, "docker_restart", restartWeb)
			s.answer(1).want(t, "unavailable", "there is no place to keep the records")
			s.call(2, "config_validate", `{}`)
			s.answer(2).want(t, "", `"valid":true`)
			if h.docker() != "" || len(h.phone.all()) != 0 {
				t.Errorf("docker was told %q, the phone says %+v", h.docker(), h.phone.all())
			}
		})
	}
}

func TestRequireApprovalWithoutABlock(t *testing.T) {
	homebutler, _ := built(t)
	for name, tt := range map[string]struct {
		config string
		args   func(h *household) []string
		reason string
	}{
		"no config file": {"", func(*household) []string { return nil }, "no config file was found"},
		"a wrong path": {approvalBlock, func(h *household) []string { return []string{"--config", h.config + ".old"} },
			"config.yaml.old does not exist"},
		"no approval in it": {"servers: []\n", func(h *household) []string { return []string{"--config", h.config} },
			"config.yaml has no mcp.approval block"},
		"mcp misspelt": {strings.Replace(approvalBlock, "mcp:", "mpc:", 1), func(h *household) []string { return []string{"--config", h.config} },
			"config.yaml has no mcp.approval block"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHousehold(t, tt.config)
			h.start(homebutler, append(tt.args(h), "mcp", "--require-approval")...).refuses(tt.reason)
		})
	}
}

// Without the block and the flag everything is as it was, and nothing is said.
func TestNoBlockAsksNobody(t *testing.T) {
	homebutler, _ := built(t)
	h := newHousehold(t, "servers: []\n")
	s := h.mcp(homebutler)
	s.call(1, "docker_restart", restartWeb)
	s.answer(1).want(t, "", `"status":"ok"`)
	if err := s.close(); err != nil || s.stderr.String() != "" || h.docker() != "restart web" || len(h.phone.all()) != 0 {
		t.Errorf("%v, docker was told %q, stderr:\n%s", err, h.docker(), s.stderr)
	}
}

func TestAnOpenConfigFileStopsTheServer(t *testing.T) {
	homebutler, _ := built(t)
	h := newHousehold(t, approvalBlock)
	if err := os.Chmod(h.config, 0o644); err != nil {
		t.Fatal(err)
	}
	s := h.mcp(homebutler)
	if err := s.close(); err == nil || !strings.Contains(s.stderr.String(), "chmod 600") {
		t.Errorf("started with a token that others can read: %v\n%s", err, s.stderr)
	}
}

func TestTelegramThatDoesNotKnowTheBot(t *testing.T) {
	homebutler, _ := built(t)
	h := newHousehold(t, approvalBlock)
	h.phone.refuse = http.StatusUnauthorized
	s := h.mcp(homebutler)
	s.call(1, "docker_restart", restartWeb)
	s.answer(1).want(t, "unavailable", "does not recognise mcp.approval.bot_token")
	if h.docker() != "" {
		t.Errorf("docker was told %q", h.docker())
	}
}
