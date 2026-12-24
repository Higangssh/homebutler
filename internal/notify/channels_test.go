package notify

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func event(status string) Event {
	return Event{
		Source:  "watch",
		Name:    "plex",
		Status:  status,
		Details: "exited (137)",
		Action:  "restart",
		Result:  "success",
		Time:    time.Date(2026, 9, 14, 3, 14, 22, 0, time.UTC),
	}
}

// A channel added to ProviderConfig and not to the table would be configured
// by a user, listed by nothing, and never sent to. That is the failure #177 is
// about, one provider later.
func TestEveryProviderFieldHasATableEntry(t *testing.T) {
	fields := 0
	for _, f := range reflect.VisibleFields(reflect.TypeOf(ProviderConfig{})) {
		if f.IsExported() { // host is not a channel
			fields++
		}
	}
	if fields != len(providers) {
		t.Fatalf("ProviderConfig has %d channels and the table has %d; add the new one to providers", fields, len(providers))
	}

	seen := map[Channel]bool{}
	for _, p := range providers {
		if seen[p.channel] {
			t.Fatalf("two entries for %q", p.channel)
		}
		seen[p.channel] = true
	}
}

// Attribution is read from the error's type, not from its text.
//
// cmd/alerts.go used to look for the channel's name in the message, so a
// Discord failure quoting a URL containing "webhook" was reported as a webhook
// failure as well. #176 removed the request path from these messages, which
// took away the commonest way that happened — the host survives, so a webhook
// relay on a host with the word in it still collides, and adding ntfy and
// gotify to a substring match would add more.
//
// Built rather than sent: the condition is a message that names another
// channel, and making a real request produce one would mean resolving a
// hostname chosen for its spelling.
func TestTheChannelComesFromTheTypeNotTheText(t *testing.T) {
	err := &ChannelError{
		Channel: ChannelDiscord,
		Err:     errors.New("request to https://webhook.example.com failed: connection refused"),
	}

	if !strings.Contains(err.Error(), string(ChannelWebhook)) {
		t.Fatal("this test is pointless unless the message names the other channel")
	}

	channel, ok := FailedChannel(err)
	if !ok {
		t.Fatal("the error does not name a channel")
	}
	if channel != ChannelDiscord {
		t.Fatalf("attribution followed the text and reported %q", channel)
	}
}

// One channel failing is one error, and the channels that worked say nothing.
func TestOneFailureIsReportedAgainstOneChannel(t *testing.T) {
	accepted := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer accepted.Close()

	refused := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	refusedURL := refused.URL
	refused.Close()

	cfg := &ProviderConfig{
		Discord: &DiscordConfig{WebhookURL: refusedURL + "/api/webhooks/123/abc"},
		Webhook: &WebhookConfig{URL: accepted.URL + "/hook"},
	}

	errs := SendAll(cfg, event("triggered"))
	if len(errs) != 1 {
		t.Fatalf("expected one failure, got %d: %v", len(errs), errs)
	}
	channel, ok := FailedChannel(errs[0])
	if !ok || channel != ChannelDiscord {
		t.Fatalf("expected the discord channel, got %q (named: %v)", channel, ok)
	}
}

func TestNtfySendsTheMessageAsTheBodyAndTheRestAsHeaders(t *testing.T) {
	type received struct {
		path, title, priority, auth, body string
	}
	var got received

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = received{
			path:     r.URL.Path,
			title:    r.Header.Get("Title"),
			priority: r.Header.Get("Priority"),
			auth:     r.Header.Get("Authorization"),
			body:     string(body),
		}
	}))
	defer srv.Close()

	cfg := &NtfyConfig{URL: srv.URL, Topic: "homelab", Token: "tk_secret"}
	if err := sendNtfy(cfg, event("triggered")); err != nil {
		t.Fatalf("send: %v", err)
	}

	if got.path != "/homelab" {
		t.Errorf("published to %q, want the topic", got.path)
	}
	if !strings.Contains(got.title, "plex") {
		t.Errorf("title %q does not name what happened", got.title)
	}
	if got.priority != "4" {
		t.Errorf("a triggered event arrived at priority %q, want ntfy's high", got.priority)
	}
	if got.auth != "Bearer tk_secret" {
		t.Errorf("token went somewhere other than the Authorization header: %q", got.auth)
	}
	if !strings.Contains(got.body, "exited (137)") {
		t.Errorf("body %q does not carry the detail", got.body)
	}
}

// A public topic takes no token, and sending an empty Authorization header
// would be a credential-shaped thing that is not one.
func TestNtfyWithoutATokenSendsNoAuthorization(t *testing.T) {
	var auth string
	var hadHeader bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_, hadHeader = r.Header["Authorization"]
	}))
	defer srv.Close()

	if err := sendNtfy(&NtfyConfig{URL: srv.URL, Topic: "open"}, event("resolved")); err != nil {
		t.Fatalf("send: %v", err)
	}
	if hadHeader || auth != "" {
		t.Fatalf("sent an Authorization header with no token: %q", auth)
	}
}

func TestGotifySendsTitleMessagePriorityWithTheTokenInAHeader(t *testing.T) {
	var payload map[string]any
	var key, path string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		key = r.Header.Get("X-Gotify-Key")
		json.NewDecoder(r.Body).Decode(&payload)
	}))
	defer srv.Close()

	if err := sendGotify(&GotifyConfig{URL: srv.URL, Token: "AppToken"}, event("triggered")); err != nil {
		t.Fatalf("send: %v", err)
	}

	if path != "/message" {
		t.Errorf("posted to %q", path)
	}
	if key != "AppToken" {
		t.Errorf("token went somewhere other than X-Gotify-Key: %q", key)
	}
	if fmt.Sprint(payload["priority"]) != "8" {
		t.Errorf("a triggered event arrived at priority %v, want Gotify's high", payload["priority"])
	}
	if !strings.Contains(fmt.Sprint(payload["title"]), "plex") {
		t.Errorf("title %v does not name what happened", payload["title"])
	}
}

// The mapping is derived from the event and shared, so the two servers agree
// about what "this one matters" means.
func TestOnlyATriggerIsHighPriority(t *testing.T) {
	if priorityFor(event("triggered")) != PriorityHigh {
		t.Error("a trigger should be high")
	}
	for _, status := range []string{"resolved", "recovered", "test", ""} {
		if priorityFor(event(status)) != PriorityDefault {
			t.Errorf("%q should be default priority", status)
		}
	}
	if ntfyPriority(PriorityDefault) == ntfyPriority(PriorityHigh) {
		t.Error("ntfy's two levels are the same value")
	}
	if gotifyPriority(PriorityDefault) == gotifyPriority(PriorityHigh) {
		t.Error("gotify's two levels are the same value")
	}
}

func TestEnabledNeedsWhatEachServerActuallyRequires(t *testing.T) {
	cases := []struct {
		name    string
		cfg     *ProviderConfig
		enabled []Channel
	}{
		{"ntfy without a topic addresses nothing", &ProviderConfig{Ntfy: &NtfyConfig{URL: "https://ntfy.sh"}}, []Channel{}},
		{"ntfy without a token is fine on a public topic", &ProviderConfig{Ntfy: &NtfyConfig{URL: "https://ntfy.sh", Topic: "t"}}, []Channel{ChannelNtfy}},
		{"gotify without a token cannot publish", &ProviderConfig{Gotify: &GotifyConfig{URL: "https://g"}}, []Channel{}},
		{"gotify with both", &ProviderConfig{Gotify: &GotifyConfig{URL: "https://g", Token: "t"}}, []Channel{ChannelGotify}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.cfg.EnabledChannels()
			if len(got) != len(tc.enabled) {
				t.Fatalf("enabled = %v, want %v", got, tc.enabled)
			}
			for i := range got {
				if got[i] != tc.enabled[i] {
					t.Fatalf("enabled = %v, want %v", got, tc.enabled)
				}
			}
		})
	}
}

// A block that is present and incomplete is what config validate warns about,
// so the two questions have to stay distinguishable.
func TestPresentIsNotTheSameAsEnabled(t *testing.T) {
	cfg := &ProviderConfig{Gotify: &GotifyConfig{URL: "https://g"}}
	if cfg.IsEmpty() {
		t.Error("a present but incomplete block is not empty")
	}
	if len(cfg.EnabledChannels()) != 0 {
		t.Error("an incomplete block is not enabled")
	}
}

// A test reports every channel, because the point is learning which ones work.
// Stopping at the first failure, or returning one error for all of them, is
// what #177 replaced.
func TestTestReportsEveryEnabledChannel(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer up.Close()

	down := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	downURL := down.URL
	down.Close()

	cfg := &ProviderConfig{
		Slack:   &SlackConfig{WebhookURL: up.URL + "/ok"},
		Discord: &DiscordConfig{WebhookURL: downURL + "/api/webhooks/1/x"},
		Webhook: &WebhookConfig{URL: up.URL + "/hook"},
		// Present but incomplete: not enabled, so it is not reported at all.
		Gotify: &GotifyConfig{URL: "https://gotify.example.com"},
	}

	results := Test(cfg, event("test"))
	if len(results) != 3 {
		t.Fatalf("expected one result per enabled channel, got %d: %+v", len(results), results)
	}

	byChannel := map[Channel]TestResult{}
	for _, r := range results {
		byChannel[r.Channel] = r
	}

	if !byChannel[ChannelSlack].Sent || !byChannel[ChannelWebhook].Sent {
		t.Errorf("a channel that worked was reported as failed: %+v", results)
	}
	discord := byChannel[ChannelDiscord]
	if discord.Sent {
		t.Error("a channel that could not connect was reported as sent")
	}
	if discord.Error == "" {
		t.Error("a failure with no reason is not actionable")
	}
	// The channel is a field; repeating it in the message reads as two failures.
	if strings.HasPrefix(discord.Error, string(ChannelDiscord)+":") {
		t.Errorf("the message repeats the channel: %q", discord.Error)
	}
	if _, reported := byChannel[ChannelGotify]; reported {
		t.Error("an incomplete channel was tested")
	}
}

func TestTestOnNothingConfiguredReportsNothing(t *testing.T) {
	if results := Test(&ProviderConfig{}, event("test")); len(results) != 0 {
		t.Fatalf("expected no results, got %+v", results)
	}
}

// The fields a channel takes are described once. A channel that gained a
// setting and did not describe it here would be writable by nothing and
// readable by nothing, which is the failure the table exists to prevent.
func TestEveryChannelDescribesItsFields(t *testing.T) {
	for _, p := range providers {
		fields, ok := FieldsFor(p.channel)
		if !ok || len(fields) == 0 {
			t.Errorf("%s describes no fields", p.channel)
			continue
		}
		seen := map[string]bool{}
		for _, f := range fields {
			if f.Name == "" {
				t.Errorf("%s has a field with no name", p.channel)
			}
			if seen[f.Name] {
				t.Errorf("%s describes %q twice", p.channel, f.Name)
			}
			seen[f.Name] = true
		}
	}
}

// Every channel has at least one credential, and it is the thing the dashboard
// must never read back.
func TestEveryChannelMarksItsCredential(t *testing.T) {
	for _, p := range providers {
		fields, _ := FieldsFor(p.channel)
		secrets := 0
		for _, f := range fields {
			if f.Secret {
				secrets++
			}
		}
		if secrets == 0 {
			t.Errorf("%s marks no field as a credential", p.channel)
		}
	}
}

// Setting has to answer for every field the table declares, or the dashboard
// shows an empty box for a value that is actually set — and saving that box
// would then wipe it.
func TestSettingAnswersForEveryDeclaredField(t *testing.T) {
	full := &ProviderConfig{
		Telegram: &TelegramConfig{BotToken: "bt", ChatID: "ci"},
		Slack:    &SlackConfig{WebhookURL: "su"},
		Discord:  &DiscordConfig{WebhookURL: "du"},
		Webhook:  &WebhookConfig{URL: "wu"},
		Ntfy:     &NtfyConfig{URL: "nu", Topic: "nt", Token: "ntok"},
		Gotify:   &GotifyConfig{URL: "gu", Token: "gtok"},
	}

	for _, channel := range Channels() {
		fields, _ := FieldsFor(channel)
		for _, f := range fields {
			value, ok := full.Setting(channel, f.Name)
			if !ok {
				t.Errorf("%s.%s is declared and Setting does not answer for it", channel, f.Name)
				continue
			}
			if value == "" {
				t.Errorf("%s.%s read back empty from a config that sets everything", channel, f.Name)
			}
		}
		if _, ok := full.Setting(channel, "not-a-field"); ok {
			t.Errorf("%s answered for a field it does not have", channel)
		}
	}
}
