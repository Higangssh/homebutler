// Package chat answers homebutler's commands from Telegram and asks before it
// acts (#434).
//
// It long-polls the Bot API, so nothing new listens on the network. Tools run
// in-process through internal/mcp's Prepare and Execute, the same gate and
// the same execution tools/call uses, so the chat and an MCP client cannot
// disagree about what a tool does or whether a ceiling allows it.
//
// The safety model is here from the first version rather than added later:
// an allow-list of Telegram user IDs, a risk ceiling, approvals bound to the
// exact call shown, and an audit log of every request.
package chat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/mcp"
)

// Tools is the part of *mcp.Server the chat calls. It is an interface so a
// test can count executions; in production it is always the MCP server.
type Tools interface {
	Prepare(name string, args map[string]any) (mcp.Call, error)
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

	// offset is the next update_id to ask for. confirmed is the offset the
	// last getUpdates sent, which is what Telegram has been told it can
	// forget; anything between the two is handled but not yet confirmed.
	offset    int64
	confirmed int64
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
	a, err := openAudit(opts.AuditPath, opts.Now)
	if err != nil {
		return nil, err
	}
	return &Bot{
		api:       newClient(opts.APIURL, opts.Token, opts.PollTimeout),
		allowed:   slices.Clone(opts.AllowedUsers),
		maxRisk:   opts.MaxRisk,
		tools:     opts.Tools,
		audit:     a,
		log:       opts.Log,
		now:       opts.Now,
		poll:      opts.PollTimeout,
		ttl:       opts.ApprovalTTL,
		minWait:   opts.MinBackoff,
		maxWait:   opts.MaxBackoff,
		approvals: newApprovals(),
	}, nil
}

func (b *Bot) logf(format string, args ...any) {
	_, _ = fmt.Fprintf(b.log, "chat: "+format+"\n", args...)
}

// Run long-polls until ctx is cancelled, and returns nil then. A failed poll
// is logged and retried with a backoff that doubles to MaxBackoff, or waits
// as long as Telegram's retry_after asks; it never ends Run, because the
// chat inside watch start must not be what stops the monitors.
func (b *Bot) Run(ctx context.Context) error {
	b.logf("answering %d allowed user(s) on Telegram, max_risk %s, audit log %s",
		len(b.allowed), b.maxRisk, b.audit.path)
	wait := b.minWait
	for {
		if ctx.Err() != nil {
			b.confirm()
			return nil
		}
		sent := b.offset
		updates, err := b.api.getUpdates(ctx, b.offset, b.poll)
		if err != nil {
			if ctx.Err() != nil {
				b.confirm()
				return nil
			}
			delay := wait
			var apiErr *apiError
			if errors.As(err, &apiErr) && apiErr.RetryAfter > 0 {
				delay = apiErr.RetryAfter
			}
			b.logf("%v; trying again in %s", err, delay)
			select {
			case <-ctx.Done():
				b.confirm()
				return nil
			case <-time.After(delay):
			}
			wait = min(wait*2, b.maxWait)
			continue
		}
		wait = b.minWait
		b.confirmed = sent

		for _, u := range updates {
			// Telegram does not send an update twice once a later offset
			// has been asked for, but a restart before that confirmation,
			// or a server that misbehaves, would. Skipping anything below
			// the offset is what makes a handled update stay handled.
			if u.UpdateID < b.offset {
				continue
			}
			b.offset = u.UpdateID + 1
			b.handle(ctx, u)
		}
		b.sweep(ctx)
	}
}

// confirm tells Telegram the updates already handled can be forgotten.
// Without it they are delivered again to the next process that polls, and a
// /restart typed once is proposed twice. It runs on its own short deadline
// because the context Run was given is already cancelled.
func (b *Bot) confirm() {
	if b.offset <= b.confirmed {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := b.api.getUpdates(ctx, b.offset, 0); err != nil {
		b.logf("could not confirm the last updates before stopping: %v", err)
		return
	}
	b.confirmed = b.offset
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

func (b *Bot) record(e Entry) {
	if err := b.audit.write(e); err != nil {
		b.logf("could not write the audit log: %v", err)
	}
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
	if m.From == nil {
		return // a channel post: nobody to check against the list
	}
	user, chatID := m.From.ID, m.Chat.ID
	text := strings.TrimSpace(m.Text)
	if !b.isAllowed(user) {
		// No answer at all: a reply would confirm to a stranger that the
		// bot is alive and whose it is.
		b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionRefused,
			Error: "not in chat.allowed_users"})
		return
	}

	fields := strings.Fields(text)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		b.reply(ctx, chatID, "For now I answer commands only. /help lists them.")
		b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionRefused, Error: "not a command"})
		return
	}
	// In a group a command arrives as /status@this_bot.
	cmd, _, _ := strings.Cut(strings.ToLower(fields[0]), "@")
	rest := fields[1:]

	switch cmd {
	case "/start", "/help":
		b.reply(ctx, chatID, helpText+fmt.Sprintf("\n\nchat.max_risk is %s: anything classed above it is refused.", b.maxRisk))
		b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionAllowed})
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
			b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionRefused, Error: "usage"})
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
		b.record(Entry{UserID: user, ChatID: chatID, Command: text, Decision: DecisionRefused, Error: "unknown command"})
	}
}

// request runs a read and proposes anything above one. Every path through it
// writes exactly one audit entry.
func (b *Bot) request(ctx context.Context, m *tgMessage, command, tool string, args map[string]any, render func(any) string) {
	user, chatID := m.From.ID, m.Chat.ID
	entry := Entry{UserID: user, ChatID: chatID, Command: command, Tool: tool, Args: argsJSON(args)}
	if c, ok := capability.For(tool); ok {
		entry.Risk = string(c.Risk)
	}

	call, err := b.tools.Prepare(tool, args)
	if err != nil {
		var refusal *mcp.Refusal
		if errors.As(err, &refusal) {
			b.reply(ctx, chatID, fmt.Sprintf("Refused: %s is classed %s, and chat.max_risk is %s. Nothing was run.",
				tool, refusal.Risk, refusal.MaxRisk))
			entry.Error = fmt.Sprintf("above chat.max_risk %s", refusal.MaxRisk)
		} else {
			b.reply(ctx, chatID, "Refused: "+err.Error())
			entry.Error = err.Error()
		}
		entry.Decision = DecisionRefused
		b.record(entry)
		return
	}
	entry.Args = argsJSON(call.Args)
	entry.Risk = string(call.Risk)
	if err := mcp.ValidateArgs(call.Tool, call.Args); err != nil {
		b.reply(ctx, chatID, "Refused: "+err.Error()+". Nothing was run.")
		entry.Decision, entry.Error = DecisionRefused, err.Error()
		b.record(entry)
		return
	}

	if call.Risk != capability.RiskRead {
		b.propose(ctx, m, command, call, entry)
		return
	}

	entry.Decision = DecisionAllowed
	result, err := b.tools.Execute(call)
	if err != nil {
		text := mcp.ErrorText(err)
		b.reply(ctx, chatID, fmt.Sprintf("%s failed: %s", command, text))
		entry.Error = text
		b.record(entry)
		return
	}
	if render == nil {
		render = jsonText
	}
	out := render(result)
	b.reply(ctx, chatID, out)
	entry.Result = firstLine(out)
	b.record(entry)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
