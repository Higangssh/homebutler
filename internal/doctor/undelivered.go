package doctor

import (
	"fmt"
	"slices"
	"time"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/notify"
)

// undeliveredAfter leaves out what a restarted router explains.
const undeliveredAfter = 10 * time.Minute

// checkUndelivered reports a channel whose alerts are kept because they could
// not be sent. That channel cannot say so itself, and the log is read by nobody
// who does not already know.
func checkUndelivered(r *Result, cfg *config.Config, now time.Time) {
	if cfg == nil {
		return
	}
	var chats []int64
	if cfg.Chat.Enabled {
		chats = cfg.Chat.AllowedUsers
	}
	waiting := notify.Waiting(chats)
	enabled := cfg.Notify.EnabledChannels()
	for _, channel := range cfg.Notify.PresentChannels() {
		w := waiting[channel]
		if w.Count == 0 || now.Sub(w.Since) <= undeliveredAfter {
			continue
		}
		title, from := fmt.Sprintf("%d alerts could not be sent through %s", w.Count, channel), "The first is"
		kept := "They are kept for 7 days and go out"
		if w.Count == 1 {
			title, from = fmt.Sprintf("1 alert could not be sent through %s", channel), "It is"
			kept = "It is kept for 7 days and goes out"
		}
		action, command := "See what is wrong with the channel.", "homebutler notify test"
		if !slices.Contains(enabled, channel) {
			// The chat needs no chat_id, and the test does not run without one.
			action, command = "The log of homebutler watch start says what is wrong.", ""
		}
		r.add(SeverityWarn, "notifications", title,
			fmt.Sprintf("%s from %s. %s once %s takes a message and homebutler watch start runs.",
				from, w.Since.Local().Format("Mon 2 Jan 15:04"), kept, channel),
			action, command)
	}
}
