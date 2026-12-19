package chat

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
)

var overloaded = step{status: 529, errBody: `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`}

// fastRetries shortens the wait between retries for one test, and the room
// a retry needs before the deadline.
func fastRetries(t *testing.T) {
	t.Helper()
	backoff, room := retryBackoff, retryMinRoom
	retryBackoff, retryMinRoom = time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { retryBackoff, retryMinRoom = backoff, room })
}

// cacheMarks lists where request i put a cache breakpoint: "system.N",
// "tools.N" or "messages.N.content.M".
func (f *fakeModel) cacheMarks(i int) []string {
	f.t.Helper()
	req := f.request(i)
	var out []string
	marked := func(v any) bool {
		m, _ := v.(map[string]any)
		return m["cache_control"] != nil
	}
	sys, _ := req["system"].([]any)
	for j, b := range sys {
		if marked(b) {
			out = append(out, "system."+itoa(j))
		}
	}
	tools, _ := req["tools"].([]any)
	for j, b := range tools {
		if marked(b) {
			out = append(out, "tools."+itoa(j))
		}
	}
	msgs, _ := req["messages"].([]any)
	for j, m := range msgs {
		content, _ := m.(map[string]any)["content"].([]any)
		for k, b := range content {
			if marked(b) {
				out = append(out, "messages."+itoa(j)+".content."+itoa(k))
			}
		}
	}
	return out
}

var itoa = strconv.Itoa

// The tools and system prompt, the same on every request, are cached with
// one breakpoint after the system prompt, and the conversation so far with
// one on its last block. The second moves with each request, and moving it
// does not unbind the thinking the answer before it carried.
func TestAnthropicRequestsMarkTheirCachedPrefix(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskRead, false,
		call("system_status", map[string]any{}), say("all fine"))
	h.deliver(message(alice, aliceDM, "how is it"))
	if got := h.lastText(); got != "all fine" {
		t.Fatalf("answer %q", got)
	}
	if n := fm.requestCount(); n != 2 {
		t.Fatalf("%d requests, want 2", n)
	}
	// The first request: the question is message 0.
	if got, want := strings.Join(fm.cacheMarks(0), " "), "system.0 messages.0.content.0"; got != want {
		t.Errorf("first request marked %q, want %q", got, want)
	}
	// The second: question, answer with its call, the call's result.
	if got, want := strings.Join(fm.cacheMarks(1), " "), "system.0 messages.2.content.0"; got != want {
		t.Errorf("second request marked %q, want %q", got, want)
	}
	if _, ok := fm.request(1)["system"].([]any); !ok {
		t.Errorf("system was sent as %T, not as blocks", fm.request(1)["system"])
	}
}

// Wording an alert is one request with no tools: a cache it would never
// read is not written.
func TestAlertWordingMarksNoCache(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false, say("worded"))
	h.sendAlert(demoIncident(), alertRestart)
	if fm.requestCount() == 0 {
		t.Fatal("the model was not asked")
	}
	if raw := fm.raw(0); strings.Contains(raw, "cache_control") {
		t.Errorf("the alert request set a cache breakpoint: %s", raw)
	}
}

func TestOpenAIRequestsMarkNoCache(t *testing.T) {
	h, fm := modelHarness(t, ProviderOpenAI, capability.RiskRead, false,
		call("system_status", map[string]any{}), say("all fine"))
	h.deliver(message(alice, aliceDM, "how is it"))
	for i := 0; i < fm.requestCount(); i++ {
		if raw := fm.raw(i); strings.Contains(raw, "cache_control") {
			t.Errorf("request %d set a cache breakpoint: %s", i, raw)
		}
	}
}

// Tokens read from the cache or written to it are tokens the model read,
// and count toward the turn's budget like any other.
func TestCachedTokensCountTowardTheTurnBudget(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskRead, false)
	h.bot.turnTokens = 1000
	fm.then = func(int) step {
		return step{calls: []fakeCall{{"system_status", map[string]any{}}}, tokens: 10, cacheRead: 400, cacheWrite: 200}
	}
	h.deliver(message(alice, aliceDM, "spend"))
	if got := h.lastText(); !strings.Contains(got, "used more than 1000 tokens") {
		t.Errorf("answer %q", got)
	}
	if n := fm.requestCount(); n != 2 {
		t.Errorf("%d requests; the budget should stop the turn after 2", n)
	}
}

// An API that is busy is asked again, and the answer that follows is the
// answer.
func TestAnOverloadedModelIsAskedAgain(t *testing.T) {
	fastRetries(t)
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskRead, false, overloaded, overloaded, say("there it is"))
	h.deliver(message(alice, aliceDM, "hello"))
	if got := h.lastText(); got != "there it is" {
		t.Errorf("answer %q", got)
	}
	if n := fm.requestCount(); n != 3 {
		t.Errorf("%d requests, want 3", n)
	}
}

// Two retries, then the error is the answer.
func TestAnOverloadedModelIsAskedAtMostThreeTimes(t *testing.T) {
	fastRetries(t)
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskRead, false)
	fm.then = func(int) step { return overloaded }
	h.deliver(message(alice, aliceDM, "hello"))
	if got := h.lastText(); !strings.Contains(got, "answered 529 (overloaded_error)") {
		t.Errorf("answer %q", got)
	}
	if n := fm.requestCount(); n != 3 {
		t.Errorf("%d requests, want 3", n)
	}
}

// A busy alert's wording is retried too, so the alert keeps its words.
func TestAnAlertIsWordedAfterAnOverload(t *testing.T) {
	fastRetries(t)
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false, overloaded, say("Nextcloud restarted after an update."))
	h.sendAlert(demoIncident(), alertRestart)
	text := h.alertMessages()[0].Text
	if !strings.Contains(text, "Nextcloud restarted after an update.") || strings.Contains(text, "The model did not word this") {
		t.Errorf("alert:\n%s", text)
	}
	if n := fm.requestCount(); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
}

// A retry that could not finish before the turn's deadline is not made:
// the person is told now rather than after a wait that ends in nothing.
func TestARetryDoesNotRunPastTheDeadline(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskRead, false)
	fm.then = func(int) step { return overloaded }
	// One second of backoff, and five seconds of room, do not fit in three.
	h.bot.turnTimeout = 3 * time.Second
	start := time.Now()
	h.deliver(message(alice, aliceDM, "hello"))
	if took := time.Since(start); took > time.Second {
		t.Errorf("the answer took %s: it waited for a retry with no room for it", took)
	}
	if n := fm.requestCount(); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
	if got := h.lastText(); !strings.Contains(got, "answered 529") {
		t.Errorf("answer %q", got)
	}
}

func TestRetryWait(t *testing.T) {
	far, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	near, cancelNear := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancelNear()
	for _, c := range []struct {
		name    string
		ctx     context.Context
		err     error
		attempt int
		want    time.Duration
		retry   bool
	}{
		{"529", far, &modelError{Status: 529}, 0, time.Second, true},
		{"529 second retry doubles", far, &modelError{Status: 529}, 1, 2 * time.Second, true},
		{"529 third retry", far, &modelError{Status: 529}, 2, 0, false},
		{"500", far, &modelError{Status: 500}, 0, time.Second, true},
		{"503", far, &modelError{Status: 503}, 0, time.Second, true},
		{"500 the API says not to", far, &modelError{Status: 500, shouldRetry: "false"}, 0, 0, false},
		{"504", far, &modelError{Status: 504}, 0, 0, false},
		{"429 with retry-after", far, &modelError{Status: 429, retryAfter: 3 * time.Second}, 0, 3 * time.Second, true},
		{"429 without retry-after is a spend cap", far, &modelError{Status: 429}, 0, 0, false},
		{"429 retry-after too long", far, &modelError{Status: 429, retryAfter: time.Minute}, 0, 0, false},
		{"400", far, &modelError{Status: 400, shouldRetry: "true"}, 0, 0, false},
		{"401", far, &modelError{Status: 401}, 0, 0, false},
		{"not an API error", far, errors.New("could not reach anthropic"), 0, 0, false},
		{"no room before the deadline", near, &modelError{Status: 529}, 0, 0, false},
	} {
		got, ok := retryWait(c.ctx, c.err, c.attempt)
		if ok != c.retry || got != c.want {
			t.Errorf("%s: %s, %v; want %s, %v", c.name, got, ok, c.want, c.retry)
		}
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Duration{
		"":                              0,
		"7":                             7 * time.Second,
		"0.5":                           500 * time.Millisecond,
		"-1":                            0,
		"soon":                          0,
		"Sat, 19 Dec 2026 12:00:09 GMT": 9 * time.Second,
		"Sat, 19 Dec 2026 11:00:00 GMT": 0,
	} {
		if got := parseRetryAfter(in, now); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

// An answer cut at max tokens before it said anything is all thinking,
// and remembered without its thinking it would be an assistant message
// with no content, which the API refuses on every message after it.
func TestAnAnswerWithNoWordsIsNotRemembered(t *testing.T) {
	bothShapes(t, func(t *testing.T, kind string) {
		h, fm := modelHarness(t, kind, capability.RiskRead, false, step{stop: "max_tokens"}, say("second"))
		h.deliver(message(alice, aliceDM, "first"))
		h.deliver(message(alice, aliceDM, "again"))
		if got := h.lastText(); got != "second" {
			t.Fatalf("answer %q", got)
		}
		if n := countRole(fm.request(1), "assistant"); n != 0 {
			t.Errorf("the second request carried %d assistant message(s) from an answer with no words: %s", n, fm.raw(1))
		}
	})
}
