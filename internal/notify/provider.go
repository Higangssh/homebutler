package notify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

type WebhookPayload struct {
	Source       string `json:"source"`
	Name         string `json:"name"`
	Status       string `json:"status"`
	Details      string `json:"details"`
	ActionTaken  string `json:"action_taken"`
	ActionResult string `json:"action_result"`
	Timestamp    string `json:"timestamp"`
	Host         string `json:"host,omitempty"`
	// Late is that this alert could not be sent when it happened.
	Late bool `json:"late,omitempty"`
}

var httpClient = &http.Client{Timeout: 10 * time.Second, Transport: freshConnections()}

// lateTimeout is how long a receiver gets for a late alert, which holds nobody
// up. It is past the minute a reverse proxy waits for an app that is down:
// what comes back then is the proxy's 504, and not a silence that looks like
// a slow receiver's.
var lateTimeout = 90 * time.Second

// freshConnections makes a connection for every request. A kept one can be dead
// after a router restarted, and a request written to it still counts as gone
// out, which is what sendError.taken goes by.
func freshConnections() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableKeepAlives = true
	// lateTimeout is for a slow answer, not for an address nobody is at.
	t.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	return t
}

// sendError is a request that was made and did not succeed.
type sendError struct {
	status int  // what the server answered, 0 when it did not
	taken  bool // it went out whole, and no answer came in time
	text   string
}

func (e *sendError) Error() string { return e.text }

// noAnswer says whether err is that nobody answered, rather than a refusal or
// a config that cannot be used.
func noAnswer(err error) bool {
	var se *sendError
	return errors.As(err, &se) && se.status == 0
}

// ChannelError says which channel failed, so a caller does not have to work it
// out from the message. cmd/alerts.go used to search the text for the channel
// name, and a Discord failure quotes a URL containing "webhook", so one failure
// was reported as two (#177).
type ChannelError struct {
	Channel Channel
	Err     error
	// Kept is that the alert is on disk and is sent later. KeepErr is why it
	// could not be put there. SendAll keeps nothing and sets neither.
	Kept    bool
	KeepErr error
}

func (e *ChannelError) Error() string {
	s := string(e.Channel) + ": " + e.Err.Error()
	switch {
	case e.Kept:
		s += "; kept, and sent once it works"
	case e.KeepErr != nil:
		s += "; it is lost, because it could not be kept: " + e.KeepErr.Error()
	}
	return s
}
func (e *ChannelError) Unwrap() error { return e.Err }

// FailedChannel reports which channel err came from, if it came from one.
func FailedChannel(err error) (Channel, bool) {
	var ce *ChannelError
	if errors.As(err, &ce) {
		return ce.Channel, true
	}
	return "", false
}

// SendAll delivers event through every configured channel and returns one
// error per channel that failed. A channel that is not configured is not a
// failure and says nothing. It keeps nothing: an alert goes through Deliver.
func SendAll(cfg *ProviderConfig, event Event) []error {
	if cfg == nil {
		return nil
	}

	if event.Host == "" {
		event.Host = cfg.hostName()
	}

	var errs []error
	for _, p := range providers {
		if !p.enabled(cfg) {
			continue
		}
		if err := p.send(cfg, event); err != nil {
			errs = append(errs, &ChannelError{Channel: p.channel, Err: err})
		}
	}
	return errs
}

// Priority is how loudly a channel should announce an event. It is derived
// from the event rather than configured per message, so the two servers that
// have a priority concept agree on what "this one matters" means.
type Priority int

const (
	PriorityDefault Priority = iota
	PriorityHigh
)

// priorityFor maps an event to how loudly it should arrive. A rule that
// tripped, a threshold that is critical and a target in a restart loop are what
// someone wants to be woken by; a recovery is not. Only the first was here, and
// it is what notify test sends, so the test was louder than a full disk.
func priorityFor(event Event) Priority {
	switch event.Status {
	case "triggered", "critical", "flapping":
		return PriorityHigh
	}
	return PriorityDefault
}

// onHost goes before what happened, for someone with more than one machine.
func onHost(event Event) string {
	if event.Host == "" {
		return ""
	}
	return event.Host + ": "
}

// htmlEscaper escapes what Telegram's HTML parse mode gives meaning to. A
// container name or a detail line holding <, > or & was markup, or a 400
// from Telegram that lost the message.
var htmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// statusIcon marks how an event stands: red for one that fired, green for
// one that is over, amber for the rest.
func statusIcon(status string) string {
	if isOver(status) {
		return "🟢"
	}
	switch status {
	case "triggered", "critical":
		return "🔴"
	}
	return "⚠️"
}

// isOver says whether a status is that of an event that is over.
func isOver(status string) bool {
	return status == "ok" || status == "recovered" || status == "resolved"
}

// heading is the event's one-line title: the machine, then Title when it has
// one, otherwise its name and status.
func heading(event Event) string { return onHost(event) + what(event) }

// what is what happened, without the machine.
func what(event Event) string {
	if event.Title != "" {
		return event.Title
	}
	return event.Name + " " + event.Status
}

func buildTelegramText(event Event) string {
	esc := htmlEscaper.Replace
	var lines []string
	if event.Title != "" {
		lines = append(lines, statusIcon(event.Status)+" <b>"+esc(heading(event))+"</b>")
	} else {
		lines = append(lines, fmt.Sprintf("%s <b>%s</b> %s", statusIcon(event.Status), esc(onHost(event)+event.Name), esc(event.Status)))
	}
	// With a title, the detail is the terminal's line for the same thing,
	// padded for columns: the title already says it.
	if d := chatDetails(event); d != "" {
		lines = append(lines, esc(d))
	}
	// Only what was done: an event that did nothing has no Action line,
	// rather than an empty one.
	if event.Action != "" {
		lines = append(lines, "→ Action: "+esc(event.Action))
	}
	if event.Result != "" {
		lines = append(lines, "→ Result: "+esc(event.Result))
	}
	lines = append(lines, "⏱️ "+event.Time.Format("2006-01-02 15:04:05"))
	return strings.Join(lines, "\n")
}

// actionLine is "Action: x | Result: y" with whichever of the two is set,
// or "" when neither is.
func actionLine(event Event) string {
	var parts []string
	if event.Action != "" {
		parts = append(parts, "Action: "+event.Action)
	}
	if event.Result != "" {
		parts = append(parts, "Result: "+event.Result)
	}
	return strings.Join(parts, " | ")
}

func sendTelegram(cfg *TelegramConfig, event Event) error {
	text := buildTelegramText(event)

	body := map[string]string{
		"chat_id":    cfg.ChatID,
		"text":       text,
		"parse_mode": "HTML",
	}

	return postJSON(
		fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", cfg.BotToken),
		body, event.Late,
	)
}

func sendSlack(cfg *SlackConfig, event Event) error {
	color := "#ff0000"
	switch event.Result {
	case "success":
		color = "#36a64f"
	case "skipped":
		color = "#e08a00"
	}

	payload := map[string]interface{}{
		"attachments": []map[string]interface{}{
			{
				"color": color,
				"blocks": []map[string]interface{}{
					{
						"type": "section",
						"text": map[string]string{
							"type": "mrkdwn",
							"text": slackText(event),
						},
					},
				},
			},
		},
	}

	return postJSON(cfg.WebhookURL, payload, event.Late)
}

func sendDiscord(cfg *DiscordConfig, event Event) error {
	color := 0xff0000
	switch event.Result {
	case "success":
		color = 0x36a64f
	case "skipped":
		color = 0xe08a00
	}

	payload := map[string]interface{}{
		"embeds": []map[string]interface{}{
			{
				"title":       heading(event),
				"description": chatDetails(event),
				"color":       color,
				"fields":      discordFields(event),
				"footer": map[string]string{
					"text": event.Time.Format("2006-01-02 15:04:05"),
				},
			},
		},
	}

	return postJSON(cfg.WebhookURL, payload, event.Late)
}

func sendWebhook(cfg *WebhookConfig, event Event) error {
	payload := WebhookPayload{
		Source:       event.Source,
		Name:         event.Name,
		Status:       event.Status,
		Details:      event.Details,
		ActionTaken:  event.Action,
		ActionResult: event.Result,
		Timestamp:    event.Time.Format("2006-01-02 15:04:05"),
		Host:         event.Host,
		Late:         event.Late,
	}

	return postJSON(cfg.URL, payload, event.Late)
}

// safeAddress is the part of an address that is not a credential. The host has
// to survive so that "which service is unreachable" stays answerable from the
// log when more than one channel is configured; the path and query must not,
// because that is where every provider keeps its secret. Userinfo goes with
// them — url.URL.Host excludes it.
func safeAddress(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "the configured endpoint"
	}
	return parsed.Scheme + "://" + parsed.Host
}

func postJSON(endpoint string, payload interface{}, late bool) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal payload: %w", err)
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New(requestFailed(err))
	}
	req.Header.Set("Content-Type", "application/json")
	return post(req, late)
}

// post sends a prepared request and reports the outcome without the address:
// the scheme and host survive, and the path, the query and any credential do
// not.
func post(req *http.Request, late bool) error {
	client := *httpClient
	if late {
		client.Timeout = lateTimeout
	}
	var wrote atomic.Bool
	resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
		// A redirect asks for a connection again, and what the first server
		// took is not what the second one did.
		GetConn:      func(string) { wrote.Store(false) },
		WroteRequest: func(info httptrace.WroteRequestInfo) { wrote.Store(info.Err == nil) },
	})))
	if err != nil {
		var urlErr *url.Error
		timeout := errors.As(err, &urlErr) && urlErr.Timeout()
		return &sendError{taken: timeout && wrote.Load(), text: requestFailed(err)}
	}
	defer func() {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}()

	if resp.StatusCode >= 400 {
		return &sendError{status: resp.StatusCode, text: fmt.Sprintf("returned status %d", resp.StatusCode)}
	}
	return nil
}

// requestFailed is err for the log. *url.Error puts the whole request URL in
// its message, and the secret is always in the path or the query: Telegram's
// bot token, a Slack or Discord webhook path, a generic webhook's token
// parameter. This is printed as "→ notify error: ..." by the watcher, which
// under an installed service means journald or the launchd log.
func requestFailed(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return fmt.Sprintf("request to %s failed: %v", safeAddress(urlErr.URL), urlErr.Err)
	}
	return "request failed: " + err.Error()
}

// TestResult is what one channel did when a test message was sent through it.
// The channel comes from the error's type rather than its text, which is the
// distinction #177 drew, and this is the shape both the CLI and the MCP tool
// report so neither has to rebuild it.
type TestResult struct {
	Channel Channel `json:"channel"`
	Sent    bool    `json:"sent"`
	Error   string  `json:"error,omitempty"`
}

// AllSent says whether a test reached every channel.
func AllSent(results []TestResult) bool {
	for _, r := range results {
		if !r.Sent {
			return false
		}
	}
	return true
}

// Test sends event through every enabled channel and reports each one.
//
// A channel that is configured and fails is a result, not an error: the point
// of a test is to find out which ones work, and stopping at the first failure
// would hide the rest.
func Test(cfg *ProviderConfig, event Event) []TestResult {
	failed := map[Channel]error{}
	for _, err := range SendAll(cfg, event) {
		if channel, ok := FailedChannel(err); ok {
			failed[channel] = err
		}
	}

	enabled := cfg.EnabledChannels()
	results := make([]TestResult, 0, len(enabled))
	for _, channel := range enabled {
		result := TestResult{Channel: channel, Sent: true}
		if err := failed[channel]; err != nil {
			result.Sent = false
			// The wrapped cause, not the ChannelError: the channel is already
			// a field, and repeating it in the message reads as two failures.
			result.Error = errors.Unwrap(err).Error()
		}
		results = append(results, result)
	}
	return results
}

func slackText(event Event) string {
	lines := []string{fmt.Sprintf("*%s* %s", onHost(event)+event.Name, event.Status)}
	if event.Title != "" {
		lines[0] = statusIcon(event.Status) + " *" + heading(event) + "*"
	}
	if d := chatDetails(event); d != "" {
		lines = append(lines, d)
	}
	if a := actionLine(event); a != "" {
		lines = append(lines, "> "+a)
	}
	lines = append(lines, "_"+event.Time.Format("2006-01-02 15:04:05")+"_")
	return strings.Join(lines, "\n")
}

// discordFields are the Action and Result fields that have a value. Discord
// refuses an embed field with an empty one.
func discordFields(event Event) []map[string]interface{} {
	fields := []map[string]interface{}{}
	if event.Action != "" {
		fields = append(fields, map[string]interface{}{"name": "Action", "value": event.Action, "inline": true})
	}
	if event.Result != "" {
		fields = append(fields, map[string]interface{}{"name": "Result", "value": event.Result, "inline": true})
	}
	return fields
}

// chatDetails is the detail a chat app shows under the heading: what is
// written for a person when there is any. Otherwise none when the event has a
// title, which says the same thing without the terminal's padding. The webhook
// payload keeps Details as it always was.
func chatDetails(event Event) string {
	if event.Plain != "" {
		return event.Plain
	}
	if event.Title != "" {
		return ""
	}
	return event.Details
}
