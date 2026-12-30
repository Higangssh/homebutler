package watch

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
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
}

// ChatAlerter takes an incident for the chat. Alert reports whether it was
// taken; one that was not is sent through every channel as before. For one that
// was, hold is called for each user before Alert returns, and puts the alert on
// disk: the chat can be at it for minutes, and homebutler can be killed in
// them. done is called once for each of them, with whether the alert reached
// the user. When it did not, the plain line that was left out for covered is
// sent, and anyone else gets it once Telegram can be reached.
type ChatAlerter interface {
	Alert(inc Incident, status string, covered int64, hold func(user int64) (done func(reached bool))) bool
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

	var details, plain []string
	if crash != nil {
		plain = append(plain, crash.Reason)
		details = append(details, fmt.Sprintf("category=%s reason=%s", crash.Category, crash.Reason))
	}
	if inc.Source == "proxmox" && inc.PostLogs != "" {
		details = append(details, inc.PostLogs)
		plain = append(plain, inc.PostLogs)
	}

	event := notify.Event{
		Kind:        kind,
		Source:      "watch",
		Name:        inc.Container,
		Status:      status,
		Details:     strings.Join(details, "; "),
		Plain:       strings.Join(plain, "; "),
		Time:        inc.DetectedAt,
		Fingerprint: kind + ":" + inc.Container,
	}

	if wn.Chat == nil {
		return errors.Join(wn.Dispatcher.Send(event.Fingerprint, event, now)...)
	}

	// One cooldown for both routes: the chat message and the plain line
	// are the same alert.
	if !wn.Dispatcher.Due(event.Fingerprint, now) {
		return nil
	}
	line := event
	line.Channels = []notify.Channel{notify.ChannelTelegram}
	out := wn.Log
	if out == nil {
		out = os.Stderr
	}
	hold := func(user int64) func(bool) {
		covered := user == wn.CoveredChat
		if covered {
			user = 0 // the same chat, by the channel's own name
		}
		done, line := notify.Hold(user, line)
		return func(reached bool) {
			if !reached && covered {
				for _, err := range wn.Dispatcher.SendImmediate(line) {
					_, _ = fmt.Fprintf(out, "warning: the chat could not deliver the alert for %s, and the plain Telegram line failed too: %v\n",
						inc.Container, err)
				}
				return
			}
			if err := done(reached); err != nil {
				_, _ = fmt.Fprintf(out, "warning: the chat could not deliver the alert for %s to %d, and it could not be kept: %v\n",
					inc.Container, user, err)
			}
		}
	}
	if wn.Chat.Alert(inc, status, wn.CoveredChat, hold) && wn.CoveredChat != 0 {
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
	return errors.Join(wn.Dispatcher.SendImmediate(event)...)
}
