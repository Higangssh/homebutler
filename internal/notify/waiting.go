package notify

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Higangssh/homebutler/internal/appendfile"
)

// An alert is written to disk, one file for each channel, before it is sent,
// and its file is removed when the channel says yes. What is left is what did
// not get through, whatever ended it: no network, a server that refused, or a
// process that was killed in between. Resend sends that later.

const (
	// settled is how old a file is before Resend takes it up. Until then its
	// first send may be running, which takes ten seconds at most.
	settled = 30 * time.Second
	// keptFor and keptMost bound what waits for one channel.
	keptFor  = 7 * 24 * time.Hour
	keptMost = 100
	// quietFor is how long Deliver leaves a channel alone after nobody
	// answered there, so twenty alerts at once do not take twenty timeouts.
	quietFor = 2 * time.Minute
	// maxKept is far more than one alert takes.
	maxKept = 1 << 20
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
	// inFlight is that its first send may still be running.
	inFlight bool
}

func (k *kept) lane() lane { return lane{k.Channel, k.Chat} }

// subject is what an alert is about, across its states.
func (k *kept) subject() string { return k.Event.Source + "\x00" + k.Event.Name }

// box is what one process remembers beside the files. A restart forgets it, so
// that a corrected config is tried at once.
type box struct {
	mu    sync.Mutex
	lanes map[lane]*laneState
	// sent are files whose alert went out and that could not be removed.
	sent map[string]bool
	// told are the troubles with files that were logged.
	told map[string]bool
}

type laneState struct {
	// quietUntil holds back first sends, and nextTry late ones.
	quietUntil, nextTry time.Time
	// said is the failure the log had last. Not its text, which for a DNS
	// error has a new port number in it each time.
	said string
}

func newBox() *box {
	return &box{lanes: map[lane]*laneState{}, sent: map[string]bool{}, told: map[string]bool{}}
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
			t.path, t.keepErr = keep(p.channel, 0, event)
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
		if t.err != nil {
			errs = append(errs, &ChannelError{Channel: t.channel, Err: t.err, Kept: t.keepErr == nil, KeepErr: t.keepErr})
		}
	}
	return errs
}

// first sends an alert for the first time. path is its file, or "" when it
// could not be kept: then this is the only try it gets, quiet or not.
func (b *box) first(cfg *ProviderConfig, p provider, event Event, path string) error {
	l := lane{channel: p.channel}
	var quiet bool
	b.state(l, func(s *laneState) { quiet = now().Before(s.quietUntil) })
	if quiet && path != "" {
		return errors.New("nobody answered there a moment ago")
	}
	err := p.send(cfg, event)
	if err == nil {
		if path != "" {
			b.remove(path)
		}
		b.state(l, func(s *laneState) { s.quietUntil, s.nextTry = time.Time{}, time.Time{} })
	} else if noAnswer(err) {
		b.state(l, func(s *laneState) { s.quietUntil = now().Add(quietFor) })
	}
	return err
}

// KeepFor keeps event for one user of the Telegram chat, whom the chat could
// not reach.
func KeepFor(chat int64, event Event) error {
	_, err := keep(ChannelTelegram, chat, event)
	return err
}

func keep(channel Channel, chat int64, event Event) (path string, err error) {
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
	f, err := os.CreateTemp(dir, fmt.Sprintf("%d-%s-*.json", at.UnixNano(), channel))
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	// For a power cut. A file system that cannot do it still keeps the alert
	// for as long as the machine runs.
	_ = f.Sync()
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// remove takes away the file of an alert that is done with, or remembers it on
// a disk that has turned read-only, so that it is not sent every minute.
func (b *box) remove(path string) {
	err := os.Remove(path)
	b.mu.Lock()
	defer b.mu.Unlock()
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
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	return names, err
}

// errBroken is a file with no alert in it, as a power cut leaves one.
var errBroken = errors.New("it does not hold an alert")

func read(path string) (*kept, error) {
	f, err := appendfile.OpenNoFollow(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxKept))
	if err != nil {
		return nil, err
	}
	k := &kept{path: path}
	if json.Unmarshal(data, k) != nil || k.Channel == "" {
		// Another process may be writing it.
		if info, err := f.Stat(); err != nil || inFlight(now().Sub(info.ModTime())) {
			return nil, fs.ErrNotExist
		}
		return nil, errBroken
	}
	k.setTimes()
	return k, nil
}

// inFlight says whether something this old may still be on its way. A negative
// age is a clock that was set back, and nothing waits for that to pass.
func inFlight(age time.Duration) bool { return age >= 0 && age < settled }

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
	// An alert from an earlier run of the machine is not on its way.
	k.inFlight = boot == k.Boot && inFlight(k.age)
	// An alert is kept seconds after what it tells of. Any other gap is the
	// clock being set between the two.
	if gap := when.Sub(k.Event.Time); gap < 0 || gap > 10*time.Minute {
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
