package chat

import (
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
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

// Before anything is sent, the alert is held for every user, and it is let go
// for each as soon as they have it. The covered chat gets it as the plain line
// when Telegram refuses the chat's own, whatever the refusal.
func TestAnAlertIsHeldUntilItsUserHasIt(t *testing.T) {
	h := newHarness(t, capability.RiskWrite, alice, bob)
	var log []string
	hold := func(user int64) func(bool) {
		log = append(log, fmt.Sprint("held ", user))
		return func(reached bool) { log = append(log, fmt.Sprint(user, " ", reached, " ", len(h.alertMessages()))) }
	}
	j := h.bot.newJob(demoIncident(), alertRestart, alice, hold)
	h.bot.sendAlert(t.Context(), j)
	h.bot.finish(j)
	want := []string{fmt.Sprint("held ", alice), fmt.Sprint("held ", bob), fmt.Sprint(alice, " true 1"), fmt.Sprint(bob, " true 2")}
	if !slices.Equal(log, want) {
		t.Errorf("%q, want %q", log, want)
	}

	log = nil
	h.tg.failSends, h.tg.sendStatus = 2, http.StatusForbidden
	j = h.bot.newJob(demoIncident(), alertRestart, alice, hold)
	h.bot.sendAlert(t.Context(), j)
	h.bot.finish(j)
	if want := []string{fmt.Sprint(bob, " true 2"), fmt.Sprint(alice, " false 2")}; !slices.Equal(log[2:], want) {
		t.Errorf("%q, want %q", log[2:], want)
	}
}

// Listed twice, somebody still gets one alert, and nothing of it is left over.
func TestAUserListedTwiceIsOne(t *testing.T) {
	h := newHarness(t, capability.RiskWrite, alice, alice)
	var log []string
	j := h.bot.newJob(demoIncident(), alertRestart, 0, func(user int64) func(bool) {
		log = append(log, "held")
		return func(reached bool) { log = append(log, fmt.Sprint(reached)) }
	})
	h.bot.sendAlert(t.Context(), j)
	h.bot.finish(j)
	if !slices.Equal(log, []string{"held", "true"}) || len(h.alertMessages()) != 1 {
		t.Errorf("%q, %d messages", log, len(h.alertMessages()))
	}
}
