package chat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
)

const testAPIKey = "sk-ant-test-0123456789abcdefSECRET"

// step is one scripted answer from a fake model: words, tool calls, or an
// HTTP error. The fake writes it in whichever API shape it speaks.
type step struct {
	text   string
	calls  []fakeCall
	tokens int
	// status and errBody make the answer an API error.
	status  int
	errBody string
	// delay holds the answer back, for the turn's time limit.
	delay time.Duration
	// stop overrides the stop reason: "refusal" or "max_tokens".
	stop string
	// redirect answers 307 to this address.
	redirect string
	// header is set on the answer, such as retry-after on an error.
	header map[string]string
	// cacheRead and cacheWrite are reported as Anthropic's cache usage,
	// on top of tokens.
	cacheRead, cacheWrite int
}

type fakeCall struct {
	name string
	args map[string]any
}

func say(text string) step { return step{text: text} }

func call(name string, args map[string]any) step {
	return step{calls: []fakeCall{{name, args}}}
}

// fakeModel is the Anthropic Messages API or OpenAI's chat completions API,
// answering from a script. Every request body is kept so a test can read
// what the model was sent: the tools it was offered, and what came back.
type fakeModel struct {
	t      *testing.T
	kind   string
	srv    *httptest.Server
	mu     sync.Mutex
	script []step
	// then answers once the script is used up.
	then     func(n int) step
	requests []map[string]any
	// sizeTokens reports each request's tokens as its size in bytes over
	// three, the way a long conversation grows its cost.
	sizeTokens bool
	sizes      []int
	headers    []http.Header
	paths      []string
	nextID     int
}

func newFakeModel(t *testing.T, kind string, script ...step) *fakeModel {
	t.Helper()
	f := &fakeModel{t: t, kind: kind, script: script}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeModel) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var req map[string]any
	_ = json.Unmarshal(body, &req)
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.headers = append(f.headers, r.Header.Clone())
	f.paths = append(f.paths, r.URL.Path)
	f.sizes = append(f.sizes, len(body))
	sizeTokens := f.sizeTokens
	n := len(f.requests)
	if f.kind == ProviderAnthropic {
		if bad := unboundThinking(req); bad != "" {
			// Refused before the script moves on, as the API refuses it
			// before the model reads anything.
			f.mu.Unlock()
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": map[string]any{
				"type":    "invalid_request_error",
				"message": bad + ": Invalid `signature` in `thinking` block. The block is bound to a different conversation.",
			}})
			return
		}
	}
	var s step
	switch {
	case len(f.script) > 0:
		s, f.script = f.script[0], f.script[1:]
	case f.then != nil:
		s = f.then(n)
	default:
		s = say("done")
	}
	f.mu.Unlock()

	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-r.Context().Done():
			return
		}
	}
	if s.redirect != "" {
		http.Redirect(w, r, s.redirect, http.StatusTemporaryRedirect)
		return
	}
	if sizeTokens {
		s.tokens = len(body) / 3
	}
	for k, v := range s.header {
		w.Header().Set(k, v)
	}
	if s.status != 0 {
		w.WriteHeader(s.status)
		_, _ = io.WriteString(w, s.errBody)
		return
	}
	if s.tokens == 0 {
		s.tokens = 100
	}
	w.Header().Set("Content-Type", "application/json")
	if f.kind == ProviderAnthropic {
		_ = json.NewEncoder(w).Encode(f.anthropicAnswer(s, thinkingSignature(req["messages"], []any{})))
	} else {
		_ = json.NewEncoder(w).Encode(f.openAIAnswer(s))
	}
}

func (f *fakeModel) id() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	return fmt.Sprintf("call_%d", f.nextID)
}

// thinkingSignature is what the fake signs a thinking block with: a hash of
// every message before it and of the blocks before it in its own message.
// The API binds a block's signature to the conversation it was made in the
// same way, and refuses it when anything before it has changed.
// A cache breakpoint is not part of what is signed: where it goes moves
// with every request, as the API's own automatic caching moves it.
func thinkingSignature(before any, blocks []any) string {
	a, _ := json.Marshal(withoutCacheControl(before))
	b, _ := json.Marshal(withoutCacheControl(blocks))
	sum := sha256.Sum256(append(append(a, 0), b...))
	return "sig-" + hex.EncodeToString(sum[:8])
}

// withoutCacheControl is v with every cache_control key left out.
func withoutCacheControl(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			if k != "cache_control" {
				out[k] = withoutCacheControl(x)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = withoutCacheControl(x)
		}
		return out
	}
	return v
}

// unboundThinking names the first thinking block in a request whose
// signature does not match what came before it, or is "" when they all do.
func unboundThinking(req map[string]any) string {
	msgs, _ := req["messages"].([]any)
	for i, m := range msgs {
		msg, _ := m.(map[string]any)
		if msg["role"] != "assistant" {
			continue
		}
		content, _ := msg["content"].([]any)
		for j, c := range content {
			block, _ := c.(map[string]any)
			if block["type"] != "thinking" {
				continue
			}
			if block["signature"] != thinkingSignature(msgs[:i], content[:j]) {
				return fmt.Sprintf("messages.%d.content.%d", i, j)
			}
		}
	}
	return ""
}

func (f *fakeModel) anthropicAnswer(s step, signature string) map[string]any {
	// A thinking block first, as current Claude models send one, signed
	// for the conversation it answered: it has to come back unchanged on
	// the next request, and only after exactly what came before it.
	content := []any{map[string]any{"type": "thinking", "thinking": "", "signature": signature}}
	if s.text != "" {
		content = append(content, map[string]any{"type": "text", "text": s.text})
	}
	stop := "end_turn"
	for _, c := range s.calls {
		content = append(content, map[string]any{"type": "tool_use", "id": f.id(), "name": c.name, "input": c.args})
		stop = "tool_use"
	}
	if s.stop != "" {
		stop = s.stop
	}
	return map[string]any{
		"id": "msg_1", "type": "message", "role": "assistant", "content": content, "stop_reason": stop,
		"usage": map[string]any{"input_tokens": s.tokens / 2, "output_tokens": s.tokens - s.tokens/2,
			"cache_read_input_tokens": s.cacheRead, "cache_creation_input_tokens": s.cacheWrite},
	}
}

func (f *fakeModel) openAIAnswer(s step) map[string]any {
	msg := map[string]any{"role": "assistant", "content": s.text}
	finish := "stop"
	var calls []any
	for _, c := range s.calls {
		args, _ := json.Marshal(c.args)
		calls = append(calls, map[string]any{"id": f.id(), "type": "function",
			"function": map[string]any{"name": c.name, "arguments": string(args)}})
		finish = "tool_calls"
	}
	if len(calls) > 0 {
		msg["tool_calls"] = calls
	}
	switch s.stop {
	case "refusal":
		msg["refusal"] = "I can't help with that."
	case "max_tokens":
		finish = "length"
	}
	return map[string]any{
		"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finish}},
		"usage":   map[string]any{"total_tokens": s.tokens},
	}
}

func (f *fakeModel) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *fakeModel) request(i int) map[string]any {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if i < 0 {
		i += len(f.requests)
	}
	if i < 0 || i >= len(f.requests) {
		f.t.Fatalf("no request %d; the model was asked %d times", i, len(f.requests))
	}
	return f.requests[i]
}

// raw is request i as JSON text, for looking for a string anywhere in it.
func (f *fakeModel) raw(i int) string {
	b, _ := json.Marshal(f.request(i))
	return string(b)
}

// offered lists the tool names request i offered, with each tool's
// argument names.
func (f *fakeModel) offered(i int) map[string][]string {
	req := f.request(i)
	out := map[string][]string{}
	tools, _ := req["tools"].([]any)
	for _, t := range tools {
		m := t.(map[string]any)
		var name string
		var schema map[string]any
		if f.kind == ProviderAnthropic {
			name, _ = m["name"].(string)
			schema, _ = m["input_schema"].(map[string]any)
		} else {
			fn := m["function"].(map[string]any)
			name, _ = fn["name"].(string)
			schema, _ = fn["parameters"].(map[string]any)
		}
		props, _ := schema["properties"].(map[string]any)
		var args []string
		for k := range props {
			args = append(args, k)
		}
		out[name] = args
	}
	return out
}

// modelHarness is a harness whose bot answers plain words with a fake
// model of the given kind.
func modelHarness(t *testing.T, kind string, maxRisk capability.Risk, local bool, script ...step) (*harness, *fakeModel) {
	t.Helper()
	fm := newFakeModel(t, kind, script...)
	base := fm.srv.URL
	if kind != ProviderAnthropic {
		base += "/v1"
	}
	h := newHarnessWith(t, maxRisk, func(o *Options) {
		o.Model = &ModelOptions{Provider: kind, Model: "test-model", APIKey: testAPIKey, BaseURL: base, Local: local}
	})
	return h, fm
}

// bothShapes runs a test once against each API shape.
func bothShapes(t *testing.T, test func(t *testing.T, kind string)) {
	for _, kind := range []string{ProviderAnthropic, ProviderOpenAI} {
		t.Run(kind, func(t *testing.T) { test(t, kind) })
	}
}

// lastText is the text of the last message sent to the chat.
func (h *harness) lastText() string {
	h.t.Helper()
	sent := h.tg.sentMessages()
	if len(sent) == 0 {
		h.t.Fatal("nothing was sent to the chat")
	}
	return sent[len(sent)-1].Text
}

// lastAnswer is what the model said in the last message sent, which has to
// end with its name.
func (h *harness) lastAnswer() string {
	h.t.Helper()
	said, ok := strings.CutSuffix(h.lastText(), "\n\n🤖 Written by test-model")
	if !ok {
		h.t.Fatalf("a model's answer does not say so: %q", h.lastText())
	}
	return said
}

// proposals counts the messages sent with buttons.
func (h *harness) proposals() int {
	n := 0
	for _, m := range h.tg.sentMessages() {
		if m.Markup != nil && len(m.Markup.InlineKeyboard) > 0 {
			n++
		}
	}
	return n
}

// modelEntries are the audit lines a model's calls made.
func (h *harness) modelEntries() []Entry {
	var out []Entry
	for _, e := range h.entries() {
		if e.Via == viaModel && e.Tool != "" {
			out = append(out, e)
		}
	}
	return out
}

// lastUserContent is what the last user message of a request said, in
// either shape, as text.
func lastUserContent(req map[string]any) string {
	msgs, _ := req["messages"].([]any)
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i].(map[string]any)
		if m["role"] != "user" {
			continue
		}
		b, _ := json.Marshal(m["content"])
		return string(b)
	}
	return ""
}

func countRole(req map[string]any, role string) int {
	msgs, _ := req["messages"].([]any)
	n := 0
	for _, m := range msgs {
		if m.(map[string]any)["role"] == role {
			n++
		}
	}
	return n
}

func hasString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
