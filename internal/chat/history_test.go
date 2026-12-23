package chat

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
)

// The model is told, outside any tool result, that an earlier result was
// shortened after its answer was written, and to call the tool again for
// detail rather than take that answer back. A real Haiku did take it back
// with only the marker to go on.
func TestTheModelIsToldToCallAgainRatherThanRetract(t *testing.T) {
	for _, kind := range []string{ProviderAnthropic, ProviderOpenAI} {
		h, fm := modelHarness(t, kind, capability.RiskRead, false,
			call("doctor", map[string]any{}),
			say("first answer"),
			say("second answer"))
		h.deliver(message(alice, aliceDM, "is the server ok?"))
		h.deliver(message(alice, aliceDM, "how many warnings did doctor report?"))
		// OpenAI's API takes the system prompt as the first message.
		field := "messages"
		if kind == ProviderAnthropic {
			field = "system"
		}
		system, _ := json.Marshal(fm.request(-1)[field])
		for _, want := range []string{
			"tool results from earlier messages are kept shortened",
			"Your earlier answers were written from the results as they were sent, so a shortened result is no reason to doubt them; the server may have changed since, so call a tool again when the question is about now.",
			"call the tool again instead of saying an earlier answer was not confirmed",
		} {
			if !strings.Contains(string(system), want) {
				t.Errorf("%s: the system prompt does not say %q", kind, want)
			}
		}
	}
}

// toolResults lists the content of every tool result request i carried,
// in order.
func (f *fakeModel) toolResults(i int) []string {
	f.t.Helper()
	var out []string
	msgs, _ := f.request(i)["messages"].([]any)
	for _, m := range msgs {
		content, _ := m.(map[string]any)["content"].([]any)
		for _, b := range content {
			block, _ := b.(map[string]any)
			if block["type"] == "tool_result" {
				s, _ := block["content"].(string)
				out = append(out, s)
			}
		}
	}
	return out
}

// A follow-up question carries the latest exchange's doctor-sized result as
// the model read it, not a shortened copy it would take for all it saw and
// retract its answer over. Once another exchange comes after it, the result
// is cut as before and says so. Each turn's thinking is signed over those
// results, and every message after them is still answered.
func TestAFollowUpCarriesTheLatestResultWhole(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskRead, false,
		call("doctor", map[string]any{}),
		say("first answer"),
		call("system_status", map[string]any{}),
		say("second answer"),
		say("third answer"))
	h.tools.answers = map[string]any{
		"doctor":        map[string]any{"detail": strings.Repeat("backups ", 435)},
		"system_status": map[string]any{"detail": strings.Repeat("crashed ", 435)},
	}

	h.deliver(message(alice, aliceDM, "is the server ok?"))
	h.deliver(message(alice, aliceDM, "and what about the crashed one?"))
	h.deliver(message(alice, aliceDM, "thanks"))
	if got := h.lastAnswer(); got != "third answer" {
		t.Fatalf("the third message was answered %q", got)
	}

	doctor := fm.toolResults(1)[0]
	status := fm.toolResults(3)[1]
	if len(doctor) < 3400 || len(doctor) > maxLatestResult {
		t.Fatalf("the doctor result was read at %d bytes, want 3400 to %d", len(doctor), maxLatestResult)
	}
	if got := fm.toolResults(2)[0]; got != doctor {
		t.Errorf("the follow-up carried the doctor result as\n%s\nnot as it was read:\n%s", got, doctor)
	}
	last := fm.toolResults(-1)
	if len(last) != 2 {
		t.Fatalf("the third message carried %d tool results, want 2", len(last))
	}
	if last[1] != status {
		t.Errorf("the latest result was remembered as\n%s\nnot as it was read:\n%s", last[1], status)
	}
	if want := doctor[:maxHistoryResult] + historyCut; last[0] != want {
		t.Errorf("the older doctor result was remembered as\n%s\nwant\n%s", last[0], want)
	}
}

// A result too long to remember whole says the rest was read when the answer
// was written, and that the tool can be called again, as a fact and not an
// order.
func TestACutResultSaysTheRestWasRead(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskRead, false,
		call("doctor", map[string]any{}),
		say("first answer"),
		say("second answer"))
	h.tools.answers = map[string]any{"doctor": map[string]any{"detail": strings.Repeat("backups ", 1400)}}

	h.deliver(message(alice, aliceDM, "is the server ok?"))
	h.deliver(message(alice, aliceDM, "and what about the crashed one?"))

	if got := h.lastAnswer(); got != "second answer" {
		t.Fatalf("the second message was answered %q", got)
	}
	last := fm.toolResults(-1)
	if len(last) != 1 {
		t.Fatalf("the second message carried %d tool results, want 1", len(last))
	}
	for _, want := range []string{"stored copy is shortened", "the rest of the result as it was sent was read when the answer that followed this result was written", "can be called again"} {
		if !strings.HasSuffix(last[0], ")") || !strings.Contains(last[0], want) {
			t.Errorf("the cut result does not end saying %q: …%s", want, last[0][len(last[0])-160:])
		}
	}
}

// A result already cut before the model read it keeps saying so when it is
// cut again for the history: the model never read the rest, and calling the
// tool again returns no more of it.
func TestAResultCutBeforeItWasReadStillSaysSo(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskRead, false,
		call("doctor", map[string]any{}),
		say("first answer"),
		say("second answer"))
	h.tools.answers = map[string]any{"doctor": map[string]any{"detail": strings.Repeat("backups ", 3000)}}

	h.deliver(message(alice, aliceDM, "is the server ok?"))
	if read := fm.toolResults(1)[0]; !strings.HasSuffix(read, sentCut) {
		t.Fatalf("the result was not cut before the model read it: …%s", read[len(read)-80:])
	}
	h.deliver(message(alice, aliceDM, "and what about the crashed one?"))

	last := fm.toolResults(-1)
	if len(last) != 1 || !strings.HasSuffix(last[0], historyCut+sentCut) {
		t.Errorf("the remembered result does not keep the earlier cut note: %q", last)
	}
}

// When even the latest turn's short copy does not fit, the turn is
// forgotten, and fit returns.
func TestFitForgetsALatestTurnThatFitsInNeitherCopy(t *testing.T) {
	m := newMemory()
	c := m.get(1, time.Now())
	m.keep(c, []json.RawMessage{json.RawMessage(strings.Repeat("a", 100))}, []json.RawMessage{json.RawMessage(strings.Repeat("a", 40))})

	done := make(chan struct{})
	go func() {
		m.fit(c, 10)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("fit did not return")
	}
	if len(m.history(c)) != 0 || c.older != nil {
		t.Errorf("a turn that fits in neither copy was kept: %d messages, older kept %v", len(m.history(c)), c.older != nil)
	}

	m.keep(c, []json.RawMessage{json.RawMessage(strings.Repeat("b", 100))}, []json.RawMessage{json.RawMessage(strings.Repeat("b", 40))})
	m.fit(c, 50)
	if h := m.history(c); len(h) != 1 || len(h[0]) != 40 || c.older != nil {
		t.Errorf("the latest turn was not cut to its short copy to fit: %d messages", len(h))
	}
}
