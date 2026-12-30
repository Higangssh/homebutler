package notify

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/appendfile"
	"github.com/Higangssh/homebutler/internal/filelock"
)

const (
	passEvery = time.Minute
	// refusedFor is how long a channel that said no is not sent late alerts.
	// It covers a rate limit and an app that is still starting, and a wrong
	// token is not knocked with every minute for a week.
	refusedFor = 10 * time.Minute
	// lateRoom is how much of a late message its lines take, in bytes. Slack
	// allows 3000 characters and is the narrowest.
	lateRoom = 2800
	lateLine = 300
	// lateTitle leaves room for the machine in the 256 Discord allows.
	lateTitle = 120

	lateNote = "This did not get through when it happened, as far as homebutler can tell. It may be over by now."
)

// Resend sends what Deliver and KeepFor could not, every minute until ctx ends.
// chats are the users of the Telegram chat when it runs here. It says on log
// what it does.
func Resend(ctx context.Context, cfg *ProviderConfig, chats []int64, log io.Writer) {
	if cfg == nil {
		cfg = &ProviderConfig{}
	}
	pass := func() {
		// A panic in any goroutine would end the watching with it.
		defer func() {
			if r := recover(); r != nil {
				say(log, "panic while sending late alerts: %v", r)
			}
		}()
		here.pass(ctx, cfg, chats, log)
	}
	tick := time.NewTicker(passEvery)
	defer tick.Stop()
	for ctx.Err() == nil {
		pass()
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

func say(log io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(log, "  → "+format+"\n", args...)
}

func alerts(n int) string {
	if n == 1 {
		return "1 alert"
	}
	return fmt.Sprintf("%d alerts", n)
}

// pass sends once what is there. Two processes can have the same home, and only
// one of them does it at a time.
func (b *box) pass(ctx context.Context, cfg *ProviderConfig, chats []int64, log io.Writer) {
	dir, err := Dir()
	if err != nil {
		return
	}
	if names, err := list(dir); err != nil {
		b.sayOnce(log, dir, "alerts that wait cannot be read: %v", err)
		return
	} else if len(names) == 0 {
		return
	}
	// A file system that cannot lock is no reason to send nothing.
	if f, err := appendfile.OpenNoFollow(filepath.Join(dir, ".lock"), os.O_RDWR|os.O_CREATE, 0o600); err == nil {
		defer func() { _ = f.Close() }()
		if err := filelock.Try(f); filelock.Held(err) {
			return
		} else if err == nil {
			defer filelock.Unlock(f)
		}
	}

	waiting := b.load(dir, log)
	lanes := slices.SortedFunc(maps.Keys(waiting), func(x, y lane) int {
		// The webhook last: it gets each alert by itself.
		last := func(l lane) int {
			if l.channel == ChannelWebhook {
				return 1
			}
			return 0
		}
		return cmp.Or(last(x)-last(y), cmp.Compare(x.channel, y.channel), cmp.Compare(x.chat, y.chat))
	})
	for _, l := range lanes {
		if ks := b.limit(l, waiting[l], log); ctx.Err() == nil && len(ks) > 0 {
			b.resend(ctx, cfg, chats, l, ks, log)
		}
	}
}

func (b *box) sayOnce(log io.Writer, key, format string, args ...any) {
	b.mu.Lock()
	told := b.told[key]
	b.told[key] = true
	b.mu.Unlock()
	if !told {
		say(log, format, args...)
	}
}

// load reads what waits, by where it goes and oldest first, without what may be
// on its way for the first time.
func (b *box) load(dir string, log io.Writer) map[lane][]*kept {
	waiting := map[lane][]*kept{}
	names, _ := list(dir)
	for _, name := range names {
		path := filepath.Join(dir, name)
		b.mu.Lock()
		sent := b.sent[path]
		b.mu.Unlock()
		if sent {
			b.sayOnce(log, dir+" stuck", "alerts that are done with cannot be removed from %s; they can arrive again after a restart", dir)
			b.remove(path)
			continue
		}
		k, err := read(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case errors.Is(err, errBroken):
			say(log, "removed %s: %v", path, err)
			b.remove(path)
		case err != nil:
			b.sayOnce(log, path, "an alert that waits cannot be read: %v", err)
		case !k.inFlight:
			waiting[k.lane()] = append(waiting[k.lane()], k)
		}
	}
	for _, ks := range waiting {
		slices.SortStableFunc(ks, func(x, y *kept) int { return x.Event.Time.Compare(y.Event.Time) })
	}
	return waiting
}

// limit gives up on what is too old or too much, and returns the rest. Over the
// limit, what lies between the first and the last about one thing goes first,
// so that one container in a restart loop does not push out a full disk.
func (b *box) limit(l lane, ks []*kept, log io.Writer) []*kept {
	n := len(ks)
	ks = slices.DeleteFunc(ks, func(k *kept) bool {
		if k.age > keptFor {
			b.remove(k.path)
			return true
		}
		return false
	})
	if old := n - len(ks); old > 0 {
		say(log, "%s: gave up on %s older than 7 days", l, alerts(old))
	}
	over := len(ks) - keptMost
	if over <= 0 {
		return ks
	}

	first, last := map[string]*kept{}, map[string]*kept{}
	for _, k := range ks {
		if first[k.subject()] == nil {
			first[k.subject()] = k
		}
		last[k.subject()] = k
	}
	var between, ends []*kept
	for _, k := range ks {
		if k == first[k.subject()] || k == last[k.subject()] {
			ends = append(ends, k)
		} else {
			between = append(between, k)
		}
	}
	drop := append(between, ends...)[:over]
	for _, k := range drop {
		b.remove(k.path)
	}
	say(log, "%s: gave up on %s, because more than %d were waiting", l, alerts(over), keptMost)
	return slices.DeleteFunc(ks, func(k *kept) bool { return slices.Contains(drop, k) })
}

// resend sends what waits in one lane: one message with all of it, or for the
// webhook one for each alert.
func (b *box) resend(ctx context.Context, cfg *ProviderConfig, chats []int64, l lane, ks []*kept, log io.Writer) {
	if l.chat != 0 {
		if cfg.Telegram == nil || !slices.Contains(chats, l.chat) {
			return
		}
		cfg = &ProviderConfig{host: cfg.host, Telegram: &TelegramConfig{
			BotToken: cfg.Telegram.BotToken, ChatID: strconv.FormatInt(l.chat, 10),
		}}
	}
	i := slices.IndexFunc(providers, func(p provider) bool { return p.channel == l.channel })
	if i < 0 || !providers[i].enabled(cfg) {
		return // another process may have it
	}
	var wait bool
	b.state(l, func(s *laneState) { wait = now().Before(s.nextTry) })
	if wait {
		return
	}

	sent, taken := 0, 0
	var failed error
	for rest := ks; len(rest) > 0 && ctx.Err() == nil; rest = rest[1:] {
		batch, event := rest[:1], rest[0].Event
		if l.channel != ChannelWebhook {
			batch, event = lateMessage(rest)
			event.Host = cfg.hostName()
		}
		event.Late = true
		err := providers[i].send(cfg, event)
		var se *sendError
		switch {
		case err == nil:
			sent += len(batch)
		case errors.As(err, &se) && se.taken:
			// Sent again, it would arrive again from a receiver that is only
			// slow, every minute for a week.
			taken += len(batch)
		default:
			failed = err
			batch = nil
		}
		for _, k := range batch {
			b.remove(k.path)
		}
		// A refusal of one alert says nothing about the next, unless it is
		// that there are too many.
		if l.channel != ChannelWebhook || noAnswer(err) || (se != nil && se.status == 429) {
			break
		}
	}

	var news bool
	b.state(l, func(s *laneState) {
		s.quietUntil = time.Time{}
		if taken > 0 || noAnswer(failed) {
			// While Resend is at it, nobody else has to wait for a timeout.
			s.quietUntil = now().Add(quietFor)
		}
		said := ""
		switch {
		case noAnswer(failed):
			said = "no answer"
		case failed != nil:
			s.nextTry = now().Add(refusedFor)
			said = "refused"
			var se *sendError
			if errors.As(failed, &se) {
				said = strconv.Itoa(se.status)
			}
		}
		news = said != "" && said != s.said
		s.said = said
	})
	if sent > 0 {
		say(log, "%s: sent %s late", l, alerts(sent))
	}
	if taken > 0 {
		say(log, "%s: took %s and did not answer; not sent again", l, alerts(taken))
	}
	if left := len(ks) - sent - taken; news {
		verb := "are"
		if left == 1 {
			verb = "is"
		}
		say(log, "%s: %s %s waiting: %v", l, alerts(left), verb, failed)
	}
}

// lateMessage is one message for what waits, oldest first, and which of it the
// message covers: one line about each thing, with where it stood last. What
// does not fit stays for the next message.
func lateMessage(ks []*kept) ([]*kept, Event) {
	bySubject := map[string][]*kept{}
	for _, k := range ks {
		bySubject[k.subject()] = append(bySubject[k.subject()], k)
	}
	subjects := slices.SortedFunc(maps.Values(bySubject), func(x, y []*kept) int {
		a, b := x[len(x)-1], y[len(y)-1]
		return cmp.Or(a.Event.Time.Compare(b.Event.Time), strings.Compare(a.path, b.path))
	})

	var lines []string
	var covered []*kept
	var last Event
	size, high, over := len(lateNote), false, true
	for _, about := range subjects {
		line := lateText(about)
		if size += len(line) + 1; size > lateRoom && len(lines) > 0 {
			break
		}
		lines = append(lines, line)
		covered = append(covered, about...)
		last = about[len(about)-1].Event
		high = high || priorityFor(last) == PriorityHigh
		over = over && isOver(last.Status)
	}

	message := Event{Title: "Late: " + alerts(len(covered)), Status: "warning", Time: last.Time.Local(),
		Plain: strings.Join(append(lines, lateNote), "\n")}
	if len(covered) == 1 {
		message.Title = "Late: " + oneLine(what(last), lateTitle)
	}
	if high {
		message.Status = "critical"
	} else if over {
		message.Status = "ok"
	}
	return covered, message
}

// lateText is the line about one thing: where it stood last and when.
func lateText(about []*kept) string {
	last := about[len(about)-1].Event
	text := what(last)
	if d := chatDetails(last); d != "" {
		text += ": " + d
	}
	if a := actionLine(last); a != "" {
		text += " (" + a + ")"
	}
	line := statusIcon(last.Status) + " " + last.Time.Local().Format("Mon 2 Jan 15:04") + "  " + oneLine(text, lateLine)
	if len(about) > 1 {
		first, at := about[0].Event.Time.Local(), "15:04"
		if first.YearDay() != last.Time.Local().YearDay() {
			at = "Mon 2 Jan 15:04"
		}
		line += fmt.Sprintf(" (%s since %s)", alerts(len(about)), first.Format(at))
	}
	return line
}
