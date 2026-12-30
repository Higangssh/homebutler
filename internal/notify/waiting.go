package notify

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// An alert is written to disk, one file for each channel, before it is sent,
// and its file is removed when the channel says yes. What is left is what did
// not get through, whatever ended it: no network, a server that refused, or a
// process that was killed in between. Resend sends that later.

const (
	// settled is how old a file of another process is before Resend takes it
	// up. Until then its first send may be running, which takes ten seconds at
	// most. A process knows it of its own files.
	settled = 30 * time.Second
	// keptFor and keptMost bound what waits for one channel.
	keptFor  = 7 * 24 * time.Hour
	keptMost = 100
	// quietFor is how long Deliver leaves a channel alone after nobody
	// answered there, so twenty alerts at once do not take twenty timeouts.
	quietFor = 2 * time.Minute
)

// Dir is where alerts wait. A test points it elsewhere.
var Dir = func() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".homebutler", "notify", "waiting"), nil
}

// now and bootClock are the clocks. A test sets them.
var (
	now       = time.Now
	bootClock = sinceBoot
)

// lane is one place alerts go to: a channel, or one user of the chat.
type lane struct {
	channel Channel
	chat    int64
}

func (l lane) String() string {
	if l.chat != 0 {
		return fmt.Sprintf("%s to %d", l.channel, l.chat)
	}
	return string(l.channel)
}

// kept is one file. It holds no address and no error text: the address is read
// from the config when it is sent, so a corrected token is simply used.
type kept struct {
	Channel Channel `json:"channel"`
	// Chat is a user of the Telegram chat, and 0 for the channel's own chat_id.
	Chat   int64     `json:"chat,omitempty"`
	Event  Event     `json:"event"`
	KeptAt time.Time `json:"kept_at"`
	// Boot and UpMS are sinceBoot when it was kept.
	Boot string `json:"boot,omitempty"`
	UpMS int64  `json:"up_ms,omitempty"`

	path string
	age  time.Duration
}

func (k *kept) lane() lane { return lane{k.Channel, k.Chat} }

// subject is what an event is about, across its states.
func (e Event) subject() string { return e.Source + "\x00" + e.Name + "\x00" + e.Target }

// box is what one process remembers beside the files. A restart forgets it, so
// that a corrected config is tried at once.
type box struct {
	mu    sync.Mutex
	lanes map[lane]*laneState
	// own are the files this process wrote, and whether their first send is
	// still running.
	own map[string]bool
	// sent are files whose alert went out and that could not be removed.
	sent map[string]bool
	// told are the troubles with files that were logged.
	told map[string]bool
}

type laneState struct {
	// quietUntil holds back first sends, and nextTry late ones.
	quietUntil, nextTry time.Time
	// wait is how long the last late message that went out whole and got no
	// answer put nextTry off.
	wait time.Duration
	// said is the failure the log had last. Not its text, which for a DNS
	// error has a new port number in it each time.
	said string
}

func newBox() *box {
	return &box{lanes: map[lane]*laneState{}, own: map[string]bool{}, sent: map[string]bool{}, told: map[string]bool{}}
}

var here = newBox()

// state calls fn with what is remembered about l.
func (b *box) state(l lane, fn func(*laneState)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.lanes[l] == nil {
		b.lanes[l] = &laneState{}
	}
	fn(b.lanes[l])
}

// ErrLost is in the error of a channel whose alert was not sent and could not
// be kept either. Any other failure of Deliver is an alert that comes late.
var ErrLost = errors.New("it is lost, because it could not be kept")

// Deliver sends event through every configured channel, side by side, and
// returns one error per channel that failed. What did not get through is kept,
// and sent by Resend.
func Deliver(cfg *ProviderConfig, event Event) []error { return here.deliver(cfg, event) }

func (b *box) deliver(cfg *ProviderConfig, event Event) []error {
	if cfg == nil {
		return nil
	}
	if event.Host == "" {
		event.Host = cfg.hostName()
	}

	type try struct {
		provider
		path    string
		keepErr error
		err     error
	}
	var tries []*try
	for _, p := range providers {
		if p.enabled(cfg) {
			t := &try{provider: p}
			if p.channel == ChannelTelegram {
				t.path = event.held
			}
			if t.path == "" {
				t.path, t.keepErr = b.keep(p.channel, 0, event)
			}
			tries = append(tries, t)
		}
	}
	var wg sync.WaitGroup
	for _, t := range tries {
		wg.Go(func() { t.err = b.first(cfg, t.provider, event, t.path) })
	}
	wg.Wait()

	var errs []error
	for _, t := range tries {
		if t.err == nil {
			continue
		}
		err := fmt.Errorf("%w; kept, and sent once it works", t.err)
		if t.keepErr != nil {
			err = fmt.Errorf("%w; %w: %w", t.err, ErrLost, t.keepErr)
		}
		errs = append(errs, &ChannelError{Channel: t.channel, Err: err})
	}
	return errs
}

// first sends an alert for the first time. path is its file, or "" when it
// could not be kept: then this is the only try it gets, quiet or not.
func (b *box) first(cfg *ProviderConfig, p provider, event Event, path string) error {
	// Before this returns, Resend leaves the file alone.
	defer b.over(path)
	l := lane{channel: p.channel}
	var quiet bool
	b.state(l, func(s *laneState) { quiet = now().Before(s.quietUntil) })
	if quiet && path != "" {
		return errors.New("nobody answered there a moment ago")
	}
	err := p.send(cfg, event)
	if err == nil {
		b.arrived(l, event, path)
	} else if noAnswer(err) {
		b.state(l, func(s *laneState) { s.quietUntil = now().Add(quietFor) })
	}
	return err
}

// arrived is that event got through on time, and with it that l works.
func (b *box) arrived(l lane, event Event, path string) {
	// The end of something whose beginning still waits stays with it. By itself
	// "web is exited" would come after "web is running again", and have the
	// last word.
	if path != "" && (!isOver(event.Status) || !b.waits(l, event, path)) {
		b.remove(path)
	}
	b.state(l, func(s *laneState) { s.quietUntil, s.nextTry, s.wait = time.Time{}, time.Time{}, 0 })
}

// waits says whether an alert about the same thing as event is still on disk
// for l, beside event's own file at path.
func (b *box) waits(l lane, event Event, path string) bool {
	dir := filepath.Dir(path)
	names, _ := list(dir)
	return slices.ContainsFunc(names, func(name string) bool {
		k, err := read(filepath.Join(dir, name))
		return err == nil && k.path != path && k.lane() == l && k.Event.subject() == event.subject()
	})
}

// Hold keeps event for one user of the Telegram chat while the chat tries to
// send it, which can take minutes. done says how that ended: what did not reach
// the user is left to Resend, or is lost when the error says so.
//
// chat is 0 for the user whose private chat is the channel's own chat_id. What
// did not reach that one can go out at once as the plain line: sending the
// event returned here, instead of calling done, goes on with the same file.
func Hold(chat int64, event Event) (done func(reached bool) error, line Event) {
	path, err := here.keep(ChannelTelegram, chat, event)
	event.held = path
	return func(reached bool) error {
		if reached {
			here.arrived(lane{ChannelTelegram, chat}, event, path)
		}
		here.over(path)
		if reached {
			return nil
		}
		return err
	}, event
}

// over is that the first send of a file of this process has ended.
func (b *box) over(path string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, there := b.own[path]; there {
		b.own[path] = false
	}
}

func (b *box) keep(channel Channel, chat int64, event Event) (path string, err error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	at := now()
	k := kept{Channel: channel, Chat: chat, Event: event, KeptAt: at}
	boot, up := bootClock()
	k.Boot, k.UpMS = boot, up.Milliseconds()
	data, err := json.Marshal(k)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	// Under its real name only once it is whole. A crash before that leaves a
	// .tmp nobody reads.
	f, err := os.CreateTemp(dir, fmt.Sprintf("%d-%s-*.tmp", at.UnixNano(), channel))
	if err != nil {
		return "", err
	}
	path = strings.TrimSuffix(f.Name(), ".tmp") + ".json"
	b.mu.Lock()
	b.own[path] = true
	b.mu.Unlock()
	_, err = f.Write(data)
	// For a power cut. A file system that cannot do it still keeps the alert
	// for as long as the machine runs.
	_ = f.Sync()
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		b.remove(path)
		return "", err
	}
	return path, nil
}

// remove takes away the file of an alert that is done with, or remembers it on
// a disk that has turned read-only, so that it is not sent every minute.
func (b *box) remove(path string) {
	err := os.Remove(path)
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.own, path)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		delete(b.sent, path)
	} else {
		b.sent[path] = true
	}
}

// list is the names of the files in dir, oldest first.
func list(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	return names, err
}

// errBroken is a file with no alert in it, as a power cut can leave one.
var errBroken = errors.New("it does not hold an alert")

func read(path string) (*kept, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	k := &kept{path: path}
	if json.Unmarshal(data, k) != nil || k.Channel == "" {
		return nil, errBroken
	}
	k.setTimes()
	return k, nil
}

// inFlight says whether the first send of k may still be running. A negative
// age is a clock that was set back, and nothing waits for that to pass.
func (b *box) inFlight(k *kept) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if sending, own := b.own[k.path]; own {
		return sending
	}
	return k.age >= 0 && k.age < settled
}

// setTimes works out how old the alert is and puts its times right when the
// clock was set since, which is known within one run of a Linux machine.
func (k *kept) setTimes() {
	when := k.KeptAt
	k.age = now().Sub(k.KeptAt)
	boot, up := bootClock()
	if boot != "" && boot == k.Boot {
		k.age = up - time.Duration(k.UpMS)*time.Millisecond
		if at := now().Round(0).Add(-k.age); at.Sub(when).Abs() > time.Minute {
			k.Event.Time = k.Event.Time.Add(at.Sub(when))
			when = at
		}
	}
	k.KeptAt = when
	// An alert is kept seconds after what it tells of, or minutes when the
	// chat had it first. Any other gap is the clock being set between the two.
	if gap := when.Sub(k.Event.Time); gap < 0 || gap > time.Hour {
		k.Event.Time = when
	}
}

// WaitingChannel is what waits for one channel.
type WaitingChannel struct {
	Count int
	Since time.Time
}

// Waiting is what could not be sent and has not been given up on, for doctor.
// chats are the users the chat writes to now: what waits for anyone else is
// never sent.
func Waiting(chats []int64) map[Channel]WaitingChannel {
	waiting := map[Channel]WaitingChannel{}
	dir, err := Dir()
	if err != nil {
		return waiting
	}
	names, _ := list(dir)
	for _, name := range names {
		k, err := read(filepath.Join(dir, name))
		if err != nil || k.age > keptFor || (k.Chat != 0 && !slices.Contains(chats, k.Chat)) {
			continue
		}
		w := waiting[k.Channel]
		if w.Count == 0 || k.KeptAt.Before(w.Since) {
			w.Since = k.KeptAt
		}
		w.Count++
		waiting[k.Channel] = w
	}
	return waiting
}
