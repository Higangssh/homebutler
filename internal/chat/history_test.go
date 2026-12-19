package chat

import (
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/capability"
)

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
	if got := h.lastText(); got != "third answer" {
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

	if got := h.lastText(); got != "second answer" {
		t.Fatalf("the second message was answered %q", got)
	}
	last := fm.toolResults(-1)
	if len(last) != 1 {
		t.Fatalf("the second message carried %d tool results, want 1", len(last))
	}
	for _, want := range []string{"stored copy is shortened", "the rest was read when the answer above was written", "can be called again"} {
		if !strings.HasSuffix(last[0], ")") || !strings.Contains(last[0], want) {
			t.Errorf("the cut result does not end saying %q: …%s", want, last[0][len(last[0])-160:])
		}
	}
}
