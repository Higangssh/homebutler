// Package chat answers homebutler's commands from Telegram and asks before it
// acts (#434).
//
// It long-polls the Bot API, so nothing new listens on the network. Tools run
// in-process through internal/mcp's Prepare and Execute, the same gate and
// the same execution tools/call uses, so the chat and an MCP client cannot
// disagree about what a tool does or whether a ceiling allows it.
//
// The safety model is here from the first version rather than added later:
// private chats only, an allow-list of Telegram user IDs, a risk ceiling,
// approvals bound to the exact call shown, and an audit log of every request
// that nothing above read runs without.
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/mcp"
)

// Tools is the part of *mcp.Server the chat calls. It is an interface so a
// test can count executions; in production it is always the MCP server.
type Tools interface {
	Prepare(name string, args map[string]any) (mcp.Call, error)
	Check(call mcp.Call) error
	Execute(call mcp.Call) (any, error)
}

// Options configures a Bot. Token, AllowedUsers, Tools and AuditPath are
// required; the rest have defaults.
type Options struct {
	Token        string
	APIURL       string
	AllowedUsers []int64
	// MaxRisk is the ceiling Tools was started with. The chat does not
	// enforce it itself — Prepare does — and only names it in a refusal.
	MaxRisk   capability.Risk
	Tools     Tools
	AuditPath string
	// Log receives operational lines: started, a poll that failed, a
	// message that could not be sent. Nil discards them.
	Log io.Writer

	Now         func() time.Time
	PollTimeout time.Duration
	ApprovalTTL time.Duration
	MinBackoff  time.Duration
	MaxBackoff  time.Duration
}

const (
	defaultPollTimeout = 30 * time.Second
	defaultApprovalTTL = 5 * time.Minute
	defaultMinBackoff  = time.Second
	defaultMaxBackoff  = time.Minute

	// maxMessageAge is how old a message can be and still be answered. A
	// command typed while homebutler was down arrives when it comes back,
	// and by then it is not a request anyone is waiting on.
	maxMessageAge = 2 * time.Minute
	// noteEvery is how often one stranger, one group or one unreadable
	// update is written to the audit log. Anyone can message a bot, and
	// without it the log is theirs to fill.
	noteEvery = time.Minute
	// stopBudget is how long stopping may spend telling Telegram and the
	// people with pending proposals.
	stopBudget = 3 * time.Second
	// seenIDs is how many recent update IDs are remembered, so an update
	// served again after the IDs restart is not handled twice.
	seenIDs = 1024
)

// Bot is one long-polling chat.
type Bot struct {
	api       *client
	allowed   []int64
	maxRisk   capability.Risk
	tools     Tools
	audit     *audit
	log       io.Writer
	now       func() time.Time
	started   time.Time
	poll      time.Duration
	ttl       time.Duration
	minWait   time.Duration
	maxWait   time.Duration
	approvals *approvals

	// username is the bot's own, from getMe. Until it is known no
	// /cmd@name is taken as addressed to this bot.
	username   string
	identified bool

	// offset is the next update_id to ask for. confirmed is the offset the
	// last getUpdates sent, which is what Telegram has been told it can
	// forget; anything between the two is handled but not yet confirmed.
	offset    int64
	confirmed int64

	mu     sync.Mutex
	noted  map[string]time.Time
	seen   map[int64]bool
	seenQ  []int64
	logged map[string]bool
}

// New checks the options and opens the audit log.
func New(opts Options) (*Bot, error) {
	if opts.Token == "" {
		return nil, errors.New("chat needs notify.telegram.bot_token")
	}
	if len(opts.AllowedUsers) == 0 {
		return nil, errors.New("chat.allowed_users is empty, so nobody could use the chat; list the Telegram user IDs that may")
	}
	if opts.Tools == nil {
		return nil, errors.New("chat has no tools to call")
	}
	if opts.AuditPath == "" {
		return nil, errors.New("chat needs an audit log path")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.PollTimeout <= 0 {
		opts.PollTimeout = defaultPollTimeout
	}
	if opts.ApprovalTTL <= 0 {
		opts.ApprovalTTL = defaultApprovalTTL
	}
	if opts.MinBackoff <= 0 {
		opts.MinBackoff = defaultMinBackoff
	}
	if opts.MaxBackoff < opts.MinBackoff {
		opts.MaxBackoff = max(defaultMaxBackoff, opts.MinBackoff)
	}
	if opts.MaxRisk == "" {
		opts.MaxRisk = capability.RiskRead
	}
	if opts.Log == nil {
		opts.Log = io.Discard
	}
	b := &Bot{
		api:       newClient(opts.APIURL, opts.Token, opts.PollTimeout),
		allowed:   slices.Clone(opts.AllowedUsers),
		maxRisk:   opts.MaxRisk,
		tools:     opts.Tools,
		log:       opts.Log,
		now:       opts.Now,
		started:   opts.Now(),
		poll:      opts.PollTimeout,
		ttl:       opts.ApprovalTTL,
		minWait:   opts.MinBackoff,
		maxWait:   opts.MaxBackoff,
		approvals: newApprovals(),
		noted:     map[string]time.Time{},
		seen:      map[int64]bool{},
		logged:    map[string]bool{},
	}
	a, err := openAudit(opts.AuditPath, opts.Now, func(s string) { b.logf("warning: %s", s) })
	if err != nil {
		return nil, err
	}
	b.audit = a
	return b, nil
}

func (b *Bot) logf(format string, args ...any) {
	_, _ = fmt.Fprintf(b.log, "chat: "+format+"\n", args...)
}

// logOnce logs a line the first time key is seen, for a failure that would
// otherwise repeat on every poll.
func (b *Bot) logOnce(key, format string, args ...any) {
	b.mu.Lock()
	done := b.logged[key]
	b.logged[key] = true
	b.mu.Unlock()
	if !done {
		b.logf(format, args...)
	}
}

// Run long-polls until ctx is cancelled, and returns nil then. A failed poll
// is logged and retried with a backoff that doubles to MaxBackoff, or waits
// as long as Telegram's retry_after asks; so does a poll that makes no
// progress. It never ends Run, because the chat inside watch start must not
// be what stops the monitors.
func (b *Bot) Run(ctx context.Context) error {
	b.logf("answering %d allowed user(s) in private chats on Telegram, max_risk %s, audit log %s",
		len(b.allowed), b.maxRisk, b.audit.path)
	defer b.stop()
	wait := b.minWait
	for {
		if ctx.Err() != nil {
			return nil
		}
		b.identify(ctx)

		sent := b.offset
		began := time.Now()
		raws, err := b.api.getUpdates(ctx, b.offset, b.poll)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			delay := wait
			var apiErr *apiError
			if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
				delay = apiErr.RetryAfter
			}
			b.logf("%v; trying again in %s", err, delay)
			if !sleep(ctx, delay) {
				return nil
			}
			wait = min(wait*2, b.maxWait)
			continue
		}
		b.confirmed = sent

		progressed := b.handleBatch(ctx, raws)
		b.safely("expiring proposals", func() { b.sweep(ctx) })
		if ctx.Err() != nil {
			return nil
		}

		// An empty answer after Telegram held the poll is the normal
		// quiet case. Anything else that did not move the offset — the
		// same updates served again, or an empty answer at once from a
		// server that is not holding polls — would otherwise be asked for
		// again immediately, for ever.
		if progressed || (len(raws) == 0 && time.Since(began) >= b.poll/2) {
			wait = b.minWait
			continue
		}
		if !sleep(ctx, wait) {
			return nil
		}
		wait = min(wait*2, b.maxWait)
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// identify asks for the bot's username once it can.
func (b *Bot) identify(ctx context.Context) {
	if b.identified {
		return
	}
	name, err := b.api.getMe(ctx)
	if err != nil {
		if ctx.Err() == nil {
			b.logOnce("getMe", "%v; until it answers, a command addressed to any @bot is ignored", err)
		}
		return
	}
	b.username, b.identified = name, true
}

// stop runs as Run returns: it tells Telegram what was handled, then ends
// every pending proposal, both on a short deadline of their own because the
// context Run was given is already cancelled.
func (b *Bot) stop() {
	b.confirm()
	b.expirePending()
}

// confirm tells Telegram the updates already handled can be forgotten.
// Without it they are delivered again to the next process that polls. The
// offset only ever covers updates that were handled, so nothing left
// unhandled by a cancel is confirmed away.
func (b *Bot) confirm() {
	if b.offset == b.confirmed {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), stopBudget)
	defer cancel()
	if _, err := b.api.getUpdates(ctx, b.offset, 0); err != nil {
		b.logf("could not confirm the last updates before stopping: %v", err)
		return
	}
	b.confirmed = b.offset
}

// handleBatch handles one getUpdates answer and reports whether the offset
// moved.
func (b *Bot) handleBatch(ctx context.Context, raws []json.RawMessage) bool {
	before := b.offset

	// Telegram may start update_id again from a new value after a long
	// quiet spell. A batch whose every ID is below the offset is that, not
	// a batch to ignore: ignoring it asks for the same updates for ever.
	reset, anyID := b.offset > 0, false
	for _, raw := range raws {
		if id, ok := rawUpdateID(raw); ok {
			anyID = true
			if id >= b.offset {
				reset = false
			}
		}
	}
	reset = reset && anyID
	if reset {
		b.logf("update IDs started again below %d; following the new sequence", b.offset)
	}

	for _, raw := range raws {
		if ctx.Err() != nil {
			// Stopping: what is left stays unconfirmed and is delivered to
			// the next process.
			break
		}
		id, ok := rawUpdateID(raw)
		if !ok {
			b.note("skipped:no-id", Entry{Decision: DecisionSkipped, Error: "an update with no readable update_id"})
			continue
		}
		if !reset && id < b.offset {
			continue
		}
		if reset {
			b.offset = id + 1
		} else {
			b.offset = max(b.offset, id+1)
		}
		if b.remember(id) {
			continue // handled already, before the IDs started again
		}
		var u tgUpdate
		if err := json.Unmarshal(raw, &u); err != nil {
			b.note("skipped:"+strconv.FormatInt(id, 10), Entry{UpdateID: id, Decision: DecisionSkipped,
				Error: "could not read the update: " + err.Error()})
			continue
		}
		b.handleSafely(ctx, u)
	}
	return b.offset != before
}

// remember records an update ID as handled and reports whether it already
// was.
func (b *Bot) remember(id int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.seen[id] {
		return true
	}
	b.seen[id] = true
	b.seenQ = append(b.seenQ, id)
	if len(b.seenQ) > seenIDs {
		delete(b.seen, b.seenQ[0])
		b.seenQ = b.seenQ[1:]
	}
	return false
}

// safely runs fn and turns a panic into a log line.
func (b *Bot) safely(what string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			b.logf("panic while %s: %v", what, r)
		}
	}()
	fn()
}

// handleSafely handles one update and contains a panic to it. The offset is
// already past the update, so a panic cannot turn into the same update
// crashing every process that polls.
func (b *Bot) handleSafely(ctx context.Context, u tgUpdate) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		b.logf("panic handling update %d: %v", u.UpdateID, r)
		user, chatID, private := sender(u)
		_ = b.record(Entry{UserID: user, ChatID: chatID, UpdateID: u.UpdateID, Decision: DecisionError,
			Error: fmt.Sprintf("panic: %v", r)})
		if private && b.isAllowed(user) {
			b.reply(ctx, chatID, "Something went wrong handling that, and nothing more will be done with it.")
		}
	}()
	b.handle(ctx, u)
}

func sender(u tgUpdate) (user, chatID int64, private bool) {
	switch {
	case u.Message != nil:
		if u.Message.From != nil {
			user = u.Message.From.ID
		}
		return user, u.Message.Chat.ID, u.Message.Chat.Type == chatPrivate
	case u.CallbackQuery != nil:
		if m := u.CallbackQuery.Message; m != nil {
			return u.CallbackQuery.From.ID, m.Chat.ID, m.Chat.Type == chatPrivate
		}
		return u.CallbackQuery.From.ID, 0, false
	}
	return 0, 0, false
}

func (b *Bot) isAllowed(id int64) bool {
	return slices.Contains(b.allowed, id)
}

func (b *Bot) handle(ctx context.Context, u tgUpdate) {
	switch {
	case u.Message != nil:
		b.handleMessage(ctx, u.Message)
	case u.CallbackQuery != nil:
		b.handleCallback(ctx, u.CallbackQuery)
	}
}

// record writes one audit entry. Its error is what fails closed: callers
// above read do not run when it is not nil.
func (b *Bot) record(e Entry) error {
	if err := b.audit.write(e); err != nil {
		b.logf("could not write the audit log: %v", err)
		return err
	}
	return nil
}

// note records an entry at most once a minute per key: per stranger, per
// group, per unreadable update. The first one says it happened; the rest
// would only say it again.
func (b *Bot) note(key string, e Entry) {
	now := b.now()
	b.mu.Lock()
	last, ok := b.noted[key]
	if ok && now.Sub(last) < noteEvery {
		b.mu.Unlock()
		return
	}
	b.noted[key] = now
	if len(b.noted) > 4096 {
		for k, t := range b.noted {
			if now.Sub(t) >= noteEvery {
				delete(b.noted, k)
			}
		}
	}
	b.mu.Unlock()
	_ = b.record(e)
}

func (b *Bot) reply(ctx context.Context, chatID int64, text string) {
	if _, err := b.api.sendMessage(ctx, chatID, fitMessage(text), nil); err != nil {
		b.logf("could not answer: %v", err)
	}
}

const helpText = `homebutler answers these:

/status — CPU, memory, disks and uptime
/report — what needs attention and what changed. It never saves a snapshot
/changes — only what changed since the last saved report
/doctor — certificates, updates, backups and the rest of doctor's checks
/restart <container> [server] — propose a restart, for you to approve
/stop <container> [server] — propose a stop. Destructive, so it asks twice
/help — this list`

func (b *Bot) handleMessage(ctx context.Context, m *tgMessage) {
	chatID := m.Chat.ID
	if m.From == nil || m.Chat.Type != chatPrivate {
		// Groups, supergroups and channels: nothing is run and nothing is
		// said, and what was said there is not written down. Members who
		// are not on the list would see every answer and every proposal.
		b.note("chat:"+strconv.FormatInt(chatID, 10), Entry{ChatID: chatID, Decision: DecisionIgnored,
			Error: "not a private chat"})
		return
	}
	user := m.From.ID
	if !b.isAllowed(user) {
		// No answer at all: a reply would confirm to a stranger that the
		// bot is alive and whose it is. Their text is not kept either.
		b.note("user:"+strconv.FormatInt(user, 10), Entry{UserID: user, ChatID: chatID, Decision: DecisionRefused,
			Error: "not in chat.allowed_users"})
		return
	}
	text := strings.TrimSpace(m.Text)
	if text == "" {
		_ = b.record(Entry{UserID: user, ChatID: chatID, Decision: DecisionIgnored, Error: "no text"})
		return
	}
	sent := time.Unix(m.Date, 0)
	if sent.Before(b.started.Truncate(time.Second)) || b.now().Sub(sent) > maxMessageAge {
		_ = b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionIgnored,
			Error: "sent at " + sent.UTC().Format(time.RFC3339) + ", before this chat could answer it"})
		return
	}

	// Before the text is split: strings.Fields treats U+2028 as a space,
	// so a line separator would otherwise vanish into an argument boundary.
	if !displaySafe(text) {
		b.reply(ctx, chatID, "Refused: the message contains control or formatting characters, which would make what is shown differ from what runs. Nothing was run.")
		_ = b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionRefused,
			Error: "control or formatting characters"})
		return
	}

	fields := strings.Fields(text)
	if !strings.HasPrefix(fields[0], "/") {
		b.reply(ctx, chatID, "For now I answer commands only. /help lists them.")
		_ = b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionRefused, Error: "not a command"})
		return
	}
	cmd, to, addressed := strings.Cut(strings.ToLower(fields[0]), "@")
	if addressed && (b.username == "" || !strings.EqualFold(to, b.username)) {
		_ = b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionIgnored,
			Error: "addressed to another bot"})
		return
	}
	rest := fields[1:]

	switch cmd {
	case "/start", "/help":
		b.reply(ctx, chatID, helpText+fmt.Sprintf("\n\nchat.max_risk is %s: anything classed above it is refused.", b.maxRisk))
		_ = b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionAllowed})
	case "/status":
		b.request(ctx, m, text, "system_status", nil, renderStatus)
	case "/report":
		// no_save, whatever the ceiling: a phone asking how the server is
		// doing should not move the baseline the nightly report compares
		// against. Prepare counts report with no_save as the read it is.
		b.request(ctx, m, text, "report", map[string]any{"no_save": true}, renderReport)
	case "/changes":
		b.request(ctx, m, text, "report", map[string]any{"no_save": true}, renderChanges)
	case "/doctor":
		b.request(ctx, m, text, "doctor", nil, renderDoctor)
	case "/restart", "/stop":
		if len(rest) == 0 || len(rest) > 2 {
			b.reply(ctx, chatID, fmt.Sprintf("Usage: %s <container> [server]", cmd))
			_ = b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionRefused, Error: "usage"})
			return
		}
		tool := map[string]string{"/restart": "docker_restart", "/stop": "docker_stop"}[cmd]
		args := map[string]any{"name": rest[0]}
		if len(rest) == 2 {
			args["server"] = rest[1]
		}
		b.request(ctx, m, text, tool, args, nil)
	default:
		b.reply(ctx, chatID, "I don't know that one. /help lists what I answer.")
		_ = b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionRefused, Error: "unknown command"})
	}
}

// What a proposal shows is what runs, so it has to be shown whole: the
// command and the arguments are refused rather than cut when they would not
// fit, and refused when they carry characters that change how the rest of
// the line reads.
const (
	maxCommandRunes = 200
	maxArgsBytes    = 512
)

// displaySafe reports whether s shows as what it is. Control characters
// break lines where none was typed; format characters, which include the
// bidirectional overrides and isolates (U+202A–202E, U+2066–2069) and the
// zero-width ones, make text read in an order or as a name it is not.
func displaySafe(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return false
		}
	}
	return true
}

func argsSafe(v any) bool {
	switch t := v.(type) {
	case string:
		return displaySafe(t)
	case map[string]any:
		for k, x := range t {
			if !displaySafe(k) || !argsSafe(x) {
				return false
			}
		}
	case []any:
		for _, x := range t {
			if !argsSafe(x) {
				return false
			}
		}
	}
	return true
}

// request runs a read and proposes anything above one. Every path through it
// writes one audit entry, and nothing above read gets past a failed one.
func (b *Bot) request(ctx context.Context, m *tgMessage, command, tool string, args map[string]any, render func(any) string) {
	user, chatID := m.From.ID, m.Chat.ID
	entry := Entry{UserID: user, ChatID: chatID, Command: command, Tool: tool}
	if c, ok := capability.For(tool); ok {
		entry.Risk = string(c.Risk)
	}
	refuse := func(why, logged string) {
		b.reply(ctx, chatID, "Refused: "+why+" Nothing was run.")
		entry.Decision, entry.Error = DecisionRefused, logged
		_ = b.record(entry)
	}

	if !displaySafe(command) || !argsSafe(map[string]any(args)) {
		refuse("the request contains control or formatting characters, which would make the proposal read differently from what runs.",
			"control or formatting characters")
		return
	}
	entry.Args = argsJSON(args)
	if utf8.RuneCountInString(command) > maxCommandRunes || len(entry.Args) > maxArgsBytes {
		refuse("the request is longer than a proposal can show in full.", "too long to show")
		return
	}

	call, err := b.tools.Prepare(tool, args)
	if err != nil {
		var refusal *mcp.Refusal
		if errors.As(err, &refusal) {
			refuse(fmt.Sprintf("%s is classed %s, and chat.max_risk is %s.", tool, refusal.Risk, refusal.MaxRisk),
				fmt.Sprintf("above chat.max_risk %s", refusal.MaxRisk))
		} else {
			refuse(err.Error()+".", err.Error())
		}
		return
	}
	entry.Args = argsJSON(call.Args)
	entry.Risk = string(call.Risk)
	if err := b.tools.Check(call); err != nil {
		refuse(err.Error()+".", err.Error())
		return
	}

	if call.Risk != capability.RiskRead {
		b.propose(ctx, m, command, call, entry)
		return
	}

	entry.Decision = DecisionAllowed
	var out string
	result, err := b.tools.Execute(call)
	if err != nil {
		text := mcp.ErrorText(err)
		out = fmt.Sprintf("%s failed: %s", command, text)
		entry.Error = text
	} else {
		if render == nil {
			render = jsonText
		}
		out = render(result)
		entry.Result = firstLine(out)
	}
	// A read has already happened; it is answered, and the answer says the
	// record of it is missing.
	if err := b.record(entry); err != nil {
		out += "\n\nThis was not written to the audit log: " + err.Error()
	}
	b.reply(ctx, chatID, out)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
