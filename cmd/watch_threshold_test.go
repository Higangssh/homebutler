package cmd

import (
	"testing"

	"github.com/Higangssh/homebutler/internal/alerts"
	"github.com/Higangssh/homebutler/internal/notify"
	"github.com/Higangssh/homebutler/internal/watch"
)

type takesAlerts struct{}

func (takesAlerts) Alert(watch.Incident, string, int64, func()) bool { return true }

// One crash, one message on Telegram: while the chat sends a watched
// container's crashes to the chat_id, the container's own "is restarting"
// and "recovered" go to the other channels only.
func TestThresholdEventsLeaveTelegramToTheChat(t *testing.T) {
	providers := &alerts.NotifyConfig{
		Telegram: &notify.TelegramConfig{BotToken: "123:abc", ChatID: "1001"},
		Ntfy:     &notify.NtfyConfig{URL: "https://ntfy.example", Topic: "x"},
	}
	docker := []watch.Target{{Container: "web", Kind: "docker"}, {Container: "api", Kind: "docker", Unit: "api-1"}}
	chat := &watch.WatchNotifier{Chat: takesAlerts{}, CoveredChat: 1001,
		Settings: watch.NotifySettings{Enabled: true, OnIncident: true}}

	telegram := func(c *alerts.NotifyConfig) bool { return c != nil && c.Telegram != nil }
	cases := []struct {
		name     string
		resource string
		n        *watch.WatchNotifier
		want     bool
	}{
		{"a watched container", "container:web", chat, false},
		{"a watched unit", "container:api-1", chat, false},
		{"an unwatched container", "container:db", chat, true},
		{"disk", "disk:/", chat, true},
		{"chat off", "container:web", nil, true},
		{"chat not covering the chat_id", "container:web", &watch.WatchNotifier{Chat: takesAlerts{}, Settings: chat.Settings}, true},
		{"chat told only of flapping", "container:web", &watch.WatchNotifier{Chat: takesAlerts{}, CoveredChat: 1001,
			Settings: watch.NotifySettings{Enabled: true, OnFlapping: true}}, true},
	}
	for _, tc := range cases {
		to := thresholdProviders(providers, alerts.Event{Resource: tc.resource}, docker, tc.n)
		if telegram(to) != tc.want {
			t.Errorf("%s: Telegram %v, want %v", tc.name, telegram(to), tc.want)
		}
		if to == nil || to.Ntfy == nil {
			t.Errorf("%s: ntfy was dropped", tc.name)
		}
	}
	if providers.Telegram == nil {
		t.Fatal("the config itself was changed")
	}
}
