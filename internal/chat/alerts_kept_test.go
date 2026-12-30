package chat

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/notify"
	"github.com/Higangssh/homebutler/internal/watch"
)

// Without notify.telegram.chat_id the chat is the only way to its users, and an
// alert Telegram could not take was gone. One who blocked the bot is left alone.
func TestAlertsNobodyGotAreKeptForEachUser(t *testing.T) {
	for status, want := range map[int]int{
		http.StatusInternalServerError: 2, http.StatusTooManyRequests: 2, http.StatusUnauthorized: 2,
		http.StatusForbidden: 0, http.StatusBadRequest: 0,
	} {
		dir, old := filepath.Join(t.TempDir(), "waiting"), notify.Dir
		notify.Dir = func() (string, error) { return dir, nil }
		t.Cleanup(func() { notify.Dir = old })

		h := newHarness(t, capability.RiskWrite, alice, bob)
		h.tg.failSends, h.tg.sendStatus = 100, status
		wn := watch.NewWatchNotifier(watch.NotifySettings{Enabled: true, OnIncident: true, Cooldown: "5m"},
			&notify.ProviderConfig{Telegram: &notify.TelegramConfig{BotToken: testToken}})
		wn.Chat = h.bot
		stop := h.running()
		if err := wn.NotifyIncident(demoIncident(), watch.FlappingResult{}, nil, time.Now()); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool {
			h.tg.mu.Lock()
			defer h.tg.mu.Unlock()
			return h.tg.failSends == 98
		})
		stop()
		got := notify.Waiting([]int64{alice, bob})[notify.ChannelTelegram].Count
		mine := notify.Waiting([]int64{alice})[notify.ChannelTelegram].Count
		if got != want || mine != want/2 {
			t.Errorf("%d: %d alerts are kept, %d of them for alice; want %d", status, got, mine, want)
		}
	}
}
