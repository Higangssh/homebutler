package watch

import (
	"slices"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/notify"
)

type fakeAlerter struct {
	take   bool
	alerts []string
}

func (f *fakeAlerter) Alert(inc Incident, status string) bool {
	f.alerts = append(f.alerts, inc.Container+":"+status)
	return f.take
}

// chatNotifier is a notifier with Telegram and ntfy configured, recording
// which channels each event was sent to.
func chatNotifier(chat *fakeAlerter, covers bool, sent *[][]notify.Channel) *WatchNotifier {
	providers := &notify.ProviderConfig{
		Telegram: &notify.TelegramConfig{BotToken: "t", ChatID: "1001"},
		Ntfy:     &notify.NtfyConfig{URL: "https://ntfy.example", Topic: "x"},
	}
	d := notify.NewDispatcher(providers, 5*time.Minute)
	d.SetSendFunc(func(cfg *notify.ProviderConfig, ev notify.Event) []error {
		*sent = append(*sent, cfg.EnabledChannels())
		return nil
	})
	wn := &WatchNotifier{
		Settings:           NotifySettings{Enabled: true, OnIncident: true, OnFlapping: true, Cooldown: "5m"},
		Dispatcher:         d,
		ChatCoversTelegram: covers,
	}
	if chat != nil {
		wn.Chat = chat
	}
	return wn
}

// One incident reaches the phone once: the chat message, and no plain
// Telegram line beside it, while the other channels get theirs.
func TestNotifyIncidentThroughTheChatSkipsTheTelegramLine(t *testing.T) {
	var sent [][]notify.Channel
	chat := &fakeAlerter{take: true}
	wn := chatNotifier(chat, true, &sent)
	now := time.Now()

	if err := wn.NotifyIncident(baseIncident("nginx", now), FlappingResult{}, nil, now); err != nil {
		t.Fatal(err)
	}
	if len(chat.alerts) != 1 || chat.alerts[0] != "nginx:restart" {
		t.Fatalf("the chat was given %v", chat.alerts)
	}
	if len(sent) != 1 || slices.Contains(sent[0], notify.ChannelTelegram) || !slices.Contains(sent[0], notify.ChannelNtfy) {
		t.Fatalf("sent through %v; want ntfy alone", sent)
	}

	// The same incident again inside the cooldown goes nowhere: one
	// cooldown covers both routes.
	if err := wn.NotifyIncident(baseIncident("nginx", now), FlappingResult{}, nil, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(chat.alerts) != 1 || len(sent) != 1 {
		t.Fatalf("inside the cooldown: chat %v, sent %v", chat.alerts, sent)
	}
}

// Only Telegram configured, and the chat covers it: nothing else is sent,
// rather than an empty channel list meaning every channel.
func TestNotifyIncidentThroughTheChatAloneSendsNoPlainLine(t *testing.T) {
	var sent [][]notify.Channel
	chat := &fakeAlerter{take: true}
	wn := chatNotifier(chat, true, &sent)
	wn.Dispatcher.Providers.Ntfy = nil
	now := time.Now()
	if err := wn.NotifyIncident(baseIncident("nginx", now), FlappingResult{}, nil, now); err != nil {
		t.Fatal(err)
	}
	if len(chat.alerts) != 1 || len(sent) != 0 {
		t.Fatalf("chat %v, sent %v; want the chat alone", chat.alerts, sent)
	}
}

// A chat that did not take the incident leaves the Telegram line as it was.
func TestNotifyIncidentNotTakenByTheChatKeepsTelegram(t *testing.T) {
	var sent [][]notify.Channel
	chat := &fakeAlerter{take: false}
	wn := chatNotifier(chat, true, &sent)
	now := time.Now()
	if err := wn.NotifyIncident(baseIncident("nginx", now), FlappingResult{}, nil, now); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || !slices.Contains(sent[0], notify.ChannelTelegram) {
		t.Fatalf("sent through %v; want Telegram too", sent)
	}
}

// A chat_id the chat does not reach, such as a group, keeps its line.
func TestNotifyIncidentToAGroupKeepsTelegram(t *testing.T) {
	var sent [][]notify.Channel
	chat := &fakeAlerter{take: true}
	wn := chatNotifier(chat, false, &sent)
	now := time.Now()
	if err := wn.NotifyIncident(baseIncident("nginx", now), FlappingResult{}, nil, now); err != nil {
		t.Fatal(err)
	}
	if len(chat.alerts) != 1 || len(sent) != 1 || !slices.Contains(sent[0], notify.ChannelTelegram) {
		t.Fatalf("chat %v, sent %v; want both", chat.alerts, sent)
	}
}

// What is worth telling is still watch.notify's: an incident it would not
// send does not reach the chat either.
func TestNotifyIncidentSettingsDecideForTheChatToo(t *testing.T) {
	var sent [][]notify.Channel
	chat := &fakeAlerter{take: true}
	wn := chatNotifier(chat, true, &sent)
	wn.Settings.OnIncident = false
	now := time.Now()
	if err := wn.NotifyIncident(baseIncident("nginx", now), FlappingResult{}, nil, now); err != nil {
		t.Fatal(err)
	}
	if len(chat.alerts) != 0 || len(sent) != 0 {
		t.Fatalf("chat %v, sent %v; want nothing", chat.alerts, sent)
	}
	recovered := baseIncident("pve", now)
	recovered.Source, recovered.Recovered = "proxmox", true
	if err := wn.NotifyIncident(recovered, FlappingResult{}, nil, now); err != nil {
		t.Fatal(err)
	}
	if len(chat.alerts) != 1 || chat.alerts[0] != "pve:recovered" {
		t.Fatalf("a Proxmox recovery reached the chat as %v", chat.alerts)
	}
}
