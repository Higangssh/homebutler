package chat

import (
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/watch"
)

// system is the system prompt request i was sent with, in either API shape.
// Anthropic's is a string or, with a cache breakpoint on it, an array of
// text blocks, read as their texts joined.
func (f *fakeModel) system(i int) string {
	f.t.Helper()
	req := f.request(i)
	if s, ok := req["system"].(string); ok {
		return s
	}
	if blocks, ok := req["system"].([]any); ok && len(blocks) > 0 {
		var texts []string
		for _, b := range blocks {
			block, _ := b.(map[string]any)
			if block["type"] != "text" {
				f.t.Fatalf("request %d has a system block of type %v", i, block["type"])
			}
			text, _ := block["text"].(string)
			texts = append(texts, text)
		}
		return strings.Join(texts, "\n")
	}
	msgs, _ := req["messages"].([]any)
	for _, m := range msgs {
		msg, _ := m.(map[string]any)
		if msg["role"] == "system" {
			s, _ := msg["content"].(string)
			return s
		}
	}
	f.t.Fatalf("request %d has no system prompt", i)
	return ""
}

// A real model told logs were not available to it ended every alert with
// a line telling the user to read them on the server, under the alert's
// own Logs button. Wording an alert or a digest offers no tool, so there is
// nothing for the note to keep from it; a conversation still gets it.
func TestOnlyAConversationIsToldLogsAreWithheld(t *testing.T) {
	bothShapes(t, func(t *testing.T, kind string) {
		h, fm := modelHarness(t, kind, capability.RiskWrite, false, say("nextcloud's image moved to 29."), say("It restarted once."))
		h.sendAlert(demoIncident(), alertRestart)
		if strings.Contains(fm.system(0), hostedPromptNote) {
			t.Error("the alert's wording request carries the hosted note")
		}
		if _, offered := fm.request(0)["tools"]; offered {
			t.Error("wording an alert offered the model tools")
		}
		h.deliver(message(alice, aliceDM, "is the server ok?"))
		if !strings.Contains(fm.system(1), hostedPromptNote) {
			t.Error("a conversation with a hosted model was not told logs are withheld")
		}
	})
}

func TestADigestIsNotToldLogsAreWithheld(t *testing.T) {
	fm := newFakeModel(t, ProviderAnthropic, say("Nothing needs attention."))
	h := newHarnessWith(t, capability.RiskRead, func(o *Options) {
		o.Digest = &DigestOptions{Hour: 8, Minute: 30}
		o.Model = &ModelOptions{Provider: ProviderAnthropic, Model: "test-model", APIKey: testAPIKey, BaseURL: fm.srv.URL}
	})
	h.bot.digestTick(t.Context())
	if strings.Contains(fm.system(0), hostedPromptNote) {
		t.Error("the digest's wording request carries the hosted note")
	}
}

// The alert shows its fact lines above the model's summary, and a real
// model restated them word for word under it. The model is told which lines
// this alert carries, and only those: a restart count on a container that
// is not flapping is shown nowhere else.
func TestTheAlertModelIsToldWhichFactLinesAreShown(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false, say("nextcloud's image moved to 29."), say("It is flapping."))
	h.sendAlert(demoIncident(), alertRestart)
	system := fm.system(0)
	for _, want := range []string{"Do not repeat what those lines say", "no backticks"} {
		if !strings.Contains(system, want) {
			t.Errorf("the alert prompt does not say %q", want)
		}
	}
	raw := fm.raw(0)
	for _, want := range []string{"Shown above your summary:", "Why: killed for running out of memory (oom, high confidence)", "Exit code: 137"} {
		if !strings.Contains(raw, want) {
			t.Errorf("the wording request does not carry %q", want)
		}
	}
	if strings.Contains(raw, "Flapping:") {
		t.Error("the model was told a Flapping line is shown on an alert without one")
	}

	flapping := demoIncident()
	flapping.Flapping = &watch.FlappingResult{IsFlapping: true, Level: "warning", Count: 4, Window: "short"}
	h.sendAlert(flapping, alertFlapping)
	if !strings.Contains(fm.raw(1), "Flapping: warning, 4 restarts in the short window") {
		t.Error("the model was not told the Flapping line is shown")
	}
}

// incident_context and watch_history are read without logs, so their log
// fields come back empty rather than withheld. Without being told why, a
// model can say no logs were captured.
func TestWordingSaysLogFieldsAreLeftOutOnPurpose(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false, say("nextcloud's image moved to 29."))
	h.sendAlert(demoIncident(), alertRestart)
	if !strings.Contains(fm.system(0), "left out of what you are sent on purpose") {
		t.Error("the alert prompt does not say log fields are left out on purpose")
	}
	if !strings.Contains(digestPrompt, "left out of what you are sent on purpose") {
		t.Error("the digest prompt does not say log fields are left out on purpose")
	}
}

// Asked whether the server was ok right after a crash, a real model opened
// with "Yes", and its answers ran to a screen on a phone.
func TestTheConversationPromptLeadsWithTroubleAndStaysShort(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskWrite, true, say("It restarted three times."))
	h.deliver(message(alice, aliceDM, "is the server ok?"))
	system := fm.system(0)
	for _, want := range []string{"say that first", "a few short lines", "Only those marks are shown as formatting"} {
		if !strings.Contains(system, want) {
			t.Errorf("the conversation prompt does not say %q", want)
		}
	}
}
