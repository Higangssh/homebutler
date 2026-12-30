package alerts

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/notify"
)

func testEvent() NotifyEvent {
	return NotifyEvent{
		RuleName: "container-down",
		Status:   "triggered",
		Details:  "uptime-kuma is exited",
		Action:   "restart",
		Result:   "success",
		Time:     "2026-04-04 21:06:43",
	}
}

func TestNotifyAll_AllProviders(t *testing.T) {
	var slackBody, discordBody, webhookBody []byte

	slackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slackBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(200)
	}))
	defer slackSrv.Close()

	discordSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		discordBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(204)
	}))
	defer discordSrv.Close()

	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhookBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(200)
	}))
	defer webhookSrv.Close()

	cfg := &NotifyConfig{
		Slack: &SlackConfig{
			WebhookURL: slackSrv.URL,
		},
		Discord: &DiscordConfig{
			WebhookURL: discordSrv.URL,
		},
		Webhook: &WebhookConfig{
			URL: webhookSrv.URL,
		},
	}

	event := testEvent()
	errs := NotifyAll(cfg, event)
	if len(errs) != 0 {
		t.Fatalf("expected no errors, got %v", errs)
	}

	// Verify Slack body
	if len(slackBody) == 0 {
		t.Fatal("slack body is empty")
	}
	var slackPayload map[string]interface{}
	if err := json.Unmarshal(slackBody, &slackPayload); err != nil {
		t.Fatalf("failed to parse slack body: %v", err)
	}
	attachments, ok := slackPayload["attachments"].([]interface{})
	if !ok || len(attachments) == 0 {
		t.Fatal("slack payload missing attachments")
	}

	// Verify Discord body
	if len(discordBody) == 0 {
		t.Fatal("discord body is empty")
	}
	var discordPayload map[string]interface{}
	if err := json.Unmarshal(discordBody, &discordPayload); err != nil {
		t.Fatalf("failed to parse discord body: %v", err)
	}
	embeds, ok := discordPayload["embeds"].([]interface{})
	if !ok || len(embeds) == 0 {
		t.Fatal("discord payload missing embeds")
	}
	embed := embeds[0].(map[string]interface{})
	if !strings.Contains(embed["title"].(string), "container-down") {
		t.Errorf("discord embed title should contain rule name, got %q", embed["title"])
	}

	// Verify generic webhook body
	if len(webhookBody) == 0 {
		t.Fatal("webhook body is empty")
	}
	var wp map[string]interface{}
	if err := json.Unmarshal(webhookBody, &wp); err != nil {
		t.Fatalf("failed to parse webhook body: %v", err)
	}
	if wp["name"] != "container-down" {
		t.Errorf("webhook name = %q, want %q", wp["name"], "container-down")
	}
	if wp["source"] != "alerts" {
		t.Errorf("webhook source = %q, want %q", wp["source"], "alerts")
	}
}

func TestNotifyAll_NilConfig(t *testing.T) {
	errs := NotifyAll(nil, testEvent())
	if errs != nil {
		t.Fatalf("expected nil, got %v", errs)
	}
}

func TestNotifyAll_PartialFailure(t *testing.T) {
	slackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	defer slackSrv.Close()

	discordSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	defer discordSrv.Close()

	cfg := &NotifyConfig{
		Slack:   &SlackConfig{WebhookURL: slackSrv.URL},
		Discord: &DiscordConfig{WebhookURL: discordSrv.URL},
	}

	errs := NotifyAll(cfg, testEvent())
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %d: %v", len(errs), errs)
	}
	if !strings.Contains(errs[0].Error(), "discord") {
		t.Errorf("error should mention discord, got %q", errs[0])
	}
}

func TestResolveNotifyConfig_LegacyWebhook(t *testing.T) {
	cfg := &AlertsConfig{
		Webhook: WebhookConfig{URL: "https://example.com/hook"},
	}
	nc := ResolveNotifyConfig(cfg)
	if nc == nil {
		t.Fatal("expected non-nil NotifyConfig")
		return
	}
	if nc.Webhook == nil || nc.Webhook.URL != "https://example.com/hook" {
		t.Errorf("legacy webhook not mapped, got %+v", nc.Webhook)
	}
}

func TestResolveNotifyConfig_Empty(t *testing.T) {
	cfg := &AlertsConfig{}
	nc := ResolveNotifyConfig(cfg)
	if nc != nil {
		t.Errorf("expected nil for empty config, got %+v", nc)
	}
}

// watch start passes the event time as RFC 3339. It used to be parsed with
// only the rules engine's layout, fail, and reach every channel as 0001-01-01.
func TestToEventKeepsTheTimeInEitherFormat(t *testing.T) {
	when := time.Date(2026, 10, 12, 9, 19, 0, 0, time.Local)
	for _, s := range []string{when.Format(time.RFC3339), when.Format("2006-01-02 15:04:05")} {
		got := toEvent(NotifyEvent{Time: s}).Time
		if !got.Equal(when) {
			t.Errorf("%q became %v, want %v", s, got, when)
		}
	}
}

func TestAnAlertNobodyTookIsKept(t *testing.T) {
	dir, old := filepath.Join(t.TempDir(), "waiting"), notify.Dir
	t.Cleanup(func() { notify.Dir = old })
	notify.Dir = func() (string, error) { return dir, nil }
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	if errs := NotifyAll(&NotifyConfig{Slack: &SlackConfig{WebhookURL: srv.URL}}, testEvent()); len(errs) != 1 {
		t.Errorf("errors: %v", errs)
	}
	if w := notify.Waiting(nil); w[notify.ChannelSlack].Count != 1 {
		t.Errorf("waiting: %v", w)
	}
}

// Two targets under one rule are two things to tell of, when it is told late.
func TestARuleSaysWhichTargetTripped(t *testing.T) {
	useRunner(t, &fakeRunner{})
	saved := lastRun
	lastRun = func(string) (time.Time, time.Time, bool) { return time.Now().Add(-time.Hour), time.Now(), true }
	t.Cleanup(func() { lastRun = saved })
	dir, old := filepath.Join(t.TempDir(), "waiting"), notify.Dir
	t.Cleanup(func() { notify.Dir = old })
	notify.Dir = func() (string, error) { return dir, nil }
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	dockerWith(t, map[string]string{"app": "running", "web": "exited"})
	c := newChecks(Rule{Name: "heal", Metric: "container", Watch: []string{"app", "web"}, Action: "notify"})
	c.cfg.Notify.Slack = &SlackConfig{WebhookURL: srv.URL}
	c.once()
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) != 1 {
		t.Fatalf("kept: %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil || !strings.Contains(string(data), `"target":"web"`) {
		t.Errorf("%s, %v", data, err)
	}
}
