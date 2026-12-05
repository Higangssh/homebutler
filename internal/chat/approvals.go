package chat

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/mcp"
)

// An approval is a call waiting on a person. The button carries only its ID;
// the tool, the arguments, the chat, the message and the person who asked are
// all held here, so nothing a client sends back can change what runs. The
// map is in memory: a restart forgets every pending approval, and a button
// pressed after one answers that nothing is waiting on it.
type approval struct {
	id        string
	call      mcp.Call
	command   string
	userID    int64
	chatID    int64
	messageID int64
	created   time.Time
	expires   time.Time
	// stage is 1 until Approve, and 2 for a destructive call between
	// Approve and Confirm.
	stage int
	// state is "" while waiting, then the decision that ended it. An
	// answered approval stays in the map for a while so a replayed button
	// is told what happened to it rather than that it never existed.
	state Decision
}

type approvals struct {
	mu sync.Mutex
	m  map[string]*approval
}

func newApprovals() *approvals { return &approvals{m: map[string]*approval{}} }

func newApprovalID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

const (
	actionApprove = "approve"
	actionConfirm = "confirm"
	actionDecline = "decline"
)

// Callback data is "<action>:<id>", well inside Telegram's 64 bytes.
func callbackData(action, id string) string { return action + ":" + id }

func stageOneKeyboard(id string) *tgKeyboard {
	return &tgKeyboard{InlineKeyboard: [][]tgButton{{
		{Text: "Approve", CallbackData: callbackData(actionApprove, id)},
		{Text: "Decline", CallbackData: callbackData(actionDecline, id)},
	}}}
}

// stageTwoKeyboard swaps the buttons round and changes what the confirming
// one sends. A double tap on Approve lands on Decline the second time, and
// even where it does not, a second "approve" is not a "confirm" and is
// refused: the second confirmation has to be a second decision.
func stageTwoKeyboard(id, tool string) *tgKeyboard {
	return &tgKeyboard{InlineKeyboard: [][]tgButton{{
		{Text: "Decline", CallbackData: callbackData(actionDecline, id)},
		{Text: "Confirm " + tool, CallbackData: callbackData(actionConfirm, id)},
	}}}
}

func (b *Bot) proposalText(p *approval) string {
	args := "{}"
	if raw, err := json.Marshal(p.call.Args); err == nil && len(p.call.Args) > 0 {
		args = string(raw)
	}
	return fmt.Sprintf("Proposed: %s\nArguments: %s\nRisk: %s\nAsked by %d with %s. Only they can answer, within %s.",
		p.call.Tool, args, p.call.Risk, p.userID, p.command, humanDuration(b.ttl))
}

// humanDuration is "5 minutes" rather than Go's "5m0s".
func humanDuration(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		if d == time.Minute {
			return "1 minute"
		}
		return fmt.Sprintf("%d minutes", d/time.Minute)
	}
	return d.String()
}

func (b *Bot) propose(ctx context.Context, m *tgMessage, command string, call mcp.Call, entry Entry) {
	id, err := newApprovalID()
	if err != nil {
		b.reply(ctx, m.Chat.ID, "Could not make an approval for this, so nothing was run.")
		entry.Decision, entry.Error = DecisionRefused, "no approval id: "+err.Error()
		b.record(entry)
		return
	}
	now := b.now()
	p := &approval{
		id: id, call: call, command: command,
		userID: m.From.ID, chatID: m.Chat.ID,
		created: now, expires: now.Add(b.ttl), stage: 1,
	}
	msgID, err := b.api.sendMessage(ctx, p.chatID, fitMessage(b.proposalText(p)), stageOneKeyboard(id))
	if err != nil {
		b.logf("could not send a proposal: %v", err)
		entry.Decision, entry.Error = DecisionRefused, "the proposal could not be sent"
		b.record(entry)
		return
	}
	p.messageID = msgID

	b.approvals.mu.Lock()
	b.approvals.m[id] = p
	b.approvals.mu.Unlock()

	entry.Decision, entry.Approval = DecisionProposed, id
	b.record(entry)
}

func (b *Bot) answer(ctx context.Context, id, text string) {
	if err := b.api.answerCallbackQuery(ctx, id, text); err != nil {
		b.logf("could not answer a button press: %v", err)
	}
}

func (b *Bot) edit(ctx context.Context, p *approval, text string, kb *tgKeyboard) {
	if err := b.api.editMessageText(ctx, p.chatID, p.messageID, fitMessage(text), kb); err != nil {
		b.logf("could not update the proposal: %v", err)
	}
}

func (b *Bot) handleCallback(ctx context.Context, q *tgCallbackQuery) {
	user := q.From.ID
	var chatID, messageID int64
	if q.Message != nil {
		chatID, messageID = q.Message.Chat.ID, q.Message.MessageID
	}
	action, id, _ := strings.Cut(q.Data, ":")
	entry := Entry{UserID: user, ChatID: chatID, Approval: id}

	if !b.isAllowed(user) {
		// Not answered either. A group the bot is in has members who are
		// not on the list, and they can see the buttons.
		entry.Decision, entry.Error = DecisionRefused, "not in chat.allowed_users"
		b.record(entry)
		return
	}

	b.approvals.mu.Lock()
	defer b.approvals.mu.Unlock()
	p := b.approvals.m[id]
	if p == nil || (action != actionApprove && action != actionConfirm && action != actionDecline) {
		b.answer(ctx, q.ID, "Nothing is waiting on this button any more.")
		entry.Decision, entry.Error = DecisionRefused, "no pending approval"
		b.record(entry)
		return
	}
	entry.Command, entry.Tool, entry.Args, entry.Risk = p.command, p.call.Tool, argsJSON(p.call.Args), string(p.call.Risk)

	if p.state != "" {
		b.answer(ctx, q.ID, fmt.Sprintf("This was already %s.", p.state))
		entry.Decision, entry.Error = DecisionRefused, "already "+string(p.state)
		b.record(entry)
		return
	}
	// Bound to the person who asked, in the chat and on the message it was
	// proposed in. Another allowed user is refused too: an approval is the
	// asker's decision to make, not anyone's who can see the button.
	if user != p.userID || chatID != p.chatID || messageID != p.messageID {
		b.answer(ctx, q.ID, "Only the person who asked can answer this.")
		entry.Decision = DecisionRefused
		entry.Error = fmt.Sprintf("approval belongs to user %d in chat %d", p.userID, p.chatID)
		b.record(entry)
		return
	}
	if !b.now().Before(p.expires) {
		b.expire(ctx, p, &entry)
		b.answer(ctx, q.ID, "This expired. Nothing was run.")
		return
	}

	switch action {
	case actionDecline:
		p.state = DecisionDeclined
		b.edit(ctx, p, b.proposalText(p)+fmt.Sprintf("\n\nDeclined by %d. Nothing was run.", user), nil)
		b.answer(ctx, q.ID, "Declined.")
		entry.Decision = DecisionDeclined
		b.record(entry)
		return
	case actionApprove:
		if p.stage != 1 {
			b.answer(ctx, q.ID, "Press Confirm to run it, or Decline.")
			entry.Decision, entry.Error = DecisionRefused, "approved once already; waiting for Confirm"
			b.record(entry)
			return
		}
		if p.call.Risk == capability.RiskDestructive {
			p.stage = 2
			b.edit(ctx, p, b.proposalText(p)+"\n\nApproved once. This is destructive: press Confirm to run it.",
				stageTwoKeyboard(p.id, p.call.Tool))
			b.answer(ctx, q.ID, "Destructive: press Confirm to run it.")
			entry.Decision, entry.Result = DecisionApproved, "first of two confirmations"
			b.record(entry)
			return
		}
	case actionConfirm:
		if p.stage != 2 {
			b.answer(ctx, q.ID, "Approve it first.")
			entry.Decision, entry.Error = DecisionRefused, "confirm before approve"
			b.record(entry)
			return
		}
	}

	// Used before it runs, so a press that arrives while it is running finds
	// it answered.
	p.state = DecisionApproved
	b.answer(ctx, q.ID, "Running "+p.call.Tool+".")
	entry.Decision = DecisionApproved
	result, err := b.tools.Execute(p.call)
	if err != nil {
		text := mcp.ErrorText(err)
		b.edit(ctx, p, b.proposalText(p)+fmt.Sprintf("\n\nApproved by %d, and it failed: %s", user, text), nil)
		entry.Error = text
		b.record(entry)
		return
	}
	out := jsonText(result)
	b.edit(ctx, p, b.proposalText(p)+fmt.Sprintf("\n\nApproved by %d and ran.\n%s", user, out), nil)
	entry.Result = strings.Join(strings.Fields(out), " ")
	b.record(entry)
}

// expire ends a waiting approval. The caller holds the lock.
func (b *Bot) expire(ctx context.Context, p *approval, entry *Entry) {
	p.state = DecisionExpired
	b.edit(ctx, p, b.proposalText(p)+fmt.Sprintf("\n\nExpired after %s without an answer. Nothing was run.", humanDuration(b.ttl)), nil)
	entry.UserID, entry.ChatID = p.userID, p.chatID
	entry.Decision, entry.Approval = DecisionExpired, p.id
	b.record(*entry)
}

// sweep expires what nobody answered, so the buttons come off the message and
// the audit log says it lapsed rather than leaving the last word "proposed".
// Answered approvals are forgotten once a replay of them is no longer worth
// explaining.
func (b *Bot) sweep(ctx context.Context) {
	now := b.now()
	b.approvals.mu.Lock()
	defer b.approvals.mu.Unlock()
	for id, p := range b.approvals.m {
		if p.state == "" && !now.Before(p.expires) {
			entry := Entry{Command: p.command, Tool: p.call.Tool, Args: argsJSON(p.call.Args), Risk: string(p.call.Risk)}
			b.expire(ctx, p, &entry)
		}
		if p.state != "" && now.Sub(p.created) > 2*b.ttl {
			delete(b.approvals.m, id)
		}
	}
}
