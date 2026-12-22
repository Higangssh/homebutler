package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultAPIURL is Telegram's Bot API. A self-hosted Bot API server, or a
// test's fake, answers at another base with the same paths.
const DefaultAPIURL = "https://api.telegram.org"

// The Bot API types, cut down to the fields this package reads.

type tgUser struct {
	ID        int64  `json:"id"`
	Username  string `json:"username,omitempty"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
}

// chatPrivate is the only chat type the chat answers in. In a group, every
// member sees the proposals and the output, and most of them are not on the
// list.
const chatPrivate = "private"

type tgChat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type tgMessage struct {
	MessageID int64   `json:"message_id"`
	From      *tgUser `json:"from,omitempty"`
	Chat      tgChat  `json:"chat"`
	Text      string  `json:"text,omitempty"`
}

type tgCallbackQuery struct {
	ID      string     `json:"id"`
	From    tgUser     `json:"from"`
	Message *tgMessage `json:"message,omitempty"`
	Data    string     `json:"data,omitempty"`
}

type tgUpdate struct {
	UpdateID      int64            `json:"update_id"`
	Message       *tgMessage       `json:"message,omitempty"`
	CallbackQuery *tgCallbackQuery `json:"callback_query,omitempty"`
}

type tgButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

type tgKeyboard struct {
	InlineKeyboard [][]tgButton `json:"inline_keyboard"`
}

type tgResponse struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
	Parameters  *struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters,omitempty"`
}

// apiError is a refusal from the Bot API itself, as opposed to a request that
// never reached it. RetryAfter is Telegram asking to be left alone for a while
// after a 429.
type apiError struct {
	Method      string
	Code        int
	Description string
	RetryAfter  time.Duration
	// TokenKey is the config key of the token that was used.
	TokenKey string
}

// chatTokenKey is where the chat's bot token is in the config.
const chatTokenKey = "notify.telegram.bot_token"

func (e *apiError) Error() string {
	msg := fmt.Sprintf("telegram %s: %d %s", e.Method, e.Code, e.Description)
	switch e.Code {
	case http.StatusUnauthorized, http.StatusNotFound:
		msg += " (Telegram does not recognise " + e.TokenKey + ")"
	case http.StatusConflict:
		msg += " (another process is reading this bot's updates, or a webhook is set; only one can)"
	}
	return msg
}

// client speaks the Bot API. The token is in every request path, which is
// the one place it has to be, and nowhere an error can carry it: a transport
// error is rebuilt from the host alone, and every error passes through
// redact on the way out, so a path the first rule misses still cannot print
// it. The watcher's log is journald or a launchd file under an installed
// service, and those get pasted into issues.
type client struct {
	base  string
	token string
	// tokenKey is what an error calls the token.
	tokenKey string
	http     *http.Client
}

func newClient(base, token string, pollTimeout time.Duration) *client {
	if base == "" {
		base = DefaultAPIURL
	}
	return &client{
		base:     strings.TrimRight(base, "/"),
		token:    token,
		tokenKey: chatTokenKey,
		// Longer than a long poll, so the client never gives up on a
		// getUpdates that Telegram is still holding open on purpose.
		http: &http.Client{Timeout: pollTimeout + 15*time.Second},
	}
}

func (c *client) redact(err error) error {
	if err == nil || c.token == "" {
		return err
	}
	if msg := err.Error(); strings.Contains(msg, c.token) {
		return errors.New(strings.ReplaceAll(msg, c.token, "[bot token]"))
	}
	return err
}

func (c *client) call(ctx context.Context, method string, params any, out any) error {
	return c.redact(c.do(ctx, method, params, out))
}

func (c *client) do(ctx context.Context, method string, params any, out any) error {
	body, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("telegram %s: %w", method, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/bot"+c.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("telegram %s: cannot build the request", method)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			return fmt.Errorf("telegram %s: request to %s failed: %w", method, safeHost(urlErr.URL), urlErr.Err)
		}
		return fmt.Errorf("telegram %s: request failed: %w", method, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()

	var r tgResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&r); err != nil {
		return fmt.Errorf("telegram %s: status %d with an answer that is not the Bot API's", method, resp.StatusCode)
	}
	if !r.OK {
		e := &apiError{Method: method, Code: r.ErrorCode, Description: r.Description, TokenKey: c.tokenKey}
		if e.Code == 0 {
			e.Code = resp.StatusCode
		}
		if r.Parameters != nil && r.Parameters.RetryAfter > 0 {
			e.RetryAfter = time.Duration(r.Parameters.RetryAfter) * time.Second
		}
		return e
	}
	if out != nil {
		if err := json.Unmarshal(r.Result, out); err != nil {
			return fmt.Errorf("telegram %s: cannot read the result: %w", method, err)
		}
	}
	return nil
}

// safeHost is the scheme and host of an address, which is all of it that is
// not the token.
func safeHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "the Bot API"
	}
	return u.Scheme + "://" + u.Host
}

// getUpdates returns each update undecoded. One update this package cannot
// read must not make the nine beside it unreadable too, and an update that is
// never read past is delivered again on every poll.
func (c *client) getUpdates(ctx context.Context, offset int64, timeout time.Duration) ([]json.RawMessage, error) {
	var updates []json.RawMessage
	err := c.call(ctx, "getUpdates", map[string]any{
		"offset":          offset,
		"limit":           100,
		"timeout":         int(timeout / time.Second),
		"allowed_updates": []string{"message", "callback_query"},
	}, &updates)
	return updates, err
}

// rawUpdateID reads update_id on its own, so an update whose body does not
// decode can still be stepped past. A number written as a string is read too.
func rawUpdateID(raw json.RawMessage) (int64, bool) {
	var probe struct {
		UpdateID json.RawMessage `json:"update_id"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil || len(probe.UpdateID) == 0 {
		return 0, false
	}
	id, err := strconv.ParseInt(strings.Trim(string(probe.UpdateID), `"`), 10, 64)
	if err != nil {
		return 0, false
	}
	return id, true
}

// getMe is the bot's own username, which says whether /cmd@name is ours.
func (c *client) getMe(ctx context.Context) (string, error) {
	var me tgUser
	if err := c.call(ctx, "getMe", map[string]any{}, &me); err != nil {
		return "", err
	}
	return me.Username, nil
}

// noPreview turns off link previews on every message the chat sends or
// edits. A model's answer, a container name or a log line can hold a URL,
// and Telegram fetching it for a preview would tell that address the chat
// read it, and when.
var noPreview = map[string]bool{"is_disabled": true}

// sendMessage sends markup this package wrote, cut to fit. parse_mode is
// HTML on every message and edit; see html.go for why that is safe.
func (c *client) sendMessage(ctx context.Context, chatID int64, text htmlText, kb *tgKeyboard) (int64, error) {
	params := map[string]any{"chat_id": chatID, "text": string(fitHTML(text)), "parse_mode": "HTML", "link_preview_options": noPreview}
	if kb != nil {
		params["reply_markup"] = kb
	}
	var m tgMessage
	if err := c.call(ctx, "sendMessage", params, &m); err != nil {
		return 0, err
	}
	return m.MessageID, nil
}

// editMessageText replaces a message's text. A nil keyboard removes the
// buttons, which is what an answered proposal needs: a button left on a
// message that can no longer do anything invites a press that will be refused.
func (c *client) editMessageText(ctx context.Context, chatID, messageID int64, text htmlText, kb *tgKeyboard) error {
	params := map[string]any{"chat_id": chatID, "message_id": messageID, "text": string(fitHTML(text)), "parse_mode": "HTML", "link_preview_options": noPreview}
	if kb != nil {
		params["reply_markup"] = kb
	} else {
		params["reply_markup"] = tgKeyboard{InlineKeyboard: [][]tgButton{}}
	}
	return c.call(ctx, "editMessageText", params, nil)
}

func (c *client) answerCallbackQuery(ctx context.Context, id, text string) error {
	params := map[string]any{"callback_query_id": id}
	if text != "" {
		params["text"] = text
	}
	return c.call(ctx, "answerCallbackQuery", params, nil)
}

// sendChatAction shows "typing…" in the chat for five seconds, or until a
// message is sent, whichever comes first.
func (c *client) sendChatAction(ctx context.Context, chatID int64, action string) error {
	return c.call(ctx, "sendChatAction", map[string]any{"chat_id": chatID, "action": action}, nil)
}
