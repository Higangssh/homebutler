package cmd

import (
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/alerts"
	"github.com/Higangssh/homebutler/internal/notify"
	"github.com/Higangssh/homebutler/internal/watch"
)

type takesAlerts struct{}

func (takesAlerts) Alert(watch.Incident, string, int64, func(int64) func(bool)) bool { return true }

func stateEvent(name, severity, message string) alerts.Event {
	return alerts.Event{Time: time.Now(), Resource: "container:" + name, Severity: severity, Message: message}
}

// With the chat covering the chat_id, a watched container restarting itself
// is the incident's to report: its "is restarting" and the "running again"
// that ends it skip Telegram. Every state that means it stays down goes to
// Telegram, and every other channel gets everything, as before.
func TestStateLinesOnTelegram(t *testing.T) {
	providers := &alerts.NotifyConfig{
		Telegram: &notify.TelegramConfig{BotToken: "123:abc", ChatID: "1001"},
		Ntfy:     &notify.NtfyConfig{URL: "https://ntfy.example", Topic: "x"},
	}
	docker := []watch.Target{{Container: "web", Kind: "docker"}, {Container: "api", Kind: "docker", Unit: "api-1"}}
	chat := &watch.WatchNotifier{Chat: takesAlerts{}, CoveredChat: 1001}
	down := func(name, state string) alerts.Event {
		return stateEvent(name, "critical", "Container '"+name+"' is "+state)
	}
	up := func(name string) alerts.Event {
		return stateEvent(name, "ok", "Container '"+name+"' recovered (running)")
	}

	cases := []struct {
		name   string
		n      *watch.WatchNotifier
		events []alerts.Event
		want   string
	}{
		{"restarting and back", chat, []alerts.Event{down("web", "restarting"), up("web")}, "ntfy,ntfy"},
		{"a watched unit", chat, []alerts.Event{down("api-1", "restarting"), up("api-1")}, "ntfy,ntfy"},
		{"exited and back", chat, []alerts.Event{down("web", "exited"), up("web")}, "telegram+ntfy,telegram+ntfy"},
		{"restarting, then down for good", chat, []alerts.Event{down("web", "restarting"), down("web", "exited"), up("web")}, "ntfy,telegram+ntfy,telegram+ntfy"},
		{"dead", chat, []alerts.Event{down("web", "dead")}, "telegram+ntfy"},
		{"paused", chat, []alerts.Event{down("web", "paused")}, "telegram+ntfy"},
		{"created", chat, []alerts.Event{down("web", "created")}, "telegram+ntfy"},
		{"an unwatched container", chat, []alerts.Event{down("db", "restarting"), up("db")}, "telegram+ntfy,telegram+ntfy"},
		{"disk", chat, []alerts.Event{{Resource: "disk:/", Severity: "critical"}}, "telegram+ntfy"},
		{"chat off", nil, []alerts.Event{down("web", "restarting"), up("web")}, "telegram+ntfy,telegram+ntfy"},
		{"chat not covering the chat_id", &watch.WatchNotifier{Chat: takesAlerts{}}, []alerts.Event{down("web", "restarting")}, "telegram+ntfy"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lines := newStateLines()
			var got []string
			for _, e := range tc.events {
				lines.route(e, providers, docker, tc.n, func(to *alerts.NotifyConfig) {
					var chans []string
					for _, c := range to.EnabledChannels() {
						chans = append(chans, string(c))
					}
					got = append(got, strings.Join(chans, "+"))
				})
			}
			if strings.Join(got, ",") != tc.want {
				t.Errorf("sent %v, want %s", got, tc.want)
			}
		})
	}
	if providers.Telegram == nil {
		t.Fatal("the config itself was changed")
	}
}
