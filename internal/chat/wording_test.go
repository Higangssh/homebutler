package chat

import (
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/capability"
)

// system is the system prompt request i was sent with, in either API shape.
func (f *fakeModel) system(i int) string {
	f.t.Helper()
	req := f.request(i)
	if s, ok := req["system"].(string); ok {
		return s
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

// The alert shows the Why, Exit code and Flapping lines above the model's
// summary, and a real model restated them word for word under it.
func TestTheAlertPromptSaysTheFactLinesAreAlreadyShown(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false, say("nextcloud's image moved to 29."))
	h.sendAlert(demoIncident(), alertRestart)
	system := fm.system(0)
	for _, want := range []string{"Why, Exit code and Flapping lines", "Do not repeat any of them", "no backticks"} {
		if !strings.Contains(system, want) {
			t.Errorf("the alert prompt does not say %q", want)
		}
	}
}

// Asked whether the server was ok right after a crash, a real model opened
// with "Yes"; its answers ran to a screen on a phone, with backticks in
// them.
func TestTheConversationPromptLeadsWithTroubleAndStaysShort(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskWrite, true, say("It restarted three times."))
	h.deliver(message(alice, aliceDM, "is the server ok?"))
	system := fm.system(0)
	for _, want := range []string{"say that first", "a few short lines", "no backticks"} {
		if !strings.Contains(system, want) {
			t.Errorf("the conversation prompt does not say %q", want)
		}
	}
}
