package watch

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Higangssh/homebutler/internal/notify"
)

type WatchNotifier struct {
	Settings   NotifySettings
	Dispatcher *notify.Dispatcher

	// Chat, when set, also takes each incident worth telling as a chat
	// message with its context and buttons (#434). Settings still decide
	// which incidents are worth telling, and the cooldown still applies:
	// the chat changes how an alert arrives, not whether it does.
	Chat ChatAlerter
	// CoveredChat is notify.telegram.chat_id when it is a private chat the
	// chat already sends to, and zero otherwise. An incident the chat took
	// then skips the plain Telegram line, so the same incident does not
	// reach the phone twice; the other channels are sent as before. When
	// the chat did not take it, or took it and could not deliver it to that
	// chat, the Telegram line goes out as it always has.
	CoveredChat int64
	// Log receives a plain line handed back by the chat that could not be
	// sent either, which nothing else would report. Nil is stderr.
	Log io.Writer

	mu sync.Mutex
	// alerted is when the chat last took an alert for each target that
	// covers CoveredChat.
	alerted map[string]time.Time
}

// ChatAlerted reports whether the chat took an alert for the target, in
// the chat CoveredChat names, at or after since.
func (wn *WatchNotifier) ChatAlerted(target string, since time.Time) bool {
	if wn == nil {
		return false
	}
	wn.mu.Lock()
	defer wn.mu.Unlock()
	at, ok := wn.alerted[target]
	return ok && !at.Before(since)
}

// ChatAlerter takes an incident for the chat. Alert reports whether it was
// taken; one that was not is sent through every channel as before. One that
// was taken but did not reach covered, the chat whose plain line was left
// out, is handed back through undelivered, which sends that line.
type ChatAlerter interface {
	Alert(inc Incident, status string, covered int64, undelivered func()) bool
}

func NewWatchNotifier(settings NotifySettings, providers *notify.ProviderConfig) *WatchNotifier {
	cooldown, err := time.ParseDuration(settings.Cooldown)
	if err != nil {
		cooldown = 5 * time.Minute
	}

	return &WatchNotifier{
		Settings:   settings,
		Dispatcher: notify.NewDispatcher(providers, cooldown),
	}
}

func (wn *WatchNotifier) NotifyIncident(inc Incident, flap FlappingResult, crash *CrashSummary, now time.Time) error {
	if wn == nil || !wn.Settings.Enabled || wn.Dispatcher == nil {
		return nil
	}

	shouldNotify := (inc.Source == "proxmox" && (wn.Settings.OnIncident || wn.Settings.OnFlapping)) ||
		(flap.IsFlapping && wn.Settings.OnFlapping) ||
		(!flap.IsFlapping && wn.Settings.OnIncident)
	if !shouldNotify {
		return nil
	}

	status := "restart"
	kind := "watch.incident"
	if flap.IsFlapping {
		status = "flapping"
		kind = "watch.flapping"
	}
	if inc.Recovered {
		status = "recovered"
		kind = "watch.recovery"
	}

	var details []string
	if crash != nil {
		details = append(details, fmt.Sprintf("category=%s reason=%s", crash.Category, crash.Reason))
	}
	if inc.Source == "proxmox" && inc.PostLogs != "" {
		details = append(details, inc.PostLogs)
	}

	event := notify.Event{
		Kind:        kind,
		Source:      "watch",
		Name:        inc.Container,
		Status:      status,
		Details:     strings.Join(details, "; "),
		Time:        inc.DetectedAt,
		Fingerprint: kind + ":" + inc.Container,
	}

	if wn.Chat == nil {
		errs := wn.Dispatcher.Send(event.Fingerprint, event, now)
		if len(errs) > 0 {
			return errs[0]
		}
		return nil
	}

	// One cooldown for both routes: the chat message and the plain line
	// are the same alert.
	if !wn.Dispatcher.Due(event.Fingerprint, now) {
		return nil
	}
	var undelivered func()
	if wn.CoveredChat != 0 {
		plain := event
		plain.Channels = []notify.Channel{notify.ChannelTelegram}
		undelivered = func() {
			for _, err := range wn.Dispatcher.SendImmediate(plain) {
				out := wn.Log
				if out == nil {
					out = os.Stderr
				}
				_, _ = fmt.Fprintf(out, "warning: the chat could not deliver the alert for %s, and the plain Telegram line failed too: %v\n",
					inc.Container, err)
			}
		}
	}
	if wn.Chat.Alert(inc, status, wn.CoveredChat, undelivered) && wn.CoveredChat != 0 {
		wn.mu.Lock()
		if wn.alerted == nil {
			wn.alerted = map[string]time.Time{}
		}
		wn.alerted[inc.Container] = time.Now()
		wn.mu.Unlock()
		var rest []notify.Channel
		if wn.Dispatcher.Providers != nil {
			for _, ch := range wn.Dispatcher.Providers.EnabledChannels() {
				if ch != notify.ChannelTelegram {
					rest = append(rest, ch)
				}
			}
		}
		if len(rest) == 0 {
			// An empty list would mean every channel.
			return nil
		}
		event.Channels = rest
	}
	errs := wn.Dispatcher.SendImmediate(event)
	if len(errs) > 0 {
		return errs[0]
	}
	return nil
}
