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
	"maps"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/mcp"
)

// Tools is the part of *mcp.Server the chat calls. It is an interface so a
// test can count executions; in production it is always the MCP server.
type Tools interface {
	Prepare(name string, args map[string]any) (mcp.Call, error)
	Check(call mcp.Call) error
	Execute(call mcp.Call) (any, error)
	// ListTools is what the ceiling allows, as tools/list shows it. It is
	// the list a model is offered.
	ListTools() []capability.Definition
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

	// Model answers messages that are not commands. Nil answers commands
	// only.
	Model *ModelOptions
	// OllamaURL is where to look for a local Ollama to mention when no
	// model is configured. Empty does not look.
	OllamaURL string
	// MaxToolCalls, TurnTimeout and TurnTokens bound one message the model
	// answers. Zero takes the default.
	MaxToolCalls int
	TurnTimeout  time.Duration
	TurnTokens   int

	// AlertTTL is how long an alert's buttons answer. Zero is a day.
	AlertTTL time.Duration
	// AlertContextWithin and AlertWordWithin bound incident_context and
	// the model's wording for one alert. Zero takes the default.
	AlertContextWithin time.Duration
	AlertWordWithin    time.Duration
	// Digest sends a daily digest. Nil sends none.
	Digest *DigestOptions
	// Host is what this computer is called on the phone. Empty is not shown.
	Host string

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

	// noteEvery is how often one stranger, one group or one unreadable
	// update is written to the audit log. Anyone can message a bot, and
	// without it the log is theirs to fill.
	noteEvery = time.Minute
	// stopBudget is how long stopping may spend telling Telegram and the
	// people with pending proposals.
	stopBudget = 3 * time.Second
	// handledFor is how long a handled message or press is remembered, so
	// the same event served again is not handled twice.
	handledFor = 10 * time.Minute
	// drainRounds bounds the startup drain. Telegram keeps 24 hours of
	// updates and serves 100 at a time, so a backlog this long is a bot
	// being flooded; past it the chat starts from the newest update.
	drainRounds = 100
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
	poll      time.Duration
	ttl       time.Duration
	minWait   time.Duration
	maxWait   time.Duration
	approvals *approvals

	// model is the configured model and llm speaks to it; llm is nil when
	// there is none, and the chat answers commands only.
	model        ModelOptions
	llm          provider
	memory       *memory
	maxToolCalls int
	turnTimeout  time.Duration
	turnTokens   int

	ollamaURL   string
	ollamaOnce  sync.Once
	ollamaFound bool
	ollamaTold  map[int64]bool

	// username is the bot's own, from getMe. Until it is known no
	// /cmd@name is taken as addressed to this bot.
	username   string
	identified bool

	// offset is the next update_id to ask for. confirmed is the offset the
	// last getUpdates sent, which is what Telegram has been told it can
	// forget; anything between the two is handled but not yet confirmed.
	offset    int64
	confirmed int64
	// drained is set once the backlog waiting at startup has been skipped;
	// backlog counts what was skipped.
	drained bool
	backlog int

	// alive is set while Run runs, which is when an alert can be taken.
	alive         atomic.Bool
	alertMu       sync.Mutex
	alertQ        chan *alertJob
	alertTTL      time.Duration
	contextWithin time.Duration
	// abandoned counts incident_context calls given up on and still
	// running.
	abandoned  atomic.Int32
	wordWithin time.Duration
	alertsMu   sync.Mutex
	alerts     map[string]*alertMsg

	// digest is nil when no digest is configured.
	digest     *DigestOptions
	digestPath string

	host string

	mu      sync.Mutex
	noted   *window
	handled *window
	logged  map[string]bool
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
	if opts.MaxToolCalls <= 0 {
		opts.MaxToolCalls = defaultMaxToolCalls
	}
	if opts.TurnTimeout <= 0 {
		opts.TurnTimeout = defaultTurnTimeout
	}
	if opts.TurnTokens <= 0 {
		opts.TurnTokens = defaultTurnTokens
	}
	if opts.AlertTTL <= 0 {
		opts.AlertTTL = defaultAlertTTL
	}
	if opts.AlertContextWithin <= 0 {
		opts.AlertContextWithin = alertContextWithin
	}
	if opts.AlertWordWithin <= 0 {
		opts.AlertWordWithin = alertWordWithin
	}
	// Once each: everybody listed gets every alert.
	allowed := make([]int64, 0, len(opts.AllowedUsers))
	for _, id := range opts.AllowedUsers {
		if !slices.Contains(allowed, id) {
			allowed = append(allowed, id)
		}
	}
	b := &Bot{
		api:       newClient(opts.APIURL, opts.Token, opts.PollTimeout),
		allowed:   allowed,
		maxRisk:   opts.MaxRisk,
		tools:     opts.Tools,
		log:       opts.Log,
		now:       opts.Now,
		poll:      opts.PollTimeout,
		ttl:       opts.ApprovalTTL,
		minWait:   opts.MinBackoff,
		maxWait:   opts.MaxBackoff,
		approvals: newApprovals(),
		noted:     newWindow(noteEvery),
		handled:   newWindow(handledFor),
		logged:    map[string]bool{},

		memory:       newMemory(),
		maxToolCalls: opts.MaxToolCalls,
		turnTimeout:  opts.TurnTimeout,
		turnTokens:   opts.TurnTokens,
		ollamaURL:    opts.OllamaURL,
		ollamaTold:   map[int64]bool{},

		alertQ:        make(chan *alertJob, alertQueue),
		alertTTL:      opts.AlertTTL,
		contextWithin: opts.AlertContextWithin,
		wordWithin:    opts.AlertWordWithin,
		alerts:        map[string]*alertMsg{},
		host:          oneLine(opts.Host, 60),
	}
	if d := opts.Digest; d != nil {
		if d.Hour < 0 || d.Hour > 23 || d.Minute < 0 || d.Minute > 59 {
			return nil, fmt.Errorf("chat.digest.at %02d:%02d is not a time of day", d.Hour, d.Minute)
		}
		dd := *d
		b.digest = &dd
		b.digestPath = dd.StatePath
		if b.digestPath == "" {
			b.digestPath = filepath.Join(filepath.Dir(opts.AuditPath), digestStateFile)
		}
	}
	if opts.Model != nil {
		llm, err := newProvider(*opts.Model)
		if err != nil {
			return nil, err
		}
		b.model, b.llm = *opts.Model, llm
		// local: true is the operator's word, and it is taken: but on an
		// address that is not local it sends container logs off the
		// network, which is worth saying every time the chat starts.
		if base := b.model.baseURL(); b.model.Local && !config.LocalAddress(base) {
			b.logf("warning: chat.model.local is true, but %s is not a local address; container logs will be sent to it",
				safeHost(base))
		}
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
		len(b.allowed), b.maxRisk, b.audit.file.Path)
	if b.llm != nil {
		where := "hosted: tools that return container logs are not offered to it"
		if b.model.Local {
			where = "local"
		}
		b.logf("questions in plain words go to %s model %s (%s)", b.model.Provider, b.model.Model, where)
	}
	defer b.stop()

	// Alerts and the digest run beside the poll, so a model wording one
	// does not hold up a command, and stop with it.
	var workers sync.WaitGroup
	defer workers.Wait()
	b.alive.Store(true)
	defer b.alive.Store(false)
	workers.Add(1)
	go func() {
		defer workers.Done()
		b.alertLoop(ctx)
	}()
	if b.digest != nil {
		workers.Add(1)
		go func() {
			defer workers.Done()
			b.digestLoop(ctx)
		}()
	}

	wait := b.minWait
	for !b.drained {
		b.identify(ctx)
		if err := b.drain(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			b.logf("%v; trying again in %s", err, wait)
			if !sleep(ctx, wait) {
				return nil
			}
			wait = min(wait*2, b.maxWait)
		}
	}
	wait = b.minWait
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

// drain skips the backlog Telegram was holding when the chat started, and
// says how much it skipped in one audit line.
//
// Whatever was sent while homebutler was down is not a request anyone is
// still waiting on, and a /restart typed an hour ago must not come back as
// a fresh proposal. Deciding that from each message's date would depend on
// this machine's clock: a fast one drops every command and the chat looks
// dead, a slow one (a Pi before NTP) lets the backlog through. Skipping by
// offset depends on nothing but Telegram. It also means everything after
// this point is answered however late it is handled.
func (b *Bot) drain(ctx context.Context) error {
	for round := 0; round < drainRounds; round++ {
		sent := b.offset
		raws, err := b.api.getUpdates(ctx, b.offset, 0)
		if err != nil {
			return err
		}
		b.confirmed = sent
		if len(raws) == 0 {
			b.finishDrain("")
			return nil
		}
		next, ok := nextOffset(raws)
		if !ok {
			break
		}
		b.backlog += len(raws)
		b.offset = next
	}
	// Still more, or nothing readable to step past: start after the newest
	// update instead. offset -1 asks Telegram for that one alone.
	raws, err := b.api.getUpdates(ctx, -1, 0)
	if err != nil {
		return err
	}
	if next, ok := nextOffset(raws); ok {
		b.offset = next
	}
	b.finishDrain("more than ")
	return nil
}

func (b *Bot) finishDrain(more string) {
	b.drained = true
	if b.backlog == 0 && more == "" {
		return
	}
	what := fmt.Sprintf("%s%d update(s) waiting from before the chat started", more, b.backlog)
	b.logf("skipped %s", what)
	_ = b.record(Entry{Decision: DecisionSkipped, Result: what})
}

// nextOffset is one past the highest update_id in a batch. An update_id at
// the top of int64 has no next; the offset stays on it, and the event
// dedupe keeps it from being handled twice.
func nextOffset(raws []json.RawMessage) (int64, bool) {
	var top int64
	found := false
	for _, raw := range raws {
		if id, ok := rawUpdateID(raw); ok && (!found || id > top) {
			top, found = id, true
		}
	}
	if !found {
		return 0, false
	}
	if top == math.MaxInt64 {
		return top, true
	}
	return top + 1, true
}

// handleBatch handles one getUpdates answer and reports whether the offset
// moved.
//
// Every update in the batch is handled unless the same event was handled
// already, and the offset becomes one past the highest ID. Comparing IDs
// against the offset decided nothing well: Telegram can start its IDs again
// from a new value, and a batch mixing old and new numbers had some of it
// skipped. What makes an update a repeat is its event — the message in its
// chat, or the button press — not its number.
func (b *Bot) handleBatch(ctx context.Context, raws []json.RawMessage) bool {
	before := b.offset
	for _, raw := range raws {
		if ctx.Err() != nil {
			// Stopping: the offset does not move past this batch.
			return false
		}
		id, ok := rawUpdateID(raw)
		if !ok {
			b.note("skipped:no-id", Entry{Decision: DecisionSkipped, Error: "an update with no readable update_id"})
			continue
		}
		var u tgUpdate
		if err := json.Unmarshal(raw, &u); err != nil {
			b.note("skipped:"+strconv.FormatInt(id, 10), Entry{UpdateID: id, Decision: DecisionSkipped,
				Error: "could not read the update: " + err.Error()})
			continue
		}
		if key := eventKey(u); key != "" && b.handledAlready(key) {
			continue
		}
		b.handleSafely(ctx, u)
	}
	if next, ok := nextOffset(raws); ok {
		b.offset = next
	}
	return b.offset != before
}

// eventKey names the event an update carries: a message by its chat and
// message ID, a button press by the query ID Telegram gives it.
func eventKey(u tgUpdate) string {
	switch {
	case u.Message != nil:
		return "m:" + strconv.FormatInt(u.Message.Chat.ID, 10) + ":" + strconv.FormatInt(u.Message.MessageID, 10)
	case u.CallbackQuery != nil && u.CallbackQuery.ID != "":
		return "c:" + u.CallbackQuery.ID
	}
	return ""
}

// handledAlready records an event as handled and reports whether it was
// within the last handledFor.
func (b *Bot) handledAlready(key string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.handled.recent(key, b.now())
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
			b.reply(ctx, chatID, "⚠️ Something went wrong handling that, and nothing more will be done with it.")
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

// recordSynced is record for the line an approved call waits on, which
// is on disk before the call runs.
func (b *Bot) recordSynced(e Entry) error {
	if err := b.audit.writeSynced(e); err != nil {
		b.logf("could not write the audit log: %v", err)
		return err
	}
	return nil
}

// note records an entry at most once a minute per key: per stranger, per
// group, per unreadable update. The first one says it happened; the rest
// would only say it again.
func (b *Bot) note(key string, e Entry) {
	b.mu.Lock()
	recent := b.noted.recent(key, b.now())
	b.mu.Unlock()
	if !recent {
		_ = b.record(e)
	}
}

// reply sends plain text, escaped: anything a model, a tool or a person
// wrote reads as written.
func (b *Bot) reply(ctx context.Context, chatID int64, text string) {
	b.replyHTML(ctx, chatID, esc(text))
}

func (b *Bot) replyHTML(ctx context.Context, chatID int64, text htmlText) {
	if _, err := b.api.sendMessage(ctx, chatID, text, nil); err != nil {
		b.logf("could not answer: %v", err)
	}
}

// refuse answers something that was not run, or not sent to the model, with
// why.
func (b *Bot) refuse(ctx context.Context, chatID int64, why string) {
	b.replyHTML(ctx, chatID, "⛔ "+bold("Refused:")+esc(" "+why))
}

func (b *Bot) handleMessage(ctx context.Context, m *tgMessage) {
	chatID := m.Chat.ID
	if m.From == nil || m.Chat.Type != chatPrivate {
		// Groups, supergroups and channels: nothing is run and nothing is
		// said, and what was said there is not written down. Members who
		// are not on the list would see every answer and every proposal.
		// The chat is not named either: the line says a group spoke, not
		// which one. The key still rate-limits per chat.
		b.note("chat:"+strconv.FormatInt(chatID, 10), Entry{Decision: DecisionIgnored,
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
	// Words for the model are not a command and are never shown in a
	// proposal as they are, so they keep their lines, tabs and the format
	// characters ordinary writing needs: a Persian ZWNJ, an emoji's ZWJ.
	// What a proposal shows is checked on its own, in vet, and the message
	// it quotes is escaped there.
	if b.llm != nil && !strings.HasPrefix(text, "/") {
		if !freeTextSafe(text) {
			b.refuse(ctx, chatID, "the message contains control characters. Nothing was sent to the model.")
			_ = b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionRefused,
				Error: "control characters"})
			return
		}
		b.converse(ctx, m, text)
		return
	}
	// Before the text is split: strings.Fields treats U+2028 as a space,
	// so a line separator would otherwise vanish into an argument boundary.
	if !displaySafe(text) {
		b.refuse(ctx, chatID, "the message contains control or formatting characters, which would make what is shown differ from what runs. Nothing was run.")
		_ = b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionRefused,
			Error: "control or formatting characters"})
		return
	}

	fields := strings.Fields(text)
	if !strings.HasPrefix(fields[0], "/") {
		b.reply(ctx, chatID, "For now I answer commands only. /help lists them.")
		_ = b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionRefused, Error: "not a command"})
		b.offerOllama(ctx, chatID)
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
		b.replyHTML(ctx, chatID, b.helpText())
		_ = b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionAllowed})
	case "/new":
		if b.llm == nil {
			b.reply(ctx, chatID, "I don't know that one. /help lists what I answer.")
			_ = b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionRefused, Error: "unknown command"})
			return
		}
		b.memory.reset(chatID)
		b.reply(ctx, chatID, "🆕 Started a new conversation. Nothing said before this is remembered.")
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
			b.replyHTML(ctx, chatID, bold("Usage:")+" "+code(cmd+" <container> [server]"))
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

// freeTextSafe is the check on words sent to a model: valid UTF-8 with no
// control characters but line breaks and tabs.
func freeTextSafe(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' {
			return false
		}
	}
	return true
}

// argsSafe reports whether arguments show in a proposal as exactly what
// runs. Every string is display-safe, and its spaces are single plain
// spaces: a no-break space, an ideographic space or a run of them reads as
// one space and is not one. Every key is a plain name, since a key is shown
// unquoted.
func argsSafe(v any) bool {
	switch t := v.(type) {
	case string:
		return argShowable(t) && plainSpaces(t)
	case map[string]any:
		for k, x := range t {
			if !plainName(k) || !argsSafe(x) {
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

// argShowable reports whether every character of a displayed argument is
// one a person can see and tell apart: printable (which already leaves out
// control, format and separator characters, and every space but U+0020),
// not one of the characters that render as nothing or as a blank, and not
// beginning with a combining mark, which would join the opening quote.
func argShowable(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for i, r := range s {
		if !unicode.IsPrint(r) || blankLookalike(r) {
			return false
		}
		if i == 0 && unicode.Is(unicode.M, r) {
			return false
		}
	}
	return true
}

// blankLookalike is a printable character that shows as nothing, or as a
// space, in most fonts: the Hangul fillers, the Braille blank, variation
// selectors and the other invisible marks. unicode.IsPrint counts them as
// letters, marks or symbols.
func blankLookalike(r rune) bool {
	switch {
	case r == 0x034F, // combining grapheme joiner
		r == 0x115F, r == 0x1160, r == 0x3164, r == 0xFFA0, // Hangul fillers
		r == 0x2800,              // Braille pattern blank
		r == 0x17B4, r == 0x17B5, // Khmer inherent vowels
		r >= 0x180B && r <= 0x180F,   // Mongolian variation selectors and vowel separator
		r >= 0xFE00 && r <= 0xFE0F,   // variation selectors
		r >= 0xE0100 && r <= 0xE01EF, // variation selectors supplement
		r >= 0x200B && r <= 0x200F,   // zero-width characters and marks
		r >= 0x2060 && r <= 0x206F,   // word joiner and invisible operators
		r == 0xFEFF,                  // zero-width no-break space
		r == 0x1D159,                 // musical null notehead
		r >= 0x1D173 && r <= 0x1D17A: // musical format characters
		return true
	}
	return false
}

func plainSpaces(s string) bool {
	prev := false
	for _, r := range s {
		space := unicode.IsSpace(r)
		if space && (r != ' ' || prev) {
			return false
		}
		prev = space
	}
	return true
}

func plainName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r != '_' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// verdict is what the gate made of a call: the call to run, or why not.
// refused is said to a person, logged goes to the audit log.
type verdict struct {
	call    mcp.Call
	args    json.RawMessage
	risk    string
	refused string
	logged  string
}

// unshown is why a call cannot be put in front of a person whole, in the
// words for that person and in those for the audit log. arg is the argument at
// fault, and empty when it is not one argument or its name cannot be shown
// either.
type unshown struct{ arg, said, logged string }

// shownWhole is what everything that asks a person to approve a call goes
// through first. It returns the arguments as they are measured and audited, or
// why the call cannot be shown. The arguments are left out when they hold
// characters that would not show as themselves.
func shownWhole(tool, command string, args map[string]any) (json.RawMessage, *unshown) {
	formatting := func(arg string) *unshown {
		return &unshown{arg, "the request contains control or formatting characters, which would make the proposal read differently from what runs.",
			"control or formatting characters"}
	}
	if !displaySafe(tool) || !displaySafe(command) {
		return nil, formatting("")
	}
	for _, name := range slices.Sorted(maps.Keys(args)) {
		if !plainName(name) {
			return nil, formatting("")
		}
		if !argsSafe(args[name]) {
			return nil, formatting(name)
		}
	}
	shown := argsJSON(args)
	if utf8.RuneCountInString(command) > maxCommandRunes || len(shown) > maxArgsBytes || utf8.RuneCountInString(tool) > maxCommandRunes {
		return shown, &unshown{"", "the request is longer than a proposal can show in full.", "too long to show"}
	}
	return shown, nil
}

// vet puts a call through every check that comes before running or
// proposing it, for a command and for a model alike: characters that would
// make it read as something else, a size a proposal could not show whole,
// the ceiling (Prepare), and the tool's own rules and the server it names
// (Check). Nothing reaches a proposal without passing all of them.
func (b *Bot) vet(tool string, args map[string]any, command string) verdict {
	v := verdict{}
	if c, ok := capability.For(tool); ok {
		v.risk = string(c.Risk)
	}
	refuse := func(why, logged string) verdict {
		v.refused, v.logged = why, logged
		return v
	}
	shown, why := shownWhole(tool, command, args)
	v.args = shown
	if why != nil {
		return refuse(why.said, why.logged)
	}

	call, err := b.tools.Prepare(tool, args)
	if err != nil {
		var refusal *mcp.Refusal
		if errors.As(err, &refusal) {
			return refuse(fmt.Sprintf("%s is classed %s, and chat.max_risk is %s.", tool, refusal.Risk, refusal.MaxRisk),
				fmt.Sprintf("above chat.max_risk %s", refusal.MaxRisk))
		}
		return refuse(err.Error()+".", err.Error())
	}
	v.args = argsJSON(call.Args)
	v.risk = string(call.Risk)
	if err := b.tools.Check(call); err != nil {
		return refuse(err.Error()+".", err.Error())
	}
	v.call = call
	return v
}

// request runs a read and proposes anything above one. Every path through it
// writes one audit entry, and nothing above read gets past a failed one.
func (b *Bot) request(ctx context.Context, m *tgMessage, command, tool string, args map[string]any, render func(any) htmlText) {
	user, chatID := m.From.ID, m.Chat.ID
	entry := Entry{UserID: user, ChatID: chatID, Command: command, Tool: tool}
	v := b.vet(tool, args, command)
	entry.Args, entry.Risk = v.args, v.risk
	if v.refused != "" {
		b.refuse(ctx, chatID, v.refused+" Nothing was run.")
		entry.Decision, entry.Error = DecisionRefused, v.logged
		_ = b.record(entry)
		return
	}
	call := v.call

	if call.Risk != capability.RiskRead {
		b.propose(ctx, m, command, call, entry, "")
		return
	}

	entry.Decision = DecisionAllowed
	var out htmlText
	result, err := b.tools.Execute(call)
	if err != nil {
		text := mcp.ErrorText(err)
		out = "❌ " + bold(command+" failed") + "\n\n" + esc(text)
		entry.Error = text
	} else {
		if render == nil {
			render = renderJSON
		}
		out = render(result)
		entry.Result = firstLine(plainText(out))
	}
	// A read has already happened; it is answered, and the answer says the
	// record of it is missing.
	if err := b.record(entry); err != nil {
		out += "\n\n⚠️ " + italic("This was not written to the audit log: "+err.Error())
	}
	b.replyHTML(ctx, chatID, out)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// helpText lists the commands. One that takes no argument is left as plain
// text, which Telegram's apps make a link that sends it; one that needs a
// name is set as code, which they copy when it is tapped.
func (b *Bot) helpText() htmlText {
	var h htmlBuilder
	h.line("👋 ", bold("homebutler answers these"))
	h.line()
	h.line("🔎 ", bold("Look"))
	h.line(esc("/status — CPU, memory, disks and uptime"))
	h.line(esc("/report — what needs attention and what changed. It never saves a snapshot"))
	h.line(esc("/changes — only what changed since the last saved report"))
	h.line(esc("/doctor — certificates, updates, backups and the rest of doctor's checks"))
	h.line()
	h.line("🛠 ", bold("Change, once you approve it"))
	h.line(code("/restart <container> [server]"), esc(" — propose a restart"))
	h.line(code("/stop <container> [server]"), esc(" — propose a stop. Destructive, so it asks twice"))
	h.line()
	if b.llm != nil {
		h.line("💬 ", bold("Ask in your own words"))
		h.line(esc(fmt.Sprintf("Anything else is answered by %s %s, which calls these same tools. It can propose a change for you to approve, and cannot run one itself.",
			b.model.Provider, b.model.Model)))
		h.line(esc("/new — forget this conversation and start again"))
		h.line()
	}
	h.line(esc("/help — this list"))
	h.line()
	h.line("🔒 ", italic(fmt.Sprintf("chat.max_risk is %s: anything classed above it is refused.", b.maxRisk)))
	return h.String()
}
