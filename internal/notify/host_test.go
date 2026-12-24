package notify

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// With three machines sending to one phone, a full disk with no name on it is
// three logins away.
func TestEveryChannelSaysWhichMachine(t *testing.T) {
	got := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got[r.URL.Path] = r.Header.Get("Title") + "\n" + string(body)
	}))
	defer srv.Close()
	cfg := &ProviderConfig{
		Slack:   &SlackConfig{WebhookURL: srv.URL + "/slack"},
		Discord: &DiscordConfig{WebhookURL: srv.URL + "/discord"},
		Webhook: &WebhookConfig{URL: srv.URL + "/webhook"},
		Ntfy:    &NtfyConfig{URL: srv.URL, Topic: "ntfy"},
		Gotify:  &GotifyConfig{URL: srv.URL, Token: "t"},
	}
	cfg.SetHost("home\nlab")

	titled := event("critical")
	titled.Title = "Disk / at 91% (threshold 90%)"
	for name, ev := range map[string]Event{"a title": titled, "a name and status": event("flapping")} {
		clear(got)
		if errs := SendAll(cfg, ev); len(errs) != 0 {
			t.Fatal(errs)
		}
		if len(got) != 5 {
			t.Fatalf("%s: %d of 5 channels were sent to", name, len(got))
		}
		for path, said := range got {
			if !strings.Contains(said, "home lab") {
				t.Errorf("%s: %s does not name the machine: %s", name, path, said)
			}
		}
		if text := buildTelegramText(withHost(cfg, ev)); !strings.Contains(strings.SplitN(text, "\n", 2)[0], "home lab: ") {
			t.Errorf("%s: telegram's first line does not name the machine: %s", name, text)
		}
	}

	var hook map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(got["/webhook"])), &hook); err != nil {
		t.Fatal(err)
	}
	if hook["host"] != "home lab" || hook["name"] != "plex" || hook["details"] != "exited (137)" {
		t.Errorf("the webhook gained a host and changed something else: %v", hook)
	}
}

func withHost(cfg *ProviderConfig, ev Event) Event {
	ev.Host = cfg.hostName()
	return ev
}

func TestWithoutANameItIsTheHostname(t *testing.T) {
	want, err := os.Hostname()
	if err != nil || want == "" {
		t.Skip("no hostname here")
	}
	if got := (&ProviderConfig{}).hostName(); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A dispatcher sends some events through some channels, from a copy of the config.
func TestOneChannelStillNamesTheMachine(t *testing.T) {
	cfg := &ProviderConfig{Ntfy: &NtfyConfig{URL: "https://ntfy.example", Topic: "x"}}
	cfg.SetHost("homelab")
	d := NewDispatcher(cfg, 0)
	var got string
	d.SetSendFunc(func(to *ProviderConfig, _ Event) []error { got = to.hostName(); return nil })
	ev := event("restart")
	ev.Channels = []Channel{ChannelNtfy}
	d.Send("", ev, time.Now())
	if got != "homelab" {
		t.Errorf("got %q", got)
	}
}

// notify test arrived louder than a full disk or a crash loop.
func TestWhatWakesSomeoneIsAtLeastAsLoudAsTheTest(t *testing.T) {
	for status, want := range map[string]Priority{
		"triggered": PriorityHigh, "critical": PriorityHigh, "flapping": PriorityHigh,
		"warning": PriorityDefault, "restart": PriorityDefault, "ok": PriorityDefault, "recovered": PriorityDefault,
	} {
		if got := priorityFor(Event{Status: status}); got != want {
			t.Errorf("%s: priority %v, want %v", status, got, want)
		}
	}
}
