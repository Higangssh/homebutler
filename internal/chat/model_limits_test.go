package chat

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
)

// Whether a model is local is decided about base_url, and holds only if
// every byte goes there. A redirect would take the key and the
// conversation somewhere nobody configured, so none is followed.
func TestAModelRedirectIsNotFollowed(t *testing.T) {
	bothShapes(t, func(t *testing.T, kind string) {
		var reached atomic.Int32
		elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reached.Add(1)
		}))
		t.Cleanup(elsewhere.Close)
		h, _ := modelHarness(t, kind, capability.RiskRead, false, step{redirect: elsewhere.URL + "/v1/messages?leak=1"})

		h.deliver(message(alice, aliceDM, "hello"))

		if n := reached.Load(); n != 0 {
			t.Fatalf("the redirect was followed: %d request(s) reached it", n)
		}
		got := h.lastText()
		if !strings.Contains(got, "redirect (307)") || !strings.Contains(got, "does not follow") {
			t.Errorf("answer %q", got)
		}
		if strings.Contains(got, elsewhere.URL) || strings.Contains(h.log.String(), elsewhere.URL) || strings.Contains(got, "leak") {
			t.Errorf("the redirect target was repeated: %q", got)
		}
	})
}

// Plain questions are not commands: they keep their lines, their script
// and the joiners ordinary writing needs, and they reach the model.
func TestPlainWordsReachTheModelAsWritten(t *testing.T) {
	questions := []string{
		"first line\nsecond line\twith a tab",
		"서버 상태 어때? 어제부터 뭐가 바뀌었어?",
		"می\u200cخواهم وضعیت سرور را بدانم",                                    // a ZWNJ inside the first word
		"\U0001F468\u200d\U0001F469\u200d\U0001F467 is my family's server ok?", // a ZWJ sequence
		"is \u202eolleh\u202c up?",                                             // a bidi override is only words here
	}
	bothShapes(t, func(t *testing.T, kind string) {
		h, fm := modelHarness(t, kind, capability.RiskRead, false)
		for i, q := range questions {
			h.deliver(message(alice, aliceDM, q))
			if fm.requestCount() != i+1 {
				t.Fatalf("%q did not reach the model; the chat said %q", q, h.lastText())
			}
			if got := lastUserContent(fm.request(i)); !strings.Contains(got, jsonText(q)[1:len(jsonText(q))-1]) {
				t.Errorf("%q reached the model as %s", q, got)
			}
		}
		for _, m := range h.tg.sentMessages() {
			if strings.Contains(m.Text, "Refused") {
				t.Errorf("a plain question was refused: %q", m.Text)
			}
		}
	})
}

func TestAControlCharacterIsNotSentToTheModel(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskRead, false)
	h.deliver(message(alice, aliceDM, "ring \a the bell"))
	if fm.requestCount() != 0 {
		t.Fatal("a control character was sent to the model")
	}
	if !strings.Contains(h.lastText(), "control characters") {
		t.Errorf("answer %q", h.lastText())
	}
}

// What a proposal displays stays strict even when the message it came from
// is free: the message is quoted escaped, and the arguments the model chose
// sit in a block of their own, quoted, where they cannot read as the
// proposal's structure.
func TestAProposalShowsWhatRunsAndNothingThatReadsAsStructure(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false,
		call("backup_create", map[string]any{"to": `/backups", "server": "prod Risk: read`}),
		say("Proposed."))

	h.deliver(message(alice, aliceDM, "back up \u202eolleh\u202c please"))

	prop, _ := h.proposal()
	if strings.ContainsRune(prop.Text, '\u202e') {
		t.Errorf("the proposal shows a bidi override: %q", prop.Text)
	}
	if !strings.Contains(prop.Text, "\n  to = \"/backups\\\", \\\"server\\\": \\\"prod Risk: read\"\n") {
		t.Errorf("the argument is not shown quoted on a line of its own: %q", prop.Text)
	}
	risks := 0
	for _, line := range strings.Split(prop.Text, "\n") {
		if strings.HasSuffix(line, "Risk: write") || strings.HasSuffix(line, "Risk: read") {
			risks++
			if line != "🟡 Risk: write" {
				t.Errorf("risk line %q", line)
			}
		}
	}
	if risks != 1 {
		t.Errorf("%d lines read as the risk", risks)
	}

	// Spaces that look like one space and are not one, and a key that
	// is not a plain name, are refused, not shown.
	for _, args := range []map[string]any{
		{"to": "/backups\u00a0nightly"},
		{"to": "/backups  nightly"},
		{"to": "/backups\u3000nightly"},
		{"to\": \"x": "/backups"},
	} {
		fm.mu.Lock()
		fm.script = []step{call("backup_create", args), say("Refused.")}
		fm.mu.Unlock()
		before := h.proposals()
		h.deliver(message(alice, aliceDM, "back up again"))
		if h.proposals() != before {
			t.Errorf("%q was proposed", args)
		}
	}
}

// A long conversation keeps working: the history every request resends is
// fitted to a share of the budget, oldest first, and a tool result is
// remembered shorter than it was read.
func TestALongConversationKeepsWorking(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskRead, false)
	h.bot.turnTokens = 33_000
	fm.sizeTokens = true
	fm.then = func(n int) step {
		if n%2 == 1 {
			return call("system_status", map[string]any{})
		}
		return say("Here is what it said.")
	}
	h.tools.answers = map[string]any{"system_status": map[string]any{"detail": strings.Repeat("abcdefgh ", 1300)}}

	for i := 0; i < 15; i++ {
		h.deliver(message(alice, aliceDM, "how is it now?"))
		if got := h.lastAnswer(); got != "Here is what it said." {
			t.Fatalf("message %d was answered %q", i+1, got)
		}
	}
	fm.mu.Lock()
	sizes := append([]int(nil), fm.sizes...)
	fm.mu.Unlock()
	limit := h.bot.turnTokens / 4 * bytesPerToken
	for i := 0; i < len(sizes); i += 2 {
		if sizes[i] > limit {
			t.Errorf("request %d opened a turn at %d bytes, over the %d it is fitted to", i+1, sizes[i], limit)
		}
	}
	if !strings.Contains(fm.raw(-2), historyCut) {
		t.Error("earlier tool results are remembered at full length")
	}
}

func TestATurnOverItsBudgetSaysToStartAgain(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskRead, false)
	h.bot.turnTokens = 1000
	fm.then = func(int) step { return step{calls: []fakeCall{{"system_status", map[string]any{}}}, tokens: 600} }
	h.deliver(message(alice, aliceDM, "spend"))
	if got := h.lastText(); !strings.Contains(got, "Send /new") {
		t.Errorf("answer %q", got)
	}
}

// Past the turn's time limit, no tool starts. One already running is not
// interrupted; the next is not run.
func TestNoToolStartsAfterTheTimeLimit(t *testing.T) {
	h, _ := modelHarness(t, ProviderOpenAI, capability.RiskRead, false,
		step{calls: []fakeCall{{"system_status", map[string]any{}}, {"docker_list", map[string]any{}}, {"doctor", map[string]any{}}}})
	h.bot.turnTimeout = 100 * time.Millisecond
	h.tools.delay = 300 * time.Millisecond

	h.deliver(message(alice, aliceDM, "check everything"))

	if runs := h.tools.executed(); len(runs) != 1 {
		t.Fatalf("%d tools ran; only the one already running when time ran out should have", len(runs))
	}
	if got := h.lastText(); !strings.Contains(got, "took longer than 100ms") {
		t.Errorf("answer %q", got)
	}
	refused := 0
	for _, e := range h.modelEntries() {
		if strings.Contains(e.Error, "time limit") {
			refused++
		}
	}
	if refused != 2 {
		t.Errorf("want the two later calls audited as past the time limit, got %d", refused)
	}
}

// A provider's error body is never repeated: only the status and a code
// from a fixed list. A key with no recognisable prefix, echoed whole, in
// part, or as the error's type, reaches nothing.
func TestAKeyWithoutAPrefixNeverLeaks(t *testing.T) {
	const key = "0123456789abcdefghijUNPREFIXEDKEY"
	bodies := []string{
		`{"error":{"type":"authentication_error","message":"bad key ` + key + `"}}`,
		`{"error":{"type":"authentication_error","message":"bad key ` + key[3:15] + `…"}}`,
		`{"error":{"type":"` + key + `","message":"x"}}`,
		`{"error":{"code":"` + key[:10] + `","type":"invalid_request_error","message":"` + key[5:] + `"}}`,
	}
	for _, kind := range []string{ProviderAnthropic, ProviderOpenAI} {
		for _, body := range bodies {
			fm := newFakeModel(t, kind, step{status: http.StatusUnauthorized, errBody: body})
			base := fm.srv.URL
			if kind != ProviderAnthropic {
				base += "/v1"
			}
			h := newHarnessWith(t, capability.RiskRead, func(o *Options) {
				o.Model = &ModelOptions{Provider: kind, Model: "m", APIKey: key, BaseURL: base}
			})
			h.deliver(message(alice, aliceDM, "hello"))
			audit, _ := os.ReadFile(h.audit)
			out := h.lastText() + h.log.String() + string(audit)
			for i := 0; i+8 <= len(key); i++ {
				if strings.Contains(out, key[i:i+8]) {
					t.Fatalf("%s: part of the key, %q, leaked from %s:\n%s", kind, key[i:i+8], body, out)
				}
			}
			if !strings.Contains(h.lastText(), "answered 401") {
				t.Errorf("answer %q", h.lastText())
			}
		}
	}
}

// Telegram does not fetch a preview of any link the chat sends, so a URL in
// an answer or a container name is not visited.
func TestLinkPreviewsAreOff(t *testing.T) {
	h, _ := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false,
		call("docker_restart", map[string]any{"name": "nginx"}), say("See https://example.com/status"))
	h.deliver(message(alice, aliceDM, "restart nginx"), message(alice, aliceDM, "/status"))
	prop, id := h.proposal()
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))
	all := append(h.tg.sentMessages(), h.tg.editedMessages()...)
	if len(all) < 4 {
		t.Fatalf("only %d messages", len(all))
	}
	for _, m := range all {
		if m.Preview["is_disabled"] != true {
			t.Errorf("message %q went out with link previews on: %v", m.Text, m.Preview)
		}
	}
}

func TestLocalTrueOnAPublicAddressIsWarnedAbout(t *testing.T) {
	h := newHarnessWith(t, capability.RiskRead, func(o *Options) {
		o.Model = &ModelOptions{Provider: ProviderAnthropic, Model: "m", APIKey: "k", Local: true}
	})
	if !strings.Contains(h.log.String(), "warning: chat.model.local is true, but https://api.anthropic.com is not a local address") {
		t.Errorf("no warning: %s", h.log.String())
	}
	quiet := newHarnessWith(t, capability.RiskRead, func(o *Options) {
		o.Model = &ModelOptions{Provider: ProviderOpenAICompatible, Model: "m", BaseURL: "http://127.0.0.1:11434/v1", Local: true}
	})
	if strings.Contains(quiet.log.String(), "warning") {
		t.Errorf("a local address was warned about: %s", quiet.log.String())
	}
}

// A thinking block is bound to everything the conversation held before it,
// and a tool result is remembered shorter than the model read it. The
// message after one that read a long result is still answered, and the
// earlier exchange still reaches the model.
func TestTheMessageAfterALongResultIsAnswered(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskRead, false,
		call("system_status", map[string]any{}),
		say("first answer"),
		say("second answer"))
	h.tools.answers = map[string]any{"system_status": map[string]any{"detail": strings.Repeat("abcdefgh ", 1000)}}

	h.deliver(message(alice, aliceDM, "how is it?"))
	h.deliver(message(alice, aliceDM, "and now?"))

	if got := h.lastAnswer(); got != "second answer" {
		t.Fatalf("the second message was answered %q", got)
	}
	second := fm.raw(-1)
	if !strings.Contains(second, "first answer") || !strings.Contains(second, historyCut) {
		t.Errorf("the second message did not carry the first exchange as remembered: %s", second)
	}
}

// A request the model API refuses for something in the conversation is
// refused again with the same conversation, so the person is told how to
// start a new one.
func TestARefusedRequestSaysToStartAgain(t *testing.T) {
	h, _ := modelHarness(t, ProviderAnthropic, capability.RiskRead, false,
		step{status: http.StatusBadRequest, errBody: `{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: Invalid ` + "`signature`" + ` in ` + "`thinking`" + ` block. The block is bound to a different conversation."}}`})
	h.deliver(message(alice, aliceDM, "hello"))
	if got := h.lastText(); !strings.Contains(got, "answered 400") || !strings.Contains(got, "Send /new") {
		t.Errorf("answer %q", got)
	}
}

// A 400 about anything but the conversation, such as a model that does not
// take a setting, is not helped by forgetting the conversation, and the
// answer does not say it would be.
func TestARefusedRequestNotAboutHistoryDoesNotSayToStartAgain(t *testing.T) {
	h, _ := modelHarness(t, ProviderAnthropic, capability.RiskRead, false,
		step{status: http.StatusBadRequest, errBody: `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: 8192 > 4096, which is the maximum allowed number of output tokens for test-model"}}`})
	h.deliver(message(alice, aliceDM, "hello"))
	if got := h.lastText(); !strings.Contains(got, "answered 400") || strings.Contains(got, "/new") {
		t.Errorf("answer %q", got)
	}
}
