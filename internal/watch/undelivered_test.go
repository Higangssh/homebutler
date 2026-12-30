package watch

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/notify"
)

// waitingDir points the alerts that wait at a folder of this test, and returns
// a function that makes what is in it an hour older.
func waitingDir(t *testing.T) (dir string, age func()) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "waiting")
	old := notify.Dir
	t.Cleanup(func() { notify.Dir = old })
	notify.Dir = func() (string, error) { return dir, nil }
	return dir, func() {
		t.Helper()
		files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		for _, path := range files {
			var k map[string]any
			data, err := os.ReadFile(path)
			if err == nil {
				err = json.Unmarshal(data, &k)
			}
			if err != nil {
				t.Fatal(err)
			}
			at, err := time.Parse(time.RFC3339Nano, k["kept_at"].(string))
			if err != nil {
				t.Fatal(err)
			}
			k["kept_at"] = at.Add(-time.Hour)
			delete(k, "boot")
			data, _ = json.Marshal(k)
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// The cooldown starts with the first crash, though nobody heard of it. The
// outage ends before the next one is due, and it must not have been for
// nothing.
func TestACrashDuringAnOutageIsToldLate(t *testing.T) {
	_, age := waitingDir(t)
	var mu sync.Mutex
	up := false
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if !up {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		got = append(got, r.Header.Get("Title")+"\n"+string(body))
	}))
	defer srv.Close()
	cfg := &notify.ProviderConfig{Ntfy: &notify.NtfyConfig{URL: srv.URL, Topic: "x"}}
	cfg.SetHost("homelab")
	wn := NewWatchNotifier(NotifySettings{Enabled: true, OnIncident: true, Cooldown: "5m"}, cfg)

	crashed := time.Now().Add(-time.Hour)
	crash := &CrashSummary{Category: "unknown", Reason: "SIGKILL"}
	for i := range 2 {
		at := crashed.Add(time.Duration(i) * time.Second)
		err := wn.NotifyIncident(baseIncident("web", at), FlappingResult{}, crash, at)
		if (err != nil) != (i == 0) {
			t.Fatalf("crash %d: %v", i, err)
		}
	}
	age()
	mu.Lock()
	up = true
	mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	notify.Resend(ctx, cfg, nil, io.Discard)

	if len(got) != 1 || !strings.HasPrefix(got[0], "homebutler on homelab: Late: web restart\n") ||
		!strings.Contains(got[0], crashed.Format("Mon 2 Jan 15:04")+"  web restart: SIGKILL\n") {
		t.Errorf("arrived: %q", got)
	}
}

func TestEveryChannelThatFailedIsReturned(t *testing.T) {
	waitingDir(t)
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Close()
	wn := NewWatchNotifier(NotifySettings{Enabled: true, OnIncident: true}, &notify.ProviderConfig{
		Slack: &notify.SlackConfig{WebhookURL: srv.URL}, Webhook: &notify.WebhookConfig{URL: srv.URL}})
	for _, chat := range []ChatAlerter{nil, &fakeAlerter{take: true}} {
		wn.Chat = chat
		err := wn.NotifyIncident(baseIncident("web", time.Now()), FlappingResult{}, nil, time.Now().Add(time.Hour))
		if err == nil || !strings.Contains(err.Error(), "slack: ") || !strings.Contains(err.Error(), "webhook: ") {
			t.Errorf("got %v, want both channels", err)
		}
		wn.Dispatcher.Cooldown = 0
	}
}

// A user of the chat who is not notify.telegram.chat_id has no plain line to
// fall back on.
func TestAnAlertTheChatCouldNotDeliverIsKeptForItsUser(t *testing.T) {
	waitingDir(t)
	var sent [][]notify.Channel
	chat := &fakeAlerter{take: true}
	wn := chatNotifier(chat, false, &sent)
	now := time.Now()
	if err := wn.NotifyIncident(baseIncident("nginx", now), FlappingResult{}, nil, now); err != nil {
		t.Fatal(err)
	}
	chat.undelivered(1002)
	if w := notify.Waiting([]int64{1002}); w[notify.ChannelTelegram].Count != 1 {
		t.Errorf("waiting: %v", w)
	}
	if len(sent) != 1 {
		t.Errorf("sent through %v", sent)
	}
}

// The chat can be at it for minutes, and homebutler can be killed in them.
func TestAnAlertTheChatTookIsOnDisk(t *testing.T) {
	waitingDir(t)
	var sent [][]notify.Channel
	chat := &fakeAlerter{take: true, held: []int64{1001, 1002}}
	wn := chatNotifier(chat, true, &sent)
	now := time.Now()
	if err := wn.NotifyIncident(baseIncident("nginx", now), FlappingResult{}, nil, now); err != nil {
		t.Fatal(err)
	}
	if w := notify.Waiting(chat.held); w[notify.ChannelTelegram].Count != 2 {
		t.Errorf("waiting: %v", w)
	}
}
