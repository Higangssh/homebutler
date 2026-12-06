package notify

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSendAll_NilConfig(t *testing.T) {
	errs := SendAll(nil, Event{})
	if errs != nil {
		t.Fatalf("expected nil, got %v", errs)
	}
}

func TestSendAll_EmptyConfig(t *testing.T) {
	errs := SendAll(&ProviderConfig{}, Event{})
	if errs != nil {
		t.Fatalf("expected nil, got %v", errs)
	}
}

func TestBuildTelegramText(t *testing.T) {
	ev := Event{
		Source:  "alerts",
		Name:    "high-cpu",
		Status:  "triggered",
		Details: "CPU > 90%",
		Action:  "restart",
		Result:  "success",
		Time:    time.Date(2026, 1, 15, 10, 30, 0, 0, time.UTC),
	}

	text := buildTelegramText(ev)

	if !strings.Contains(text, "🔴") {
		t.Error("triggered status should use 🔴")
	}
	if !strings.Contains(text, "<b>high-cpu</b>") {
		t.Error("should contain bold event name")
	}
	if !strings.Contains(text, "2026-01-15 10:30:00") {
		t.Error("should contain formatted time")
	}
	// Escaped: under parse_mode HTML a bare > is refused.
	if !strings.Contains(text, "CPU &gt; 90%") {
		t.Error("should contain details, escaped")
	}
}

func TestBuildTelegramText_Warning(t *testing.T) {
	ev := Event{
		Name:   "disk-check",
		Status: "warning",
		Time:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}

	text := buildTelegramText(ev)
	if !strings.Contains(text, "⚠️") {
		t.Error("non-triggered status should use ⚠️")
	}
}

func TestIsEmpty(t *testing.T) {
	tests := []struct {
		name   string
		cfg    ProviderConfig
		expect bool
	}{
		{"all nil", ProviderConfig{}, true},
		{"telegram set", ProviderConfig{Telegram: &TelegramConfig{}}, false},
		{"slack set", ProviderConfig{Slack: &SlackConfig{}}, false},
		{"discord set", ProviderConfig{Discord: &DiscordConfig{}}, false},
		{"webhook set", ProviderConfig{Webhook: &WebhookConfig{}}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.IsEmpty(); got != tt.expect {
				t.Errorf("IsEmpty() = %v, want %v", got, tt.expect)
			}
		})
	}
}

// An event that did nothing says nothing about what it did: no empty
// Action or Result line on any channel.
func TestEmptyActionAndResultAreLeftOut(t *testing.T) {
	ev := Event{Name: "container:web", Status: "critical", Details: "Container 'web' is restarting",
		Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	if text := buildTelegramText(ev); strings.Contains(text, "Action") || strings.Contains(text, "Result") {
		t.Errorf("telegram: %q", text)
	}
	if text := slackText(ev); strings.Contains(text, "Action") || strings.Contains(text, "Result") {
		t.Errorf("slack: %q", text)
	}
	if f := discordFields(ev); len(f) != 0 {
		t.Errorf("discord: %v", f)
	}
	if body := pushBody(ev); strings.Contains(body, "Action") || strings.Contains(body, "Result") {
		t.Errorf("push: %q", body)
	}

	ev.Action, ev.Result = "restart", "success"
	if text := buildTelegramText(ev); !strings.Contains(text, "→ Action: restart") || !strings.Contains(text, "→ Result: success") {
		t.Errorf("telegram with an action: %q", text)
	}
	if text := slackText(ev); !strings.Contains(text, "> Action: restart | Result: success") {
		t.Errorf("slack with an action: %q", text)
	}
	if f := discordFields(ev); len(f) != 2 {
		t.Errorf("discord with an action: %v", f)
	}
}

// A name or detail with markup in it reads as typed in Telegram.
func TestTelegramTextEscapesWhatItIsGiven(t *testing.T) {
	ev := Event{Name: "<b>web</b>", Status: "critical", Details: "a & b <i>", Time: time.Now()}
	text := buildTelegramText(ev)
	if !strings.Contains(text, "<b>&lt;b&gt;web&lt;/b&gt;</b>") || !strings.Contains(text, "a &amp; b &lt;i&gt;") {
		t.Errorf("%q", text)
	}
}

// A threshold event reads as its title, marked by how it stands: red when it
// fired, green when it is over.
func TestThresholdTitlesInTelegram(t *testing.T) {
	fired := buildTelegramText(Event{Name: "cpu", Status: "critical", Title: "CPU at 91% (threshold 90%)", Time: time.Now()})
	if !strings.HasPrefix(fired, "🔴 <b>CPU at 91% (threshold 90%)</b>\n") || strings.Contains(fired, "critical") {
		t.Errorf("%q", fired)
	}
	back := buildTelegramText(Event{Name: "cpu", Status: "ok", Title: "CPU back to 10%", Time: time.Now()})
	if !strings.HasPrefix(back, "🟢 <b>CPU back to 10%</b>\n") || strings.Contains(back, " ok") {
		t.Errorf("%q", back)
	}
	if pushTitle(Event{Name: "cpu", Status: "ok", Title: "CPU back to 10%"}) != "homebutler: CPU back to 10%" {
		t.Error("push title")
	}
}

// The webhook payload is a contract: a threshold event still carries its
// reading in details, title or not. Chat apps show the title instead.
func TestWebhookKeepsDetailsWithATitle(t *testing.T) {
	var got WebhookPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
	}))
	defer srv.Close()
	ev := Event{Source: "alerts", Name: "cpu", Status: "critical", Details: "CPU        91.0% (threshold: 90%)",
		Title: "CPU at 91% (threshold 90%)", Time: time.Now()}
	if err := sendWebhook(&WebhookConfig{URL: srv.URL}, ev); err != nil {
		t.Fatal(err)
	}
	if got.Details != ev.Details || got.Name != "cpu" || got.Status != "critical" {
		t.Errorf("payload %+v", got)
	}
	if text := buildTelegramText(ev); strings.Contains(text, "91.0%") {
		t.Errorf("telegram repeats the padded line: %q", text)
	}
}
