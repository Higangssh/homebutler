package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Higangssh/homebutler/internal/appendfile"
	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/filelock"
	"github.com/Higangssh/homebutler/internal/mcp"
)

// An Asker asks one person on Telegram whether a call may run, and waits for
// the answer. It is for a call that came from somewhere other than the chat:
// the chat's own proposals are answered by the person who asked for them.
//
// The question lives in the memory of the process that asks it. No file or
// socket means "approved", so there is nothing to forge or to use again: what
// Telegram says the approver pressed is the only way to an Approval, and the
// call to run comes out of the Approval and not from the caller.
//
// It needs a bot that nothing else reads. Telegram gives each press to one
// reader, and a press the chat took would be lost here.
//
// Everything that can go wrong ends in the call not running.

const (
	// answerWithin is how long a question can be answered, without AskOptions
	// that say otherwise.
	answerWithin = 5 * time.Minute
	// startWithin is how long after the press the call may still start. It is
	// for a computer that slept in between.
	startWithin = time.Minute
	// turnWithin is how long a call waits for the question before it, and
	// maxWaiting how many calls of one process do.
	turnWithin = 40 * time.Second
	maxWaiting = 5
	// After maxUnapproved questions in a row without an Approve nothing is
	// asked for pauseFor, by any process of this user, so an agent cannot tire
	// the person into pressing it. A Decline counts too.
	maxUnapproved = 3
	pauseFor      = 15 * time.Minute

	// callWithin bounds one request to Telegram, and settleWithin everything
	// done to show how an approved call ended.
	callWithin   = 10 * time.Second
	pollGrace    = 5 * time.Second // on top of what Telegram was asked to hold
	settleWithin = 30 * time.Second

	askLockFile  = "ask.lock"
	askStateFile = "state.json"
	askAuditFile = "audit.jsonl"

	askTokenKey = "mcp.approval.bot_token"
)

// AskOptions configures an Asker. Token, Approver and Dir are required.
type AskOptions struct {
	Token  string
	APIURL string
	// Approver is the Telegram user who is asked, in their private chat with
	// the bot, and the only one whose press counts.
	Approver int64
	// Dir holds the lock, the count of unapproved questions and the audit
	// file. Every process that asks the same person shares it.
	Dir string
	// Host is what this computer is called on the phone. Empty is its
	// hostname.
	Host string
	// Within is how long a question can be answered. 0 is five minutes, and
	// anything else is for a test.
	Within time.Duration
	// Log receives what could not be sent or written. Nil discards it.
	Log io.Writer
}

// Question is one call to ask about.
type Question struct {
	// Call is shown and, when it is approved, handed back to run. It has been
	// through CheckStrict.
	Call mcp.Call
	// Client is what the MCP client calls itself. It is shown as a claim.
	Client string
	// RunsOn is the server the call goes to, and empty for this one.
	RunsOn string
	// RanAt is when the same call last ran, if that was a moment ago.
	RanAt time.Time
	// Demo says that nothing real will change.
	Demo bool
	// Opened is called when the question is on the phone, with the time until
	// which it can be answered. Nil is not called.
	Opened func(until time.Time)
}

// AskStatus is why a call was not approved.
type AskStatus string

const (
	AskDeclined AskStatus = "declined"
	AskExpired  AskStatus = "expired"
	// AskWithdrawn is that the caller's context ended first.
	AskWithdrawn AskStatus = "withdrawn"
	// AskBusy is that another question is open, or that there were too many
	// without an Approve. Nobody was asked.
	AskBusy AskStatus = "busy"
	// AskUnavailable is that the person could not be asked or their answer
	// could not be read or recorded.
	AskUnavailable AskStatus = "unavailable"
	// AskRefused is a call that cannot be shown as what it is.
	AskRefused AskStatus = "refused"
)

// Unapproved is why a call must not run. It never holds the bot token.
type Unapproved struct {
	Status AskStatus
	// Reason completes "Not run: ..." where Status does not say it all.
	Reason string
	// Until is when questions are asked again, on a busy that is a pause.
	Until time.Time
}

func (u *Unapproved) Error() string {
	if u.Reason == "" {
		return "not run: " + string(u.Status)
	}
	return "not run: " + u.Reason
}

// Asker asks one person. It is safe for concurrent use.
type Asker struct {
	api      *client
	approver int64
	secret   string // the part of the token that hide looks for
	dir      string
	host     string
	within   time.Duration
	log      io.Writer
	waiting  atomic.Int32

	// now is the wall clock. mono is one that does not jump when the wall
	// clock is set, and stands still while the computer sleeps.
	now  func() time.Time
	mono func() time.Duration

	poll     time.Duration
	retry    time.Duration
	turnPoll time.Duration
	// syncAudit is appendfile's Sync, for a test.
	syncAudit func(*os.File) error
}

// NewAsker checks the options. It does not touch the files or Telegram: what
// is wrong with those is said to each call that needs them.
func NewAsker(opts AskOptions) (*Asker, error) {
	if opts.Token == "" {
		return nil, errors.New("asking for approval needs " + askTokenKey)
	}
	_, secret, ok := config.SplitBotToken(opts.Token)
	if !ok {
		return nil, errors.New(askTokenKey + " is not a bot token: that is a number, a colon, and letters, digits, _ or -")
	}
	if opts.Approver <= 0 {
		return nil, errors.New("mcp.approval.approver must be one Telegram user ID")
	}
	if opts.Dir == "" {
		return nil, errors.New("asking for approval needs a directory for its records")
	}
	if opts.Log == nil {
		opts.Log = io.Discard
	}
	if opts.Host == "" {
		opts.Host, _ = os.Hostname()
	}
	if opts.Within <= 0 {
		opts.Within = answerWithin
	}
	began := time.Now()
	a := &Asker{
		approver: opts.Approver,
		secret:   secret,
		dir:      opts.Dir,
		host:     opts.Host,
		within:   opts.Within,
		log:      opts.Log,
		now:      time.Now,
		mono:     func() time.Duration { return time.Since(began) },
		poll:     10 * time.Second,
		retry:    time.Second,
		turnPoll: 200 * time.Millisecond,
	}
	a.api = newClient(opts.APIURL, opts.Token, a.poll)
	a.api.tokenKey = askTokenKey
	return a, nil
}

// mark is a moment on both clocks.
type mark struct {
	wall time.Time
	mono time.Duration
}

func (a *Asker) mark() mark {
	return mark{a.now().Round(0), a.mono()} // Round drops Go's own monotonic reading
}

// since is the time since m by whichever clock says it is longer: the wall
// clock when the computer slept, the other when the wall clock was set back.
func (a *Asker) since(m mark) time.Duration {
	n := a.mark()
	return max(n.wall.Sub(m.wall), n.mono-m.mono)
}

// clock is t as this computer's clock shows it, with its zone: the phone it is
// read on can be in another one.
func (a *Asker) clock(t time.Time) string {
	return t.In(a.now().Location()).Format("15:04 MST")
}

// hide takes the token out of text about to leave this process. The client's
// errors have been through redact, which misses a token whose colon came back
// from a server as %3A.
func (a *Asker) hide(s string) string {
	return strings.ReplaceAll(s, a.secret, "[bot token]")
}

func (a *Asker) logf(format string, args ...any) {
	_, _ = fmt.Fprintf(a.log, "approval: %s\n", a.hide(fmt.Sprintf(format, args...)))
}

func (a *Asker) unapproved(status AskStatus, reason string) *Unapproved {
	return &Unapproved{Status: status, Reason: a.hide(reason)}
}

func (a *Asker) unavailable(err error) *Unapproved {
	return a.unapproved(AskUnavailable, err.Error())
}

// Ask asks about one call and returns when it is answered, when nobody
// answered in time, or when ctx ends. The error is always an *Unapproved, and
// without an error the call was approved.
func (a *Asker) Ask(ctx context.Context, q Question) (*Approval, error) {
	called := a.mark()
	call, refused := a.frozen(q.Call)
	if refused != nil {
		return nil, refused
	}
	q.Call = call
	release, busy := a.takeTurn(ctx, called)
	if busy != nil {
		return nil, busy
	}
	defer release()
	return a.ask(ctx, q)
}

// frozen is a call of its own with the arguments read back from the ones that
// are shown, so nothing the caller still holds can change what runs.
func (a *Asker) frozen(call mcp.Call) (mcp.Call, *Unapproved) {
	shown, why := shownWhole(call.Tool, "", call.Args)
	if why != nil {
		reason := strings.TrimSuffix(why.said, ".")
		if why.arg != "" {
			reason = fmt.Sprintf("argument %q: %s", why.arg, reason)
		}
		return mcp.Call{}, a.unapproved(AskRefused, reason)
	}
	given := len(call.Args)
	call.Args = map[string]any{}
	if given > 0 {
		if err := json.Unmarshal(shown, &call.Args); err != nil {
			return mcp.Call{}, a.unapproved(AskRefused, "the arguments cannot be shown")
		}
	}
	return call, nil
}

// takeTurn takes the lock that makes this the only open question of this user,
// whichever process asks. The system lets go of it when a process dies.
func (a *Asker) takeTurn(ctx context.Context, called mark) (func(), *Unapproved) {
	if err := os.MkdirAll(a.dir, 0o700); err != nil {
		return nil, a.unavailable(err)
	}
	f, _, err := appendfile.Open(filepath.Join(a.dir, askLockFile), "approval lock")
	if err != nil {
		return nil, a.unavailable(err)
	}
	inLine := false
	defer func() {
		if inLine {
			a.waiting.Add(-1)
		}
	}()
	for {
		err := filelock.Try(f)
		if err == nil {
			return func() {
				filelock.Unlock(f)
				_ = f.Close()
			}, nil
		}
		var no *Unapproved
		switch {
		case !filelock.Held(err):
			no = a.unavailable(fmt.Errorf("%s cannot be locked: %w", f.Name(), err))
		case !inLine && a.waiting.Add(1) > maxWaiting:
			a.waiting.Add(-1)
			no = a.unapproved(AskBusy, "another question is on the owner's phone, and more calls are waiting for it")
		default:
			inLine = true
			if a.since(called) >= turnWithin {
				no = a.unapproved(AskBusy, "another question is on the owner's phone")
			} else if !sleep(ctx, a.turnPoll) {
				no = a.unapproved(AskWithdrawn, "")
			}
		}
		if no != nil {
			_ = f.Close()
			return nil, no
		}
	}
}

// askState is what every process that asks shares, under the lock.
type askState struct {
	// Unapproved counts the questions since the last Approve. It is written
	// before a question is sent, so one whose process was killed counts.
	Unapproved int `json:"unapproved"`
	// PausedUntil is set with the last question before a pause.
	PausedUntil time.Time `json:"paused_until,omitzero"`
}

func (a *Asker) readState() (askState, error) {
	path := filepath.Join(a.dir, askStateFile)
	data, err := readState(path, "a count of questions")
	if errors.Is(err, fs.ErrNotExist) {
		return askState{}, nil
	}
	if err != nil {
		return askState{}, err
	}
	var st askState
	if err := json.Unmarshal(data, &st); err != nil || st.Unapproved < 0 {
		return askState{}, fmt.Errorf("%s is not a count of questions; remove it", path)
	}
	return st, nil
}

func (a *Asker) saveState(st askState) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeState(filepath.Join(a.dir, askStateFile), ".state-*.json", data)
}

// putBack replaces a count that was written before its question turned out not
// to be one more without an Approve. On a full disk there is no room for a new
// file, and the lower count fits where the higher one is.
func (a *Asker) putBack(from, to askState) error {
	err := a.saveState(to)
	if err == nil {
		return nil
	}
	old, oerr := json.Marshal(from)
	data, derr := json.Marshal(to)
	if oerr != nil || derr != nil || overwriteState(filepath.Join(a.dir, askStateFile), old, data) != nil {
		return err
	}
	return nil
}

// next is the state to write before asking one more question, or when the
// pause that forbids it ends.
func (a *Asker) next(st askState) (askState, time.Time, error) {
	now := a.now()
	if st.Unapproved >= maxUnapproved {
		if st.PausedUntil.Sub(now) > a.within+pauseFor {
			// Longer than any pause: the clock was ahead when it was written.
			// It would otherwise last until the clock is there again.
			st.PausedUntil = now.Add(pauseFor)
			if err := a.saveState(st); err != nil {
				return st, time.Time{}, err
			}
		}
		if now.Before(st.PausedUntil) {
			return st, st.PausedUntil, nil
		}
		st = askState{}
	}
	st.Unapproved++
	if st.Unapproved >= maxUnapproved {
		// For a process that is killed before the question ends. An end that
		// is seen puts its own time here.
		st.PausedUntil = now.Add(a.within + pauseFor).Round(0)
	}
	return st, time.Time{}, nil
}

// question is one open question.
type question struct {
	*Asker
	call mcp.Call
	text htmlText
	// deadline follows text for as long as the question can be answered.
	deadline htmlText
	entry    Entry
	audit    *audit
	state    askState

	// nonce is in the buttons and nowhere else: not in an answer, an error or
	// a file.
	nonce string
	asked mark
	// messageID is 0 while it is not known that the message was sent.
	messageID int64
	offset    int64
	// stage is 2 between the two presses a destructive call takes, and
	// confirmShown whether the second button is known to be on the phone.
	stage        int
	confirmShown bool
}

func (a *Asker) ask(ctx context.Context, q Question) (*Approval, error) {
	before, err := a.readState()
	if err != nil {
		return nil, a.unavailable(err)
	}
	after, until, err := a.next(before)
	if err != nil {
		return nil, a.unavailable(err)
	}
	if !until.IsZero() {
		no := a.unapproved(AskBusy, fmt.Sprintf("%d questions in a row are counted as not approved, so nothing is asked until %s",
			maxUnapproved, a.clock(until)))
		no.Until = until
		return nil, no
	}
	log, err := openAudit(filepath.Join(a.dir, askAuditFile), a.now, func(s string) { a.logf("warning: %s", s) })
	if err != nil {
		return nil, a.unavailable(err)
	}
	log.file.Sync = a.syncAudit
	nonce, err := newApprovalID()
	if err != nil {
		return nil, a.unavailable(err)
	}
	offset, err := a.skipOld(ctx)
	if ctx.Err() != nil {
		return nil, a.unapproved(AskWithdrawn, "")
	}
	if err != nil {
		return nil, a.unavailable(err)
	}

	p := &question{Asker: a, call: q.Call, audit: log, state: after, nonce: nonce, offset: offset, stage: 1, asked: a.mark()}
	by := p.asked.wall.Add(p.within)
	p.text = a.questionText(q)
	p.deadline = "\n\n⏳ " + italic("Answer within "+humanDuration(a.within)+", by "+a.clock(by)+".")
	p.entry = Entry{UserID: a.approver, Tool: q.Call.Tool, Args: argsJSON(q.Call.Args), Risk: string(q.Call.Risk), Client: q.Client}
	if err := a.saveState(after); err != nil {
		return nil, a.unavailable(err)
	}
	if err := p.record(DecisionProposed, ""); err != nil {
		p.takeBack(before)
		return nil, a.unavailable(err)
	}

	// Not on ctx: cut off half way, nobody would know whether it was sent.
	send, cancel := context.WithTimeout(context.WithoutCancel(ctx), callWithin)
	defer cancel()
	id, err := a.api.sendMessage(send, a.approver, p.text+p.deadline, stageOneKeyboard(nonce))
	if err == nil && id > 0 {
		p.messageID = id
		if q.Opened != nil {
			q.Opened(by)
		}
		return p.wait(ctx)
	}
	if err == nil {
		err = errors.New("telegram sendMessage: the answer names no message")
	}
	var api *apiError
	if errors.As(err, &api) && api.refusal() {
		// Telegram did not take it, so nobody's phone rang.
		p.takeBack(before)
		if api.Code == http.StatusForbidden || strings.Contains(api.Description, "chat not found") {
			err = fmt.Errorf("%w; the owner has to open the approval bot and press Start, or mcp.approval.approver is not their user ID", err)
		}
		if werr := p.record(DecisionRefused, err.Error()); werr != nil {
			a.logf("%v", werr)
		}
		return nil, a.unavailable(err)
	}
	// It may be on the phone all the same. Without the message's ID a press on
	// it cannot be checked, so none will count. The question does, and a second
	// message says that the buttons are dead.
	return nil, p.end(ctx, AskUnavailable,
		fmt.Sprintf("it is not known whether the question reached the owner, and an answer to it does not count (%v)", err), "")
}

// refusal is whether Telegram said no, rather than failing at it.
func (e *apiError) refusal() bool { return e.Code >= 400 && e.Code < 500 }

// takeBack puts the count back for a question that nobody was shown.
func (p *question) takeBack(before askState) {
	if err := p.putBack(p.state, before); err != nil {
		p.logf("a question that was not sent still counts as not approved: %v", err)
	}
}

func (p *question) record(d Decision, why string) error {
	e := p.entry
	e.Decision, e.Error = d, p.hide(why)
	return p.audit.write(e)
}

// skipOld steps past everything pressed before now. It also finds a token
// Telegram does not know, or a webhook on the bot, before the phone rings.
func (a *Asker) skipOld(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	raws, err := a.api.getUpdates(ctx, -1, 0)
	if err != nil {
		return 0, a.explain(err)
	}
	next, _ := nextOffset(raws)
	return next, nil
}

// explain adds to Telegram's own words what to do about them.
func (a *Asker) explain(err error) error {
	var api *apiError
	if errors.As(err, &api) && api.Code == http.StatusConflict {
		return fmt.Errorf("%w; %s has to be a bot that nothing else uses", err, askTokenKey)
	}
	return err
}

// questionText is what the person approves. The call was checked to be shown
// whole; everything else somebody else chose is cut, escaped and on a line of
// its own.
func (a *Asker) questionText(q Question) htmlText {
	var h htmlBuilder
	h.line("🤖 ", bold("An agent asks to run "+q.Call.Tool))
	h.line()
	h.line(codeLines(showArgs(q.Call.Args)))
	if c, ok := capability.For(q.Call.Tool); ok {
		what, _, _ := strings.Cut(c.Tool.Description, ". ")
		h.line(esc(strings.TrimSuffix(what, ".") + "."))
	}
	h.line()
	where := oneLine(a.host, 60)
	if where == "" {
		where = "this computer"
	}
	if q.RunsOn != "" {
		where = oneLine(q.RunsOn, 120) + ", asked from " + where
	}
	h.line("🖥 ", bold("Runs on:"), esc(" "+where))
	mark := htmlText("🔴 ")
	if q.Call.Risk == capability.RiskWrite {
		mark = "🟡 "
	}
	h.line(mark, bold("Risk:"), esc(" "+string(q.Call.Risk)))
	if name := oneLine(q.Client, 80); name != "" {
		h.line("👤 ", bold("Asked by:"), " ", code(`"`+strings.ReplaceAll(name, `"`, `\"`)+`"`), esc(" (not verified)"))
	} else {
		h.line("👤 ", bold("Asked by:"), esc(" a program that did not say its name"))
	}
	if !q.RanAt.IsZero() {
		h.line("🔁 ", esc("The same call ran at "+a.clock(q.RanAt)+"."))
	}
	if q.Demo {
		h.line("🧪 ", esc("Demo: nothing real will change."))
	}
	return h.String()
}

// oneLine is text somebody else chose as one short line that reads as it is.
func oneLine(s string, max int) string {
	return readable(clip(strings.Join(strings.Fields(s), " "), max))
}

// left is how long the question can still be answered.
func (p *question) left() time.Duration { return p.within - p.since(p.asked) }

// nap waits before asking Telegram again, and not past the end of the
// question. It wakes often enough to see that the computer slept.
func (p *question) nap(ctx context.Context, d time.Duration) {
	for d > 0 && p.left() > 0 {
		step := min(d, 500*time.Millisecond)
		if !sleep(ctx, step) {
			return
		}
		d -= step
	}
}

// wait reads presses until the question ends.
func (p *question) wait(ctx context.Context) (*Approval, error) {
	backoff, clashes := p.retry, 0
	var failing error // the last poll, if it failed
	var clashed error // any poll that lost to another reader
	for {
		if ctx.Err() != nil {
			return nil, p.end(ctx, AskWithdrawn, "", "")
		}
		left := p.left()
		if left <= 0 {
			if failing != nil {
				// They may have answered. Nobody can say that they did not.
				return nil, p.end(ctx, AskUnavailable, fmt.Sprintf("the owner's answer could not be read (%v)", failing), "")
			}
			if clashed != nil {
				// The other reader got the presses of some polls, and this one
				// was not told which.
				return nil, p.end(ctx, AskUnavailable, fmt.Sprintf("something else may have taken the owner's answer (%v)", clashed), "")
			}
			return nil, p.end(ctx, AskExpired, "", "")
		}

		began := p.mono()
		hold := min(left, p.poll)
		poll, cancel := context.WithTimeout(ctx, hold+pollGrace)
		raws, err := p.api.getUpdates(poll, p.offset, hold)
		cancel()
		read := p.mark()
		if err != nil {
			if ctx.Err() != nil {
				continue
			}
			failing = p.explain(err)
			delay := backoff
			var api *apiError
			if errors.As(err, &api) {
				switch api.Code {
				case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
					return nil, p.end(ctx, AskUnavailable, failing.Error(), "")
				case http.StatusConflict:
					// One can be another reader that has gone. Two is that it
					// is there.
					clashed = failing
					if clashes++; clashes == 2 {
						return nil, p.end(ctx, AskUnavailable, failing.Error(), "")
					}
				}
				delay = max(delay, api.RetryAfter)
			}
			p.nap(ctx, delay)
			backoff = min(backoff*2, 8*p.retry)
			continue
		}
		backoff, clashes, failing = p.retry, 0, nil

		for _, u := range p.declineFirst(raws) {
			if ok, err := p.press(ctx, u.CallbackQuery, u.UpdateID, read); ok != nil || err != nil {
				return ok, err
			}
		}
		next, ok := nextOffset(raws)
		moved := ok && next != p.offset
		if ok {
			p.offset = next
		}
		// The same updates again, or a server that does not hold a poll: do
		// not ask again at once, for five minutes.
		if !moved && p.mono()-began < time.Second {
			p.nap(ctx, p.retry)
		}
	}
}

// declineFirst is the presses among raws, with a Decline of this question
// before the rest. Presses pile up while Telegram cannot be reached, and a
// person who pressed Approve and then Decline meant the second.
func (p *question) declineFirst(raws []json.RawMessage) []tgUpdate {
	var declines, others []tgUpdate
	for _, raw := range raws {
		var u tgUpdate
		if json.Unmarshal(raw, &u) != nil || u.CallbackQuery == nil {
			continue
		}
		if p.byApprover(u.CallbackQuery) && p.onThis(u.CallbackQuery) == actionDecline {
			declines = append(declines, u)
		} else {
			others = append(others, u)
		}
	}
	return append(declines, others...)
}

// byApprover is whether the approver pressed it, in their own chat.
func (p *question) byApprover(q *tgCallbackQuery) bool {
	m := q.Message
	return q.From.ID == p.approver && m != nil && m.Chat.Type == chatPrivate && m.Chat.ID == p.approver
}

// onThis is which button of this question it was, and empty for a button of
// another one.
func (p *question) onThis(q *tgCallbackQuery) string {
	action, nonce, _ := strings.Cut(q.Data, ":")
	if q.Message.MessageID != p.messageID || nonce != p.nonce {
		return ""
	}
	return action
}

// press is one press of a button, read from Telegram at read. It returns an
// Approval, or an error when the question ended another way, or neither while
// it is still open.
func (p *question) press(ctx context.Context, q *tgCallbackQuery, update int64, read mark) (*Approval, error) {
	// Telegram says who pressed. Nobody else is answered, or told anything.
	if !p.byApprover(q) {
		return nil, nil
	}
	action := p.onThis(q)
	if action == "" {
		p.answerPress(ctx, q.ID, "This question is over. Its buttons do nothing.")
		return nil, nil
	}
	if ctx.Err() != nil {
		return nil, p.end(ctx, AskWithdrawn, "", q.ID)
	}
	if p.left() <= 0 {
		return nil, p.end(ctx, AskExpired, "", q.ID)
	}
	twice := p.call.Risk != capability.RiskWrite
	switch {
	case action == actionDecline:
		return nil, p.end(ctx, AskDeclined, "", q.ID)
	case action == actionApprove && !twice, action == actionConfirm && p.stage == 2:
		return p.approve(ctx, q.ID, update, read)
	case action == actionApprove:
		// The stage moves whether or not the edit is known to have worked: if
		// Confirm is on the phone after all, it has to count, and Approve
		// never does.
		p.stage = 2
		if !p.confirmShown {
			show, cancel := context.WithTimeout(ctx, callWithin)
			err := p.edit(show, p.messageID, p.text+"\n\n⚠️ "+bold("Approved once.")+esc(" This is destructive: press Confirm to run it.")+p.deadline,
				stageTwoKeyboard(p.nonce))
			cancel()
			if p.confirmShown = err == nil; !p.confirmShown {
				p.answerPress(ctx, q.ID, "Could not show the confirmation. Press Approve again.")
				return nil, nil
			}
		}
		p.answerPress(ctx, q.ID, "Press Confirm to run it, or Decline.")
	default:
		p.answerPress(ctx, q.ID, "Approve it first.")
	}
	return nil, nil
}

// approve records the final press and hands the call over. The record is on
// disk first: without it the call does not run.
func (p *question) approve(ctx context.Context, press string, update int64, read mark) (*Approval, error) {
	e := p.entry
	e.Decision, e.UpdateID = DecisionApproved, update
	if err := p.audit.writeSynced(e); err != nil {
		return nil, p.end(ctx, AskUnavailable, fmt.Sprintf("the owner's approval could not be recorded (%v)", err), press)
	}
	if err := p.putBack(p.state, askState{}); err != nil {
		p.logf("an approved question still counts as not approved: %v", err)
	}
	ap := &Approval{asker: p.Asker, call: p.call, messageID: p.messageID, pressed: read,
		text: p.text + "\n\n✅ " + bold("Approved "+p.clock(read.wall)+".") + " ", shown: make(chan struct{})}
	go func() {
		defer close(ap.shown)
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleWithin)
		defer cancel()
		ap.asker.answerPress(ctx, press, "Approved.")
		_ = ap.asker.edit(ctx, ap.messageID, ap.text+esc("Running now. If this line does not change, check homebutler actions."), nil)
	}()
	return ap, nil
}

// end ends the question without an approval: on record, in the count, and on
// the phone, where the buttons go away. press is the press that ended it, if
// one did.
func (p *question) end(ctx context.Context, status AskStatus, reason, press string) error {
	no := p.unapproved(status, reason)
	decision, mark, said := DecisionRefused, htmlText("⚠️ "), "Nothing was run: "+no.Reason+"."
	switch {
	case p.messageID == 0:
		said = "An agent asked to run " + p.call.Tool + ". If the question is above, its buttons do nothing. Nothing was run."
	case status == AskDeclined:
		decision, mark, said = DecisionDeclined, "❌ ", "Declined "+p.clock(p.now())+". Nothing was run."
	case status == AskExpired:
		decision, mark, said = DecisionExpired, "⌛ ", "Expired. Nothing was run."
	case status == AskWithdrawn:
		decision, mark, said = DecisionWithdrawn, "🔌 ", "The program that asked has stopped. Nothing was run."
	}
	if err := p.record(decision, no.Reason); err != nil {
		p.logf("%v", err)
	}
	if p.state.Unapproved >= maxUnapproved {
		ended := p.state
		ended.PausedUntil = p.now().Add(pauseFor).Round(0)
		if err := p.saveState(ended); err != nil {
			p.logf("%v", err) // the time written before it was sent holds
		} else {
			p.state = ended
		}
		said += fmt.Sprintf(" That was %d in a row without an Approve, so nothing more is asked until %s.",
			maxUnapproved, p.clock(p.state.PausedUntil))
	}

	within := callWithin
	if ctx.Err() != nil {
		within = stopBudget // the process is stopping
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), within)
	defer cancel()
	if p.messageID == 0 {
		if _, err := p.api.sendMessage(ctx, p.approver, mark+esc(said), nil); err != nil {
			p.logf("%v", err)
		}
		return no
	}
	_ = p.edit(ctx, p.messageID, p.text+"\n\n"+mark+esc(said), nil)
	if press != "" {
		p.answerPress(ctx, press, "Nothing was run.")
	}
	return no
}

func (a *Asker) answerPress(ctx context.Context, id, text string) {
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	if err := a.api.answerCallbackQuery(ctx, id, text); err != nil {
		a.logf("%v", err)
	}
}

// edit changes the message, trying again while ctx allows it.
func (a *Asker) edit(ctx context.Context, messageID int64, text htmlText, kb *tgKeyboard) error {
	for try := 1; ; try++ {
		once, cancel := context.WithTimeout(ctx, callWithin)
		err := a.api.editMessageText(once, a.approver, messageID, text, kb)
		cancel()
		var api *apiError
		isAPI := errors.As(err, &api)
		if err == nil || isAPI && strings.Contains(api.Description, "message is not modified") {
			return nil // an earlier try did it, and its answer was lost
		}
		wait := a.retry
		if isAPI {
			wait = max(wait, api.RetryAfter)
		}
		end, _ := ctx.Deadline()
		if try == 3 || isAPI && api.refusal() && api.RetryAfter == 0 || time.Until(end) < wait || !sleep(ctx, wait) {
			a.logf("%v", err)
			return err
		}
	}
}

// Approval is one approved call. It is good for one start, soon. Whoever holds
// it calls Finished when they are done with it, whether or not it started, or
// the phone goes on saying that the call is running.
type Approval struct {
	asker     *Asker
	call      mcp.Call
	messageID int64
	text      htmlText
	pressed   mark
	use       atomic.Int32
	// shown is closed once the phone says that the call is running, or that
	// could not be shown.
	shown chan struct{}
}

// What became of an Approval. It leaves approvalUnused once.
const (
	approvalUnused int32 = iota
	approvalStarted
	approvalLate
	approvalDropped // finished without a start
)

// Start returns the call to run, exactly as it was shown. It does so once, and
// not when the press is too long ago: a computer that slept in between would
// otherwise run it hours later.
func (ap *Approval) Start() (mcp.Call, error) {
	use := approvalStarted
	if ap.asker.since(ap.pressed) >= startWithin {
		use = approvalLate
	}
	if !ap.use.CompareAndSwap(approvalUnused, use) {
		return mcp.Call{}, ap.asker.unapproved(AskUnavailable, "this approval was used already")
	}
	if use == approvalLate {
		return mcp.Call{}, ap.asker.unapproved(AskUnavailable,
			"the owner approved it, but it could not start within "+humanDuration(startWithin)+" of that")
	}
	return ap.call, nil
}

// Finished says on the phone how the call ended, in our words only: an error
// or a result can quote anything. status is the result's own, and empty when
// it has none worth telling. An approval that Start did not turn into a call is
// said not to have run, whatever the arguments, and cannot start after that.
// It waits for Telegram, for a while.
func (ap *Approval) Finished(status string, err error) {
	ap.use.CompareAndSwap(approvalUnused, approvalDropped)
	use := ap.use.Load()
	switch {
	case use == approvalLate:
		ap.say("⚠️ It could not start within " + humanDuration(startWithin) + ", so nothing was run.")
	case use != approvalStarted:
		ap.say("⚠️ It was not started, so nothing was run.")
	case err != nil:
		ap.say("⚠️ It failed. The agent was told why.")
	case plainName(status) && len(status) <= 40:
		ap.say("It ended: " + status + ".")
	default:
		ap.say("It ran.")
	}
}

func (ap *Approval) say(line string) {
	<-ap.shown // so that an older line does not arrive last
	ctx, cancel := context.WithTimeout(context.Background(), settleWithin)
	defer cancel()
	_ = ap.asker.edit(ctx, ap.messageID, ap.text+esc(line), nil)
}
