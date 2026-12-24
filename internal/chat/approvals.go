package chat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/mcp"
)

// An approval is a call waiting on a person. The button carries only its ID;
// the tool, the arguments, the chat, the message and the person who asked are
// all held here, so nothing a client sends back can change what runs. The
// map is in memory: stopping expires every pending approval, and a button
// pressed after a restart answers that nothing is waiting on it.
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
	// via is viaModel for a call a model proposed, with the provider and
	// model it came from, which every line about it records. Its outcome
	// is also kept for the model's next message in the chat.
	via      string
	provider string
	model    string
	// asker is who asked, as displayName shows them.
	asker string
}

// stamp marks an entry about this approval with where it came from.
func (p *approval) stamp(e Entry) Entry {
	if p.via != "" {
		e.Via, e.Provider, e.Model = p.via, p.provider, p.model
	}
	return e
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
func stageTwoKeyboard(id string) *tgKeyboard {
	return &tgKeyboard{InlineKeyboard: [][]tgButton{{
		{Text: "Decline", CallbackData: callbackData(actionDecline, id)},
		{Text: "Confirm", CallbackData: callbackData(actionConfirm, id)},
	}}}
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

// proposalText is what a person approves. Everything in it was checked by
// request to be shown whole and as typed, and is escaped here: the tool and
// each argument on a line of its own in monospace, a value JSON-quoted so a
// line break in it stays inside its line, so nothing in a value can read as
// part of the proposal around it.
func (b *Bot) proposalText(p *approval) htmlText {
	var h htmlBuilder
	if p.via == viaModel {
		h.line("🤖 ", bold("The model proposes "+p.call.Tool))
	} else {
		h.line("🛠 ", bold("Approve "+p.call.Tool+"?"))
	}
	h.line()
	h.line(codeLines(showArgs(p.call.Args)))
	h.line()
	if server, _ := p.call.Args["server"].(string); b.host != "" && server == "" {
		h.line("🖥 ", bold("Runs on:"), esc(" "+b.host))
	}
	h.line(riskMark(p.call.Risk), bold("Risk:"), esc(" "+string(p.call.Risk)))
	who := p.asker
	if who == "" {
		who = strconv.FormatInt(p.userID, 10)
	}
	h.write("👤 ", bold("Asked by:"), esc(" "+who))
	switch {
	case p.via == viaModel:
		h.line().line("💬 ", bold("Message:"), esc(" "+quoteForProposal(p.command)))
	case strings.HasPrefix(p.command, "/"):
		h.line(esc(" with "), code(p.command))
	default:
		h.line(esc(" with " + p.command))
	}
	return h.String()
}

// deadline follows a proposal for as long as it can be answered.
func (b *Bot) deadline() htmlText {
	return "\n\n⏳ " + italic("Only they can answer, within "+humanDuration(b.ttl)+".")
}

// secondStep is a destructive proposal that was approved once.
func (b *Bot) secondStep(p *approval) htmlText {
	return b.proposalText(p) + "\n\n⚠️ " + bold("Approved once.") + esc(" This is destructive: press Confirm to run it.") + b.deadline()
}

// riskMark goes before the risk a call is classed.
func riskMark(r capability.Risk) htmlText {
	if r == capability.RiskWrite {
		return "🟡 "
	}
	return "🔴 "
}

// displayName is a person as a message shows them: first and last name and
// @username from Telegram, or their user ID when there is neither. A name is
// whatever the person typed into Telegram, so it is put on one line, cut to
// 40 characters and has every character that would not show as itself
// escaped by code point, the same rule the audit log follows; a username is
// shown only when it is the plain name Telegram allows.
func displayName(u *tgUser) string {
	if u == nil {
		return ""
	}
	name := readable(clip(strings.Join(strings.Fields(u.FirstName+" "+u.LastName), " "), 40))
	user := ""
	if u.Username != "" && plainName(u.Username) && len(u.Username) <= 32 {
		user = "@" + u.Username
	}
	switch {
	case name != "" && user != "":
		return name + " (" + user + ")"
	case name != "":
		return name
	case user != "":
		return user
	}
	return strconv.FormatInt(u.ID, 10)
}

// outcomeText is what an approved call came to, in a sentence where the
// tool's result has one.
func outcomeText(tool string, result any, err error) htmlText {
	verb := map[string][2]string{
		"docker_restart": {"Restarted", "Restart"},
		"docker_stop":    {"Stopped", "Stop"},
	}[tool]
	if err != nil {
		what := tool
		if verb[1] != "" {
			what = verb[1]
		}
		return "❌ " + bold(what+" failed:") + " " + esc(mcp.ErrorText(err))
	}
	var r struct {
		Container string `json:"container"`
		Status    string `json:"status"`
	}
	if verb[0] != "" && decode(result, &r) == nil && r.Container != "" {
		return "✅ " + esc(verb[0]+" ") + bold(r.Container) + "."
	}
	return "✅ " + esc("It ran and returned:") + "\n" + renderJSON(result)
}

// showArgs is the arguments as a block of their own: one argument a line,
// indented, its name bare and its value as JSON, so a string is always in
// quotes with any quote inside it escaped. Text a model chose, such as a
// name containing "Risk: read" or `", "server": "x`, stays inside its quotes
// on its own line and cannot read as the proposal's structure. vet has
// already refused keys that are not plain names and strings with control,
// format or unusual space characters, so nothing here is changed to show it:
// what is shown is what runs.
func showArgs(args map[string]any) string {
	if len(args) == 0 {
		return "  (none)"
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('\n')
		}
		var v bytes.Buffer
		enc := json.NewEncoder(&v)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(args[k]); err != nil {
			fmt.Fprintf(&b, "  %s = (cannot be shown: %v)", k, err)
			continue
		}
		fmt.Fprintf(&b, "  %s = %s", k, strings.TrimSuffix(v.String(), "\n"))
	}
	return b.String()
}

// quoteForProposal is the message a model proposal came from, short enough
// that the proposal always fits one message whole, on one line, with
// anything that would not show as itself escaped. It is not what runs; the
// tool and arguments are, and are never shortened or changed.
func quoteForProposal(text string) string {
	return "\"" + clip(readable(strings.Join(strings.Fields(text), " ")), 120) + "\""
}

const auditDown = "the audit log cannot be written, and nothing above read runs without it"

// propose sends a call for the person who asked to approve, and reports
// the approval's ID and whether it was sent. via is viaModel when a model
// asked for the call, "" for a command.
func (b *Bot) propose(ctx context.Context, m *tgMessage, command string, call mcp.Call, entry Entry, via string) (string, bool) {
	id, err := newApprovalID()
	if err != nil {
		b.reply(ctx, m.Chat.ID, "⚠️ Could not make an approval for this, so nothing was run.")
		entry.Decision, entry.Error = DecisionRefused, "no approval id: "+err.Error()
		_ = b.record(entry)
		return "", false
	}
	now := b.now()
	p := &approval{
		id: id, call: call, command: command,
		userID: m.From.ID, chatID: m.Chat.ID,
		created: now, expires: now.Add(b.ttl), stage: 1,
	}
	if via == viaModel {
		p.via, p.provider, p.model = viaModel, b.model.Provider, b.model.Model
	}
	p.asker = displayName(m.From)

	entry.Decision, entry.Approval = DecisionProposed, id
	if err := b.record(p.stamp(entry)); err != nil {
		b.reply(ctx, p.chatID, "⚠️ Not proposed: "+auditDown+". ("+err.Error()+")")
		return "", false
	}
	msgID, err := b.api.sendMessage(ctx, p.chatID, b.proposalText(p)+b.deadline(), stageOneKeyboard(id))
	if err != nil {
		b.logf("could not send a proposal: %v", err)
		entry.Decision, entry.Error = DecisionRefused, "the proposal could not be sent"
		_ = b.record(p.stamp(entry))
		return "", false
	}
	p.messageID = msgID

	b.approvals.mu.Lock()
	b.approvals.m[id] = p
	b.approvals.mu.Unlock()
	return id, true
}

func (b *Bot) answer(ctx context.Context, id, text string) {
	if err := b.api.answerCallbackQuery(ctx, id, text); err != nil {
		b.logf("could not answer a button press: %v", err)
	}
}

func (b *Bot) edit(ctx context.Context, p *approval, text htmlText, kb *tgKeyboard) error {
	err := b.api.editMessageText(ctx, p.chatID, p.messageID, text, kb)
	if err != nil {
		b.logf("could not update the proposal: %v", err)
	}
	return err
}

// settle edits a proposal to its outcome, and sends the outcome as a new
// message when the edit fails, so it is never only in the audit log.
func (b *Bot) settle(ctx context.Context, p *approval, text htmlText) {
	if err := b.edit(ctx, p, text, nil); err != nil {
		b.replyHTML(ctx, p.chatID, text)
	}
}

func (b *Bot) handleCallback(ctx context.Context, q *tgCallbackQuery) {
	user := q.From.ID
	if q.Message == nil || q.Message.Chat.Type != chatPrivate {
		// Proposals are only ever sent in private chats.
		key := "chat:0"
		if q.Message != nil {
			key = "chat:" + strconv.FormatInt(q.Message.Chat.ID, 10)
		}
		b.note(key, Entry{Decision: DecisionIgnored, Error: "a button outside a private chat"})
		return
	}
	chatID, messageID := q.Message.Chat.ID, q.Message.MessageID
	action, id, _ := strings.Cut(q.Data, ":")

	if !b.isAllowed(user) {
		// Not answered either, and noted at most once a minute.
		b.note("user:"+strconv.FormatInt(user, 10), Entry{UserID: user, ChatID: chatID, Decision: DecisionRefused,
			Error: "not in chat.allowed_users"})
		return
	}
	switch action {
	case actionAlertRestart, actionAlertLogs, actionAlertDismiss:
		b.handleAlertButton(ctx, q, action, id)
		return
	}
	entry := Entry{UserID: user, ChatID: chatID, Approval: id}

	b.approvals.mu.Lock()
	defer b.approvals.mu.Unlock()
	p := b.approvals.m[id]
	if p == nil || (action != actionApprove && action != actionConfirm && action != actionDecline) {
		b.answer(ctx, q.ID, "Nothing is waiting on this button any more.")
		entry.Decision, entry.Error = DecisionRefused, "no pending approval"
		_ = b.record(entry)
		return
	}
	entry.Command, entry.Tool, entry.Args, entry.Risk = p.command, p.call.Tool, argsJSON(p.call.Args), string(p.call.Risk)
	entry = p.stamp(entry)

	if p.state != "" {
		b.answer(ctx, q.ID, fmt.Sprintf("This was already %s.", p.state))
		entry.Decision, entry.Error = DecisionRefused, "already "+string(p.state)
		_ = b.record(entry)
		return
	}
	// Bound to the person who asked, in the chat and on the message it was
	// proposed in. Another allowed user is refused too: an approval is the
	// asker's decision to make, not anyone's who can see the button.
	if user != p.userID || chatID != p.chatID || messageID != p.messageID {
		b.answer(ctx, q.ID, "Only the person who asked can answer this.")
		entry.Decision = DecisionRefused
		entry.Error = fmt.Sprintf("approval belongs to user %d in chat %d", p.userID, p.chatID)
		_ = b.record(entry)
		return
	}
	if !b.now().Before(p.expires) {
		b.expire(ctx, p, fmt.Sprintf("Expired after %s without an answer. Nothing was run.", humanDuration(b.ttl)), "")
		b.answer(ctx, q.ID, "This expired. Nothing was run.")
		return
	}

	switch action {
	case actionDecline:
		p.state = DecisionDeclined
		b.settle(ctx, p, b.proposalText(p)+"\n\n🚫 "+esc("Declined by ")+bold(displayName(&q.From))+esc(". Nothing was run."))
		b.answer(ctx, q.ID, "Declined.")
		entry.Decision = DecisionDeclined
		_ = b.record(entry)
		b.noteOutcome(p, "was declined by the user and did not run", nil)
		return
	case actionApprove:
		if p.stage != 1 {
			b.answer(ctx, q.ID, "Press Confirm to run it, or Decline.")
			entry.Decision, entry.Error = DecisionRefused, "approved once already; waiting for Confirm"
			_ = b.record(entry)
			return
		}
		if p.call.Risk == capability.RiskDestructive {
			b.firstConfirmation(ctx, q, p, entry)
			return
		}
	case actionConfirm:
		if p.stage != 2 {
			b.answer(ctx, q.ID, "Approve it first.")
			entry.Decision, entry.Error = DecisionRefused, "confirm before approve"
			_ = b.record(entry)
			return
		}
	}

	// Written before it runs: if the record cannot be made, it does not run,
	// and the proposal keeps waiting for when it can.
	before := entry
	before.Decision, before.Result = DecisionApproved, "running"
	if err := b.recordSynced(before); err != nil {
		b.answer(ctx, q.ID, "Not run: the audit log cannot be written.")
		b.reply(ctx, p.chatID, "⚠️ Not run: "+auditDown+". The proposal is still waiting. ("+err.Error()+")")
		return
	}
	// Used before it runs, so a press that arrives while it is running finds
	// it answered.
	p.state = DecisionApproved
	b.answer(ctx, q.ID, "Running "+p.call.Tool+".")
	entry.Decision = DecisionApproved
	defer func() {
		// A call that panics is recorded as an error by handleSafely, which
		// cannot see the proposal. Its buttons would stay on, answering
		// "already approved" to a call nobody knows the outcome of.
		if r := recover(); r != nil {
			b.settle(ctx, p, b.proposalText(p)+"\n\n❌ "+esc("Approved by ")+bold(displayName(&q.From))+
				esc(", and it stopped with an internal error. It may have partly run; check before trying again."))
			panic(r)
		}
	}()
	result, err := b.tools.Execute(p.call)
	if err != nil {
		text := mcp.ErrorText(err)
		b.settle(ctx, p, b.proposalText(p)+"\n\n👍 "+esc("Approved by ")+bold(displayName(&q.From))+esc(".")+"\n"+outcomeText(p.call.Tool, nil, err))
		entry.Error = text
		_ = b.record(entry)
		b.noteOutcome(p, "was approved by the user and failed: "+text, nil)
		return
	}
	b.settle(ctx, p, b.proposalText(p)+"\n\n👍 "+esc("Approved by ")+bold(displayName(&q.From))+esc(".")+"\n"+outcomeText(p.call.Tool, result, nil))
	entry.Result = strings.Join(strings.Fields(jsonText(result)), " ")
	_ = b.record(entry)
	b.noteOutcome(p, "was approved by the user and ran", result)
}

// firstConfirmation moves a destructive proposal to its second step. The
// stage only advances once the message shows the Confirm button: if the
// edit fails, the message still carries Approve and Decline and both still
// work, rather than a stage that waits for a button nobody can see.
func (b *Bot) firstConfirmation(ctx context.Context, q *tgCallbackQuery, p *approval, entry Entry) {
	first := entry
	first.Decision, first.Result = DecisionApproved, "first of two confirmations"
	if err := b.record(first); err != nil {
		b.answer(ctx, q.ID, "Not run: the audit log cannot be written.")
		b.reply(ctx, p.chatID, "⚠️ Not run: "+auditDown+". The proposal is still waiting. ("+err.Error()+")")
		return
	}
	if err := b.edit(ctx, p, b.secondStep(p), stageTwoKeyboard(p.id)); err != nil {
		b.answer(ctx, q.ID, "Could not show the confirmation, so nothing changed. Press Approve again.")
		entry.Decision, entry.Error = DecisionRefused, "the confirmation could not be shown"
		_ = b.record(entry)
		return
	}
	p.stage = 2
	b.answer(ctx, q.ID, "Destructive: press Confirm to run it.")
}

// expire ends a waiting approval. The caller holds the lock.
func (b *Bot) expire(ctx context.Context, p *approval, outcome, why string) {
	p.state = DecisionExpired
	_ = b.edit(ctx, p, b.proposalText(p)+"\n\n⌛ "+esc(outcome), nil)
	_ = b.record(p.stamp(Entry{UserID: p.userID, ChatID: p.chatID, Command: p.command, Tool: p.call.Tool,
		Args: argsJSON(p.call.Args), Risk: string(p.call.Risk), Decision: DecisionExpired, Approval: p.id, Error: why}))
	b.noteOutcome(p, "expired without an answer and did not run", nil)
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
			b.expire(ctx, p, fmt.Sprintf("Expired after %s without an answer. Nothing was run.", humanDuration(b.ttl)), "")
		}
		if p.state != "" && now.Sub(p.created) > 2*b.ttl {
			delete(b.approvals.m, id)
		}
	}
}

// expirePending ends every proposal still waiting when the chat stops. A
// restart forgets them anyway; this makes the buttons say so instead of
// answering "nothing is waiting" to a press that looked live. Best effort,
// on a short deadline: stopping should not wait on Telegram.
func (b *Bot) expirePending() {
	ctx, cancel := context.WithTimeout(context.Background(), stopBudget)
	defer cancel()
	b.approvals.mu.Lock()
	defer b.approvals.mu.Unlock()
	for _, p := range b.approvals.m {
		if p.state == "" {
			b.expire(ctx, p, "Expired: the chat stopped before this was answered. Nothing was run.", "the chat stopped")
		}
	}
}
