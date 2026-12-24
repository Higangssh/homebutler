package watch

import (
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/notify"
)

func makeTestNotifier(s NotifySettings, called *int) *WatchNotifier {
	d := notify.NewDispatcher(&notify.ProviderConfig{
		Telegram: &notify.TelegramConfig{BotToken: "t", ChatID: "c"},
	}, 5*time.Minute)
	d.SetSendFunc(func(cfg *notify.ProviderConfig, ev notify.Event) []error {
		*called++
		return nil
	})
	return &WatchNotifier{
		Settings:   s,
		Dispatcher: d,
	}
}

func baseIncident(container string, t time.Time) Incident {
	return Incident{
		ID:         "test-1",
		Container:  container,
		DetectedAt: t,
	}
}

func TestNotifyIncident_Disabled(t *testing.T) {
	called := 0
	wn := makeTestNotifier(NotifySettings{Enabled: false}, &called)
	inc := baseIncident("nginx", time.Now())
	flap := FlappingResult{IsFlapping: false}

	err := wn.NotifyIncident(inc, flap, nil, time.Now())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if called != 0 {
		t.Error("expected no notification when disabled")
	}
}

func TestNotifyIncident_OnIncident(t *testing.T) {
	called := 0
	wn := makeTestNotifier(NotifySettings{
		Enabled:    true,
		OnIncident: true,
		Cooldown:   "5m",
	}, &called)
	inc := baseIncident("nginx", time.Now())
	flap := FlappingResult{IsFlapping: false}

	err := wn.NotifyIncident(inc, flap, nil, time.Now())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if called != 1 {
		t.Errorf("expected 1 call, got %d", called)
	}
}

func TestNotifyIncident_OnFlapping(t *testing.T) {
	called := 0
	wn := makeTestNotifier(NotifySettings{
		Enabled:    true,
		OnFlapping: true,
		Cooldown:   "5m",
	}, &called)
	inc := baseIncident("redis", time.Now())
	flap := FlappingResult{IsFlapping: true, Level: "warning", Count: 3}

	err := wn.NotifyIncident(inc, flap, &CrashSummary{Category: "oom", Reason: "killed"}, time.Now())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if called != 1 {
		t.Errorf("expected 1 call, got %d", called)
	}
}

func TestNotifyIncident_OnIncidentFalse_NoNotify(t *testing.T) {
	called := 0
	wn := makeTestNotifier(NotifySettings{
		Enabled:    true,
		OnIncident: false,
		OnFlapping: true,
		Cooldown:   "5m",
	}, &called)
	inc := baseIncident("nginx", time.Now())
	flap := FlappingResult{IsFlapping: false}

	err := wn.NotifyIncident(inc, flap, nil, time.Now())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if called != 0 {
		t.Error("expected no notification when on_incident=false and not flapping")
	}
}

func TestNotifyIncident_CooldownSkip(t *testing.T) {
	called := 0
	wn := makeTestNotifier(NotifySettings{
		Enabled:    true,
		OnIncident: true,
		Cooldown:   "5m",
	}, &called)

	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	inc := baseIncident("nginx", now)
	flap := FlappingResult{IsFlapping: false}

	_ = wn.NotifyIncident(inc, flap, nil, now)
	if called != 1 {
		t.Fatalf("expected 1 call after first, got %d", called)
	}

	_ = wn.NotifyIncident(inc, flap, nil, now.Add(2*time.Minute))
	if called != 1 {
		t.Error("expected cooldown to skip second notification")
	}
}

func TestNotifyIncident_CooldownExpired(t *testing.T) {
	called := 0
	wn := makeTestNotifier(NotifySettings{
		Enabled:    true,
		OnIncident: true,
		Cooldown:   "5m",
	}, &called)

	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	inc := baseIncident("nginx", now)
	flap := FlappingResult{IsFlapping: false}

	_ = wn.NotifyIncident(inc, flap, nil, now)
	if called != 1 {
		t.Fatalf("expected 1 call, got %d", called)
	}

	_ = wn.NotifyIncident(inc, flap, nil, now.Add(6*time.Minute))
	if called != 2 {
		t.Errorf("expected 2 calls after cooldown expired, got %d", called)
	}
}

func TestNotifyIncident_NilAlertsCfg(t *testing.T) {
	wn := &WatchNotifier{
		Settings: NotifySettings{
			Enabled:    true,
			OnIncident: true,
			Cooldown:   "5m",
		},
		Dispatcher: notify.NewDispatcher(nil, 5*time.Minute),
	}
	inc := baseIncident("nginx", time.Now())
	flap := FlappingResult{IsFlapping: false}

	err := wn.NotifyIncident(inc, flap, nil, time.Now())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestNotifyIncident_IndependentCooldown(t *testing.T) {
	called := 0
	wn := makeTestNotifier(NotifySettings{
		Enabled:    true,
		OnIncident: true,
		Cooldown:   "5m",
	}, &called)

	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	flap := FlappingResult{IsFlapping: false}

	_ = wn.NotifyIncident(baseIncident("nginx", now), flap, nil, now)
	_ = wn.NotifyIncident(baseIncident("redis", now), flap, nil, now)

	if called != 2 {
		t.Errorf("expected 2 calls for different containers, got %d", called)
	}
}

func TestNotifyIncident_ProxmoxRecoveryBypassesDefaultGateAndCooldown(t *testing.T) {
	called := 0
	wn := makeTestNotifier(NotifySettings{Enabled: true, OnFlapping: true, Cooldown: "5m"}, &called)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	inc := baseIncident("proxmox-pve", now)
	inc.Source = "proxmox"
	inc.ProxmoxState = ProxmoxStateUnavailable
	inc.PostLogs = "proxmox pve is unavailable"

	_ = wn.NotifyIncident(inc, FlappingResult{}, nil, now)
	inc.Recovered = true
	inc.PostLogs = "proxmox pve recovered from unavailable"
	_ = wn.NotifyIncident(inc, FlappingResult{}, nil, now.Add(time.Minute))
	if called != 2 {
		t.Fatalf("notifications = %d, want failure and recovery", called)
	}
}

func TestNotifyIncident_ProxmoxRespectsNotifyOff(t *testing.T) {
	called := 0
	settings := NotifySettings{Enabled: true, NotifyOn: "off", Cooldown: "5m"}
	settings.Normalize()
	wn := makeTestNotifier(settings, &called)
	inc := baseIncident("proxmox-pve", time.Now())
	inc.Source = "proxmox"

	if err := wn.NotifyIncident(inc, FlappingResult{}, nil, time.Now()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if called != 0 {
		t.Errorf("notifications = %d, want 0 when notify_on is off", called)
	}
}

// category=unknown reason=... is for a program. The webhook documents it, so it
// stays there, and a person is told the reason.
func TestAPersonIsToldTheReasonInWords(t *testing.T) {
	called := 0
	wn := makeTestNotifier(NotifySettings{Enabled: true, OnIncident: true}, &called)
	var sent notify.Event
	wn.Dispatcher.SetSendFunc(func(_ *notify.ProviderConfig, ev notify.Event) []error { sent = ev; return nil })
	crash := Analyze(CrashInfo{ExitCode: 137})
	if err := wn.NotifyIncident(baseIncident("web", time.Now()), FlappingResult{}, &crash, time.Now()); err != nil {
		t.Fatal(err)
	}
	if sent.Details != "category=unknown reason=SIGKILL, not reported as OOM-killed" {
		t.Errorf("the webhook's details changed: %q", sent.Details)
	}
	if sent.Plain != "SIGKILL, not reported as OOM-killed" {
		t.Errorf("a person reads %q", sent.Plain)
	}
}
