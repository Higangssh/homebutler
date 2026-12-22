package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/ledger"
)

// This file is the server when it has to ask the owner before it runs a call.
// The answer can take minutes and most clients give up on a call after one, so
// a call is held for a while, told that it is waiting, and made again. Without
// SetApprover none of it is used.

const (
	// holdFor is how long one request is held before it is told to call
	// again. The MCP TypeScript SDK gives up after 60 seconds.
	holdFor = 45 * time.Second
	// keepFor is how long an outcome nobody was there to hear is kept, and
	// how long the owner is told that the same call ran a moment ago.
	keepFor = 10 * time.Minute
)

// Approver asks the owner whether a call may run.
type Approver interface {
	// Ask returns the owner's approval, or an error when the call must not
	// run: a *NotApproved, or any other, which counts as ApprovalUnavailable.
	// It returns soon after ctx ends. It is called from several goroutines.
	Ask(ctx context.Context, q ApprovalQuestion) (Approval, error)
}

// Approval is one approved call.
type Approval interface {
	// Start returns the call to run, once, and not when the answer is too old.
	Start() (Call, error)
	// Finished tells the owner how it ended. It is called once for every
	// Approval, also for one that was never started. status is the result's
	// own, or empty.
	Finished(status string, err error)
}

// ApprovalQuestion is one call to ask about.
type ApprovalQuestion struct {
	// Call has been through CheckStrict.
	Call Call
	// Client is what the MCP client calls itself.
	Client string
	// RunsOn is the server the call goes to, and empty for this one.
	RunsOn string
	// RanAt is when the same call last ran, if that was a moment ago.
	RanAt time.Time
	// Demo says that nothing real will change.
	Demo bool
	// Opened is called, before Ask returns, once the owner has the question,
	// with the time until which they can answer it.
	Opened func(until time.Time)
}

// ApprovalStatus is what became of a call the owner has to approve.
type ApprovalStatus string

const (
	ApprovalApproved ApprovalStatus = "approved"
	// ApprovalWaiting and ApprovalRunning are not the end of it: the same
	// call made again waits for that.
	ApprovalWaiting  ApprovalStatus = "waiting"
	ApprovalRunning  ApprovalStatus = "running"
	ApprovalDeclined ApprovalStatus = "declined"
	ApprovalExpired  ApprovalStatus = "expired"
	// ApprovalBusy is that nobody was asked, because of another question or
	// too many before it.
	ApprovalBusy ApprovalStatus = "busy"
	// ApprovalUnavailable is that the owner could not be asked, or that their
	// answer could not be used.
	ApprovalUnavailable ApprovalStatus = "unavailable"
)

// ApprovalStatuses is every status, those that are not the end of it first.
func ApprovalStatuses() []ApprovalStatus {
	return []ApprovalStatus{ApprovalWaiting, ApprovalRunning, ApprovalApproved, ApprovalDeclined, ApprovalExpired, ApprovalBusy, ApprovalUnavailable}
}

// NotApproved is why a call must not run.
type NotApproved struct {
	Status ApprovalStatus
	// Reason completes "the owner has to approve it first, and ...", and
	// for ApprovalBusy "not asked: ...". The agent is told it.
	Reason string
	// Until is when questions are asked again, if that is known.
	Until time.Time
}

func (n *NotApproved) Error() string { return "not run: " + string(n.Status) + ": " + n.Reason }

// approvalMeta is in the _meta of every result of a call that had to be
// approved, for a program that reads it. A model is shown the text alone.
type approvalMeta struct {
	Status    ApprovalStatus `json:"status"`
	ExpiresAt string         `json:"expires_at,omitempty"`
}

// SetApprover makes Run ask before every call of minRisk or above.
func (s *Server) SetApprover(a Approver, minRisk capability.Risk) error {
	if a == nil {
		return errors.New("there is nobody to ask for approval")
	}
	if minRisk != capability.RiskWrite && minRisk != capability.RiskDestructive {
		return fmt.Errorf("approval can be asked for write or destructive tools, not %q", minRisk)
	}
	s.approver, s.askFrom = a, minRisk
	return nil
}

// asks is whether the owner has to approve a prepared call. watch_check only
// looks for restarts, and the ledger leaves it out for the same reason.
func (s *Server) asks(call Call) bool {
	return s.approver != nil && call.Tool != "watch_check" && rankOf(call.Risk) >= rankOf(s.askFrom)
}

// neverSaves is whether report is kept from saving because it would otherwise
// be asked about. A question for every report teaches people to press Approve
// without reading, and one that saves unasked lets an agent replace every
// snapshot that a change is judged against.
func (s *Server) neverSaves(name string, risk capability.Risk) bool {
	return name == "report" && s.asks(Call{Tool: name, Risk: risk})
}

const (
	reportNeverSaves = "Generate a butler-style health report with snapshot comparison, warnings, notable changes, and suggested actions. This server asks the owner before it changes anything, so it never saves a snapshot: it compares against the last one saved, by cron or by hand, and no_save and keep are ignored"
	asksFirst        = ". Asks the owner on their phone first"
)

// approvalLoop is Run for a server that asks. One goroutine owns everything
// here and all writing. The others read stdin, ask, and run one call at a time,
// and hand what they have to it as a function to call.
type approvalLoop struct {
	s      *Server
	events chan func()
	over   chan struct{} // closed when nobody takes events any more
	// ctx ends when an answer would no longer count.
	ctx      context.Context
	withdraw context.CancelFunc

	questions []*question
	asking    int // Ask calls that have not returned
	ran       map[questionKey]time.Time

	// approved runs before others: the owner has just said now.
	approved, others []*job
	running          *job
	settling         sync.WaitGroup // Finished calls

	// closed is that no question can be answered any more. stopped is that
	// nothing else should be done either, for the reason in err.
	closed, stopped bool
	err             error
}

// questionKey is what makes two calls the same one.
type questionKey struct{ client, tool, args string }

// question is a call from when it is asked about until somebody was told how
// it ended.
type question struct {
	key  questionKey
	call Call
	held []held
	// until is when the owner can no longer answer, and zero until they have
	// the question.
	until time.Time
	// approved is that the owner said yes, and running that it has been its
	// turn since.
	approved, running bool
	// outcome is kept from ended on when nobody was waiting for it.
	outcome *toolsCallResult
	ended   time.Time
}

// held is a request that waits for a question.
type held struct {
	id    json.RawMessage
	until time.Time
}

// job is a call to run on a server of its own, because the loop goes on
// changing s for each request. It is for a question or for the request id.
type job struct {
	server   Server
	call     Call
	id       json.RawMessage
	question *question
	approval Approval
}

func (s *Server) runAsking() error {
	l := &approvalLoop{s: s, events: make(chan func()), over: make(chan struct{}), ran: map[questionKey]time.Time{}}
	l.ctx, l.withdraw = context.WithCancel(context.Background())
	defer l.withdraw()
	out := &failingWriter{Writer: s.out}
	s.loop, s.out = l, out
	defer func() { s.loop, s.out = nil, out.Writer }()

	// A client that has finished may send a signal instead of closing stdin,
	// and then the question has to be taken off the phone and a run has to end.
	signals, letGo := stopSignals()
	defer letGo()
	lines, readErr := l.readLines(s.in)

	for {
		// Before the next call is started, which must not be after a signal.
		select {
		case <-signals:
			l.stop(backup.ErrInterrupted)
		default:
		}
		if out.err != nil {
			l.stop(out.err) // nobody hears the answers
		}
		l.startNext()
		if l.done() {
			break
		}
		if l.stopped {
			lines = nil
		}
		select {
		case line, more := <-lines:
			if more {
				s.handleLine(line)
				break
			}
			lines = nil
			l.err = *readErr
			l.close()
		case event := <-l.events:
			event()
		case <-signals:
			l.stop(backup.ErrInterrupted)
		case <-l.nextHeld():
			l.answerHeld()
		}
	}
	close(l.over)
	l.settling.Wait()
	return l.err
}

// stopSignals catches what asks this process to stop, all of it, so that a
// second signal does not cut off what the first one began.
func stopSignals() (<-chan os.Signal, func()) {
	ch := make(chan os.Signal, 1)
	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		if !signal.Ignored(sig) { // asking for it would undo nohup
			signal.Notify(ch, sig)
		}
	}
	// Writing to a client that has gone would otherwise end the process here,
	// in the middle of a run. The write fails instead.
	pipe := make(chan os.Signal, 1)
	signal.Notify(pipe, syscall.SIGPIPE)
	return ch, func() {
		signal.Stop(ch)
		signal.Stop(pipe)
	}
}

// failingWriter remembers that it could not write.
type failingWriter struct {
	io.Writer
	err error
}

func (w *failingWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if err != nil && w.err == nil {
		w.err = err
	}
	return n, err
}

// readLines sends every line and then closes the channel, after which the
// error can be read.
func (l *approvalLoop) readLines(in io.Reader) (<-chan []byte, *error) {
	lines, err := make(chan []byte), new(error)
	go func() {
		defer close(lines)
		scanner := newLineScanner(in)
		for scanner.Scan() {
			select {
			case lines <- bytes.Clone(scanner.Bytes()):
			case <-l.over:
				return
			}
		}
		*err = scanner.Err()
	}()
	return lines, err
}

// post hands event to the loop.
func (l *approvalLoop) post(event func()) {
	select {
	case l.events <- event:
	case <-l.over:
	}
}

// close ends what waits for the owner. What was asked before the client left
// and needs no approval still gets its answer.
func (l *approvalLoop) close() {
	l.closed = true
	l.withdraw()
	for _, j := range l.approved {
		l.notStarted(j.question, j.approval)
	}
	l.approved = nil
}

// stop is close, and leaves everything that has not been started.
func (l *approvalLoop) stop(why error) {
	if l.stopped {
		return
	}
	l.close()
	l.stopped, l.others, l.err = true, nil, why
}

// done is whether Run can return, asked after startNext, which leaves nothing
// waiting when nothing runs. After stop it does not wait for a read.
func (l *approvalLoop) done() bool {
	return l.closed && l.asking == 0 &&
		(l.running == nil || l.stopped && l.running.call.Risk == capability.RiskRead)
}

// call takes a prepared call from the request id.
func (l *approvalLoop) call(id json.RawMessage, call Call) {
	if !l.s.asks(call) {
		l.others = append(l.others, &job{server: *l.s, call: call, id: id})
		return
	}
	if len(id) == 0 || string(id) == "null" {
		// Nobody could be told that it is waiting, or how it ended.
		l.s.writeError(nil, -32600, fmt.Sprintf("%s needs the owner's approval, and a call without an id cannot wait for it", call.Tool))
		return
	}
	call, err := l.s.CheckStrict(call)
	if err != nil {
		l.s.writeResult(id, l.s.callResult(nil, err))
		return
	}
	args, err := json.Marshal(call.Args) // its keys are sorted
	if err != nil {
		l.s.writeResult(id, l.s.callResult(nil, err))
		return
	}
	key := questionKey{l.s.origin.Client, call.Tool, string(args)}

	l.forget()
	i := slices.IndexFunc(l.questions, func(q *question) bool { return q.key == key })
	if i < 0 {
		i = len(l.questions)
		l.ask(&question{key: key, call: call})
	}
	q := l.questions[i]
	if q.outcome != nil {
		l.s.writeResult(id, q.kept())
		l.drop(q)
		return
	}
	q.held = append(q.held, held{id, time.Now().Add(holdFor)})
}

// forget drops what is too old to be told. By the wall clock, because yesterday
// has to be too old on a computer that slept since.
func (l *approvalLoop) forget() {
	now := time.Now().Round(0)
	old := func(t time.Time) bool {
		age := now.Sub(t.Round(0))
		return age < 0 || age >= keepFor
	}
	l.questions = slices.DeleteFunc(l.questions, func(q *question) bool { return q.outcome != nil && old(q.ended) })
	for key, at := range l.ran {
		if old(at) {
			delete(l.ran, key)
		}
	}
}

func (l *approvalLoop) drop(q *question) {
	l.questions = slices.DeleteFunc(l.questions, func(other *question) bool { return other == q })
}

// ask asks the owner about a new question.
func (l *approvalLoop) ask(q *question) {
	l.questions = append(l.questions, q)
	l.asking++
	server := *l.s
	server.origin.ApprovedBy = ledger.ApprovedOnTelegram
	asked := ApprovalQuestion{
		Call: q.call, Client: q.key.client, RunsOn: server.runsOn(q.call), RanAt: l.ran[q.key], Demo: server.demo,
		Opened: func(until time.Time) { l.post(func() { q.until = until }) },
	}
	go func() {
		approval, err := server.approver.Ask(l.ctx, asked)
		l.post(func() {
			l.asking--
			switch {
			case err != nil:
				l.end(q, server.notRun(q.call.Tool, err))
			case approval == nil:
				l.end(q, server.notRun(q.call.Tool, errors.New("there was no answer")))
			case l.closed:
				l.notStarted(q, approval)
			default:
				q.approved = true
				l.approved = append(l.approved, &job{server: server, call: q.call, question: q, approval: approval})
			}
		})
	}()
}

// runsOn is the server a checked call goes to, or empty for this machine.
func (s *Server) runsOn(call Call) string {
	if s.runsHere(call.Args) {
		return ""
	}
	srv := s.cfg.FindServer(stringArg(call.Args, "server"))
	return fmt.Sprintf("%s (%s)", srv.Name, srv.Host)
}

// startNext runs the next call if none is running.
func (l *approvalLoop) startNext() {
	if l.running != nil {
		return
	}
	var j *job
	switch {
	case len(l.approved) > 0:
		j, l.approved = l.approved[0], l.approved[1:]
	case len(l.others) > 0:
		j, l.others = l.others[0], l.others[1:]
	default:
		return
	}
	l.running = j
	if j.question == nil {
		go func() {
			result := j.server.callResult(j.server.Execute(j.call))
			l.post(func() {
				l.running = nil
				l.s.writeResult(j.id, result)
			})
		}()
		return
	}
	j.question.running = true
	began := time.Now()
	go func() {
		// Start is what gives the call to run, and right before it runs: time
		// spent behind another call counts.
		call, err := j.approval.Start()
		if err != nil {
			l.post(func() {
				l.running = nil
				l.finish(j.approval, "", err)
				l.end(j.question, j.server.notRun(j.call.Tool, err))
			})
			return
		}
		answer, err := j.server.Execute(call)
		result := j.server.callResult(answer, err)
		result.Meta.Approval = &approvalMeta{Status: ApprovalApproved}
		l.post(func() {
			l.running = nil
			l.ran[j.question.key] = began
			l.finish(j.approval, statusOf(result), err)
			l.end(j.question, result)
		})
	}()
}

// statusOf is the status field of a result, or empty.
func statusOf(r toolsCallResult) string {
	var result struct {
		Status string `json:"status"`
	}
	if r.IsError || json.Unmarshal([]byte(r.Content[0].Text), &result) != nil {
		return ""
	}
	return result.Status
}

// finish tells the owner how it ended. That talks to Telegram, and nothing
// waits for it but the end of the process.
func (l *approvalLoop) finish(a Approval, status string, err error) {
	l.settling.Go(func() { a.Finished(status, err) })
}

// notStarted is the end of an approval that came too late to be used.
func (l *approvalLoop) notStarted(q *question, a Approval) {
	err := errors.New("the client that asked had gone before it could start")
	l.finish(a, "", err)
	l.end(q, l.s.notRun(q.call.Tool, err))
}

// end gives the outcome to everybody who waits for it, and otherwise keeps it
// for the next one who asks. Not one that says nobody was asked: there it is
// better to ask.
func (l *approvalLoop) end(q *question, outcome toolsCallResult) {
	if len(q.held) == 0 && outcome.Meta.Approval.Status != ApprovalBusy {
		q.outcome, q.ended = &outcome, time.Now()
		return
	}
	for _, h := range q.held {
		l.s.writeResult(h.id, outcome)
	}
	l.drop(q)
}

// cancelled stops holding a request. The question stays open: a client whose
// patience is shorter than the owner's walk to the phone calls again and joins
// it, and what the owner approves is still what they read.
func (l *approvalLoop) cancelled(req *jsonRPCRequest) {
	var params struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(req.Params, &params) != nil {
		return
	}
	for _, q := range l.questions {
		q.held = slices.DeleteFunc(q.held, func(h held) bool { return bytes.Equal(h.id, params.RequestID) })
	}
}

// nextHeld fires when a request has been held for long enough. After close
// nobody can call again, so what is held then waits for the end.
func (l *approvalLoop) nextHeld() <-chan time.Time {
	if l.closed {
		return nil
	}
	var next time.Time
	for _, q := range l.questions {
		for _, h := range q.held {
			if next.IsZero() || h.until.Before(next) {
				next = h.until
			}
		}
	}
	if next.IsZero() {
		return nil
	}
	return time.After(time.Until(next))
}

// answerHeld tells the requests held for long enough how far it is.
func (l *approvalLoop) answerHeld() {
	now := time.Now()
	for _, q := range l.questions {
		q.held = slices.DeleteFunc(q.held, func(h held) bool {
			if now.Before(h.until) {
				return false
			}
			l.s.writeResult(h.id, l.s.unfinished(q))
			return true
		})
	}
}

// The sentences below are read by a model, which does what they say. A model
// that is told only to call again stops after a few times, minutes before the
// owner's time is up, so they say how often.

// unfinished is the answer while a question has no outcome.
func (s *Server) unfinished(q *question) toolsCallResult {
	tool := q.call.Tool
	switch {
	case q.running:
		return s.approvalError(ApprovalRunning, time.Time{}, fmt.Sprintf(
			"The owner approved %s and it is running. Call it again with exactly the same arguments to get its result. That does not run it twice.", tool))
	case q.approved:
		return s.approvalError(ApprovalRunning, time.Time{}, fmt.Sprintf(
			"The owner approved %s and it runs next, after a call that is running now. Call it again with exactly the same arguments to get its result. That does not run it twice.", tool))
	case q.until.IsZero():
		return s.approvalError(ApprovalWaiting, time.Time{}, fmt.Sprintf(
			"Not run yet: %s is waiting for its turn on the owner's phone. Call %s again now with exactly the same arguments to wait for the answer. That does not ask twice.", tool, tool))
	}
	more, times := max(1, int((time.Until(q.until)+holdFor-1)/holdFor)), "times"
	if more == 1 {
		times = "time"
	}
	return s.approvalError(ApprovalWaiting, q.until, fmt.Sprintf(
		"Not run yet: %s is waiting for the owner to answer on their phone, until %s. Call %s again now with exactly the same arguments to wait for the answer, and keep doing that until it changes, up to %d more %s. That does not ask twice. If you stop and this session ends, the question is withdrawn.",
		tool, clockTime(q.until), tool, more, times))
}

// kept is the outcome for a call made after it. A result does not say that it is
// from before, and a model would report a restart of minutes ago as a new one.
// It is told the age and not the time, because it cannot tell how long ago that
// is. The result comes first and as it was, for a program that reads it.
func (q *question) kept() toolsCallResult {
	r := *q.outcome
	if r.Meta.Approval.Status == ApprovalApproved {
		r.Content = append(slices.Clone(r.Content), contentItem{Type: "text", Text: fmt.Sprintf(
			"That result is %s old: %s ran once then, for an earlier identical call that the owner approved. This call did not run it again. Tell the person how long ago it ran. If they want it done again after that, call it again, and the owner is asked again.",
			time.Now().Round(0).Sub(q.ended.Round(0)).Round(time.Second), q.call.Tool)})
	}
	return r
}

// notRun is the answer for a call that err keeps from running.
func (s *Server) notRun(tool string, err error) toolsCallResult {
	var no *NotApproved
	if !errors.As(err, &no) {
		no = &NotApproved{Status: ApprovalUnavailable, Reason: err.Error()}
	}
	reason := strings.TrimSuffix(no.Reason, ".")
	switch no.Status {
	case ApprovalDeclined:
		return s.approvalError(no.Status, time.Time{}, fmt.Sprintf(
			"Not run: the owner declined %s on their phone. Do not try it again or do the same thing another way. Ask them what they want instead.", tool))
	case ApprovalExpired:
		return s.approvalError(no.Status, time.Time{}, fmt.Sprintf(
			"Not run: nobody answered on the owner's phone in time. Tell the owner, and call %s again when they can answer.", tool))
	case ApprovalBusy:
		when := "after it is answered"
		if !no.Until.IsZero() {
			when = "after " + clockTime(no.Until)
		}
		return s.approvalError(no.Status, no.Until, fmt.Sprintf("Not run and not asked: %s. Try again %s.", reason, when))
	}
	return s.approvalError(ApprovalUnavailable, time.Time{}, fmt.Sprintf(
		"Not run: the owner has to approve %s on Telegram first, and %s. Tell the owner. Do not do it another way.", tool, reason))
}

func (s *Server) approvalError(status ApprovalStatus, until time.Time, text string) toolsCallResult {
	r := s.callResult(nil, errors.New(text))
	r.Meta.Approval = &approvalMeta{Status: status}
	if !until.IsZero() {
		r.Meta.Approval.ExpiresAt = until.UTC().Format(time.RFC3339)
	}
	return r
}

// clockTime is t as this computer's clock shows it.
func clockTime(t time.Time) string { return t.Local().Format("15:04 MST") }

// newLineScanner reads requests, one a line.
func newLineScanner(in io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(in)
	// Increase buffer for large messages
	scanner.Buffer(make([]byte, 0, 1024*1024), 1024*1024)
	return scanner
}
