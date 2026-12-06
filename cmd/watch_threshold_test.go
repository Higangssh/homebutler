package cmd

import (
	"sync"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/alerts"
	"github.com/Higangssh/homebutler/internal/notify"
	"github.com/Higangssh/homebutler/internal/watch"
)

type takesAlerts struct{}

func (takesAlerts) Alert(watch.Incident, string, int64, func()) bool { return true }

// sends records which channels each state line went to.
type sends struct {
	mu  sync.Mutex
	got []string
}

func (s *sends) fn(to *alerts.NotifyConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var chans []string
	for _, c := range to.EnabledChannels() {
		chans = append(chans, string(c))
	}
	s.got = append(s.got, joinChans(chans))
}

func joinChans(c []string) string {
	out := ""
	for i, x := range c {
		if i > 0 {
			out += "+"
		}
		out += x
	}
	return out
}

func (s *sends) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.got...)
}

func chatNotifier(t *testing.T) *watch.WatchNotifier {
	t.Helper()
	d := notify.NewDispatcher(&notify.ProviderConfig{}, 5*time.Minute)
	d.SetSendFunc(func(*notify.ProviderConfig, notify.Event) []error { return nil })
	return &watch.WatchNotifier{Chat: takesAlerts{}, CoveredChat: 1001, Dispatcher: d,
		Settings: watch.NotifySettings{Enabled: true, OnIncident: true, OnFlapping: true, Cooldown: "5m"}}
}

func stateEvent(name, severity, message string) alerts.Event {
	return alerts.Event{Time: time.Now(), Resource: "container:" + name, Severity: severity, Message: message}
}

// One crash, one message on Telegram: when the chat has just alerted on a
// watched container's crash, its "is restarting" and "running again" lines
// go to the other channels only. When the chat did not alert, the line
// reaches Telegram after the wait, as it always did.
func TestStateLinesLeaveTelegramOnlyWhenTheChatAlerted(t *testing.T) {
	providers := &alerts.NotifyConfig{
		Telegram: &notify.TelegramConfig{BotToken: "123:abc", ChatID: "1001"},
		Ntfy:     &notify.NtfyConfig{URL: "https://ntfy.example", Topic: "x"},
	}
	docker := []watch.Target{{Container: "web", Kind: "docker"}, {Container: "api", Kind: "docker", Unit: "api-1"}}
	wait := 50 * time.Millisecond

	t.Run("the chat alerted", func(t *testing.T) {
		n := chatNotifier(t)
		lines := &stateLines{wait: wait, dropped: map[string]bool{}}
		var s sends
		lines.route(stateEvent("web", "critical", "Container 'web' is restarting"), providers, docker, n, s.fn)
		_ = n.NotifyIncident(watch.Incident{Container: "web"}, watch.FlappingResult{}, nil, time.Now())
		time.Sleep(4 * wait)
		lines.route(stateEvent("web", "ok", "Container 'web' recovered (running)"), providers, docker, n, s.fn)
		if got := s.list(); len(got) != 2 || got[0] != "ntfy" || got[1] != "ntfy" {
			t.Fatalf("sent %v; want ntfy twice and Telegram never", got)
		}
	})
	t.Run("the chat did not alert", func(t *testing.T) {
		n := chatNotifier(t)
		lines := &stateLines{wait: wait, dropped: map[string]bool{}}
		var s sends
		lines.route(stateEvent("web", "critical", "Container 'web' is exited"), providers, docker, n, s.fn)
		time.Sleep(4 * wait)
		lines.route(stateEvent("web", "ok", "Container 'web' recovered (running)"), providers, docker, n, s.fn)
		if got := s.list(); len(got) != 3 || got[0] != "ntfy" || got[1] != "telegram" || got[2] != "telegram+ntfy" {
			t.Fatalf("sent %v", got)
		}
	})
	t.Run("an alert long ago does not count", func(t *testing.T) {
		n := chatNotifier(t)
		_ = n.NotifyIncident(watch.Incident{Container: "web"}, watch.FlappingResult{}, nil, time.Now())
		lines := &stateLines{wait: wait, dropped: map[string]bool{}}
		var s sends
		e := stateEvent("web", "critical", "Container 'web' is restarting")
		e.Time = time.Now().Add(10 * time.Minute)
		lines.route(e, providers, docker, n, s.fn)
		time.Sleep(4 * wait)
		if got := s.list(); len(got) != 2 || got[1] != "telegram" {
			t.Fatalf("sent %v", got)
		}
	})
	for _, tc := range []struct {
		name string
		e    alerts.Event
		n    *watch.WatchNotifier
	}{
		{"paused, which the chat never covers", stateEvent("web", "critical", "Container 'web' is paused"), chatNotifier(t)},
		{"an unwatched container", stateEvent("db", "critical", "Container 'db' is exited"), chatNotifier(t)},
		{"disk", alerts.Event{Resource: "disk:/", Severity: "critical"}, chatNotifier(t)},
		{"chat off", stateEvent("web", "critical", "Container 'web' is exited"), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := &stateLines{wait: wait, dropped: map[string]bool{}}
			var s sends
			lines.route(tc.e, providers, docker, tc.n, s.fn)
			if got := s.list(); len(got) != 1 || got[0] != "telegram+ntfy" {
				t.Fatalf("sent %v; want every channel at once", got)
			}
		})
	}
	if providers.Telegram == nil {
		t.Fatal("the config itself was changed")
	}
}
