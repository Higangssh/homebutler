package notify

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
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
	// refusedFor is how long a channel that said no is not sent late alerts, and
	// at first one that took a message and said nothing. It covers a rate limit
	// and an app that is still starting, and a wrong token is not knocked with
	// every minute for a week.
	refusedFor = 10 * time.Minute
	// lateRoom is how much of a late message its lines take, in bytes. Slack
	// allows 3000 characters and is the narrowest.
	lateRoom = 2800
	// lateLine is what each line may always have, and lateExtra what stands
	// around it: the time, and since when.
	lateLine  = 300
	lateExtra = 100
	// lateTitle leaves room for the machine in the 256 Discord allows.
	lateTitle = 120

	// silentMost is how far apart the tries get for a receiver that never answers.
	silentMost = 12 * time.Hour

	lateNote = "This did not get through when it happened, as far as homebutler can tell. It may be over by now."
)

// Resend sends what Deliver and the chat could not, every minute until ctx ends.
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
	names, err := list(dir)
	if err != nil {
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

	waiting := b.load(dir, names, log)
	lanes := slices.SortedFunc(maps.Keys(waiting), func(x, y lane) int {
		return cmp.Or(cmp.Compare(x.channel, y.channel), cmp.Compare(x.chat, y.chat))
	})
	for _, l := range lanes {
		if ctx.Err() != nil {
			return
		}
		ks := b.limit(l, waiting[l], log)
		// Tried first: an alert that looks weeks old can be minutes old, from
		// before a reboot that put the clock right.
		if !b.resend(ctx, cfg, chats, l, ks, log) {
			b.expire(l, ks, log)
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
func (b *box) load(dir string, names []string, log io.Writer) map[lane][]*kept {
	waiting := map[lane][]*kept{}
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
		case !b.inFlight(k):
			waiting[k.lane()] = append(waiting[k.lane()], k)
		}
	}
	for _, ks := range waiting {
		slices.SortStableFunc(ks, func(x, y *kept) int { return x.Event.Time.Compare(y.Event.Time) })
	}
	return waiting
}

// expire gives up on what is too old.
func (b *box) expire(l lane, ks []*kept, log io.Writer) {
	old := 0
	for _, k := range ks {
		if k.age > keptFor {
			b.remove(k.path)
			old++
		}
	}
	if old > 0 {
		say(log, "%s: gave up on %s older than 7 days", l, alerts(old))
	}
}

// limit gives up on what is too much, and returns the rest. What lies between
// the first and the last about one thing goes first, so that one container in a
// restart loop does not push out a full disk.
func (b *box) limit(l lane, ks []*kept, log io.Writer) []*kept {
	over := len(ks) - keptMost
	if over <= 0 {
		return ks
	}

	first, last := map[string]*kept{}, map[string]*kept{}
	for _, k := range ks {
		if first[k.Event.subject()] == nil {
			first[k.Event.subject()] = k
		}
		last[k.Event.subject()] = k
	}
	var between, ends []*kept
	for _, k := range ks {
		if k == first[k.Event.subject()] || k == last[k.Event.subject()] {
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
// webhook one for each alert. It returns whether it is done with any of it.
func (b *box) resend(ctx context.Context, cfg *ProviderConfig, chats []int64, l lane, ks []*kept, log io.Writer) bool {
	if l.chat != 0 {
		if cfg.Telegram == nil || !slices.Contains(chats, l.chat) {
			return false
		}
		cfg = &ProviderConfig{host: cfg.host, Telegram: &TelegramConfig{
			BotToken: cfg.Telegram.BotToken, ChatID: strconv.FormatInt(l.chat, 10),
		}}
	}
	i := slices.IndexFunc(providers, func(p provider) bool { return p.channel == l.channel })
	if i < 0 || !providers[i].enabled(cfg) {
		return false // another process may have it
	}
	var wait bool
	b.state(l, func(s *laneState) { wait = now().Before(s.nextTry) })
	if wait {
		return false
	}

	sent, start := 0, now()
	var failed error
	refused := map[string]bool{}
	for rest := ks; len(rest) > 0 && ctx.Err() == nil; rest = rest[1:] {
		batch, event := rest[:1], rest[0].Event
		if refused[event.subject()] {
			continue // or the end would arrive before the beginning
		}
		if l.channel != ChannelWebhook {
			batch, event = lateMessage(rest)
			event.Host = cfg.hostName()
		}
		event.Late = true
		err := providers[i].send(cfg, event)
		if err == nil {
			sent += len(batch)
			for _, k := range batch {
				b.remove(k.path)
			}
		} else {
			failed = err
			refused[event.subject()] = true
		}
		// A refusal of one alert says nothing about the next, unless it is
		// that there are too many. A webhook that takes its time gets the rest
		// in the next pass: the other channels wait for the end of this one.
		if l.channel != ChannelWebhook || noAnswer(err) || statusOf(err) == http.StatusTooManyRequests ||
			now().Sub(start) >= passEvery {
			break
		}
	}

	status := statusOf(failed)
	if l.chat != 0 && (status == http.StatusBadRequest || status == http.StatusForbidden) {
		// They blocked the bot, or never wrote to it. The chat leaves such a
		// user alone too.
		for _, k := range ks {
			b.remove(k.path)
		}
		say(log, "%s: gave up on %s: %v", l, alerts(len(ks)), failed)
		return true
	}

	var news bool
	b.state(l, func(s *laneState) {
		var se *sendError
		taken := errors.As(failed, &se) && se.taken
		s.quietUntil = time.Time{}
		if noAnswer(failed) {
			// While Resend is at it, nobody else has to wait for a timeout.
			s.quietUntil = now().Add(quietFor)
		}
		said := ""
		switch {
		case taken:
			// Nothing tells a receiver that froze from one that has the message
			// and never answers. The first is owed it and the second is not to
			// get it every minute, so it is asked less and less often.
			s.wait = min(max(refusedFor, 2*s.wait), silentMost)
			s.nextTry = now().Add(s.wait)
			said = "no answer"
		case noAnswer(failed):
			said = "no answer"
		case failed != nil:
			s.nextTry = now().Add(refusedFor)
			said = strconv.Itoa(status)
		}
		if !taken {
			s.wait = 0
		}
		news = said != "" && said != s.said
		s.said = said
	})
	if sent > 0 {
		say(log, "%s: sent %s late", l, alerts(sent))
	}
	if left := len(ks) - sent; news {
		verb := "are"
		if left == 1 {
			verb = "is"
		}
		say(log, "%s: %s %s waiting: %v", l, alerts(left), verb, failed)
	}
	return sent > 0
}

// lateMessage is one message for what waits, oldest first, and which of it the
// message covers: one line about each thing, with where it stood last. What
// does not fit stays for the next message.
func lateMessage(ks []*kept) ([]*kept, Event) {
	bySubject := map[string][]*kept{}
	for _, k := range ks {
		bySubject[k.Event.subject()] = append(bySubject[k.Event.subject()], k)
	}
	subjects := slices.SortedFunc(maps.Values(bySubject), func(x, y []*kept) int {
		a, b := x[len(x)-1], y[len(y)-1]
		return cmp.Or(a.Event.Time.Compare(b.Event.Time), strings.Compare(a.path, b.path))
	})

	var lines []string
	var covered []*kept
	var last Event
	size, high, over := len(lateNote), false, true
	// A single one can say all it has to: a message about backups has a line
	// for each app.
	most := max(lateLine, (lateRoom-size)/len(subjects)-lateExtra)
	for _, about := range subjects {
		line := lateText(about, most)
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

// cut is s as one line of at most this many bytes.
func cut(s string, most int) string {
	s = oneLine(s, most)
	return strings.ToValidUTF8(s[:min(len(s), most)], "")
}

// lateText is the line about one thing: where it stood last and when.
func lateText(about []*kept, most int) string {
	last := about[len(about)-1].Event
	text := what(last)
	if d := chatDetails(last); d != "" {
		text += ": " + d
	}
	if a := actionLine(last); a != "" {
		text += " (" + a + ")"
	}
	line := statusIcon(last.Status) + " " + last.Time.Local().Format("Mon 2 Jan 15:04") + "  " + cut(text, most)
	if len(about) > 1 {
		first, at := about[0].Event.Time.Local(), "15:04"
		if first.YearDay() != last.Time.Local().YearDay() {
			at = "Mon 2 Jan 15:04"
		}
		line += fmt.Sprintf(" (%s since %s)", alerts(len(about)), first.Format(at))
	}
	return line
}
