package chat

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/mcp"
)

const testToken = "7654321:AAH-not-a-real-token"

// fakeTelegram is the Bot API with the four methods the chat uses. It keeps
// what was sent so a test can read it back, and serves updates the way
// Telegram does: getUpdates with an offset forgets everything below it.
type fakeTelegram struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	queue     []tgUpdate
	nextID    int64
	nextMsgID int64
	offsets   []int64
	timeouts  []int
	sent      []sentMessage
	edits     []sentMessage
	answers   []map[string]any
	// failNext makes that many getUpdates calls fail with this status.
	failNext   int
	failStatus int
	// replay ignores the offset and serves every update it has ever had,
	// like a server that lost track of confirmations.
	replay  bool
	arrived chan struct{}
	// otherPaths records any request whose path did not carry the token,
	// which would mean the client built the URL wrong.
	badPaths []string
}

type sentMessage struct {
	ChatID    int64       `json:"chat_id"`
	MessageID int64       `json:"message_id"`
	Text      string      `json:"text"`
	ParseMode string      `json:"parse_mode"`
	Markup    *tgKeyboard `json:"reply_markup"`
}

func newFakeTelegram(t *testing.T) *fakeTelegram {
	t.Helper()
	f := &fakeTelegram{t: t, nextID: 100, nextMsgID: 1, arrived: make(chan struct{}, 64)}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeTelegram) serve(w http.ResponseWriter, r *http.Request) {
	prefix := "/bot" + testToken + "/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		f.mu.Lock()
		f.badPaths = append(f.badPaths, r.URL.Path)
		f.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":404,"description":"Not Found"}`)
		return
	}
	method := strings.TrimPrefix(r.URL.Path, prefix)
	body, _ := io.ReadAll(r.Body)

	switch method {
	case "getUpdates":
		f.getUpdates(w, r, body)
	case "sendMessage":
		var m sentMessage
		_ = json.Unmarshal(body, &m)
		f.mu.Lock()
		m.MessageID = f.nextMsgID
		f.nextMsgID++
		f.sent = append(f.sent, m)
		f.mu.Unlock()
		ok(w, map[string]any{"message_id": m.MessageID, "chat": map[string]any{"id": m.ChatID}, "text": m.Text})
	case "editMessageText":
		var m sentMessage
		_ = json.Unmarshal(body, &m)
		f.mu.Lock()
		f.edits = append(f.edits, m)
		f.mu.Unlock()
		ok(w, true)
	case "answerCallbackQuery":
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		f.mu.Lock()
		f.answers = append(f.answers, m)
		f.mu.Unlock()
		ok(w, true)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"ok":false,"error_code":404,"description":"Not Found"}`)
	}
}

func ok(w http.ResponseWriter, result any) {
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
}

func (f *fakeTelegram) getUpdates(w http.ResponseWriter, r *http.Request, body []byte) {
	var p struct {
		Offset  int64 `json:"offset"`
		Timeout int   `json:"timeout"`
	}
	_ = json.Unmarshal(body, &p)

	f.mu.Lock()
	f.offsets = append(f.offsets, p.Offset)
	f.timeouts = append(f.timeouts, p.Timeout)
	if f.failNext > 0 {
		f.failNext--
		status := f.failStatus
		f.mu.Unlock()
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": status, "description": http.StatusText(status)})
		return
	}
	f.mu.Unlock()

	deadline := time.After(time.Duration(p.Timeout) * time.Second)
	for {
		f.mu.Lock()
		var out []tgUpdate
		if !f.replay {
			kept := f.queue[:0]
			for _, u := range f.queue {
				if u.UpdateID >= p.Offset {
					kept = append(kept, u)
				}
			}
			f.queue = kept
		}
		out = append(out, f.queue...)
		f.mu.Unlock()
		if len(out) > 0 || p.Timeout == 0 {
			ok(w, out)
			return
		}
		select {
		case <-f.arrived:
		case <-deadline:
			ok(w, []tgUpdate{})
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (f *fakeTelegram) push(u tgUpdate) int64 {
	f.mu.Lock()
	f.nextID++
	u.UpdateID = f.nextID
	f.queue = append(f.queue, u)
	f.mu.Unlock()
	select {
	case f.arrived <- struct{}{}:
	default:
	}
	return u.UpdateID
}

func (f *fakeTelegram) sentMessages() []sentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentMessage(nil), f.sent...)
}

func (f *fakeTelegram) editedMessages() []sentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentMessage(nil), f.edits...)
}

func (f *fakeTelegram) callbackAnswers() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.answers...)
}

// countingTools is the demo MCP server, with every execution recorded. The
// gate is the real one: Prepare is not wrapped.
type countingTools struct {
	*mcp.Server
	mu   sync.Mutex
	runs []mcp.Call
}

func (c *countingTools) Execute(call mcp.Call) (any, error) {
	c.mu.Lock()
	c.runs = append(c.runs, call)
	c.mu.Unlock()
	return c.Server.Execute(call)
}

func (c *countingTools) executed() []mcp.Call {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]mcp.Call(nil), c.runs...)
}

type harness struct {
	t     *testing.T
	tg    *fakeTelegram
	bot   *Bot
	tools *countingTools
	audit string
	log   *syncBuffer
	clock *fakeClock
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

const (
	alice    int64 = 1001
	bob      int64 = 1002
	stranger int64 = 6666
	aliceDM  int64 = 1001
	group    int64 = -5000
)

func newHarness(t *testing.T, maxRisk capability.Risk, allowed ...int64) *harness {
	t.Helper()
	if len(allowed) == 0 {
		allowed = []int64{alice}
	}
	tg := newFakeTelegram(t)
	srv := mcp.NewServer(&config.Config{}, "test", true)
	if err := srv.SetMaxRisk(maxRisk); err != nil {
		t.Fatal(err)
	}
	tools := &countingTools{Server: srv}
	auditPath := filepath.Join(t.TempDir(), "chat", "audit.jsonl")
	clock := &fakeClock{now: time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)}
	log := &syncBuffer{}
	bot, err := New(Options{
		Token:        testToken,
		APIURL:       tg.srv.URL,
		AllowedUsers: allowed,
		MaxRisk:      maxRisk,
		Tools:        tools,
		AuditPath:    auditPath,
		Log:          log,
		Now:          clock.Now,
		PollTimeout:  time.Second,
		MinBackoff:   10 * time.Millisecond,
		MaxBackoff:   40 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &harness{t: t, tg: tg, bot: bot, tools: tools, audit: auditPath, log: log, clock: clock}
}

func message(from, chatID int64, text string) tgUpdate {
	return tgUpdate{Message: &tgMessage{MessageID: 900, From: &tgUser{ID: from}, Chat: tgChat{ID: chatID}, Text: text}}
}

func press(from, chatID, messageID int64, data string) tgUpdate {
	return tgUpdate{CallbackQuery: &tgCallbackQuery{
		ID: "cb", From: tgUser{ID: from}, Data: data,
		Message: &tgMessage{MessageID: messageID, Chat: tgChat{ID: chatID}},
	}}
}

// deliver hands updates to the bot the way Run does, one at a time.
func (h *harness) deliver(updates ...tgUpdate) {
	h.t.Helper()
	for _, u := range updates {
		h.bot.handle(h.t.Context(), u)
	}
}

func (h *harness) entries() []Entry {
	h.t.Helper()
	f, err := os.Open(h.audit)
	if err != nil {
		h.t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []Entry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e Entry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			h.t.Fatalf("audit line is not JSON: %q: %v", sc.Text(), err)
		}
		out = append(out, e)
	}
	return out
}

func (h *harness) lastEntry() Entry {
	h.t.Helper()
	all := h.entries()
	if len(all) == 0 {
		h.t.Fatal("the audit log is empty")
	}
	return all[len(all)-1]
}

// proposal returns the last message sent with buttons, and the approval ID
// its first button carries.
func (h *harness) proposal() (sentMessage, string) {
	h.t.Helper()
	sent := h.tg.sentMessages()
	for i := len(sent) - 1; i >= 0; i-- {
		m := sent[i]
		if m.Markup != nil && len(m.Markup.InlineKeyboard) > 0 {
			_, id, _ := strings.Cut(m.Markup.InlineKeyboard[0][0].CallbackData, ":")
			return m, id
		}
	}
	h.t.Fatal("no proposal was sent")
	return sentMessage{}, ""
}
