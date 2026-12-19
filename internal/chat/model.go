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

	"github.com/Higangssh/homebutler/internal/capability"
)

// The provider names chat.model.provider takes. They are what the audit log
// records as provider, alongside the model ID.
const (
	ProviderAnthropic        = "anthropic"
	ProviderOpenAI           = "openai"
	ProviderOpenAICompatible = "openai-compatible"
)

// ModelOptions is the model that answers messages that are not commands.
type ModelOptions struct {
	Provider string
	Model    string
	// APIKey is sent in a header to BaseURL and nowhere else: not to the
	// log, the audit file, the chat, or an error.
	APIKey  string
	BaseURL string
	// Local is whether the endpoint is on hardware the operator controls.
	// A model that is not local is never offered a tool that returns raw
	// container logs, and log fields are taken out of what it is sent.
	Local bool
}

const (
	defaultAnthropicURL = "https://api.anthropic.com"
	defaultOpenAIURL    = "https://api.openai.com/v1"
	anthropicVersion    = "2023-06-01"

	// modelMaxTokens is what one reply may spend, thinking included on a
	// model that thinks. A phone answer is short; the rest is headroom.
	modelMaxTokens = 8192
	// modelRequestTimeout bounds one request; the turn has its own budget.
	modelRequestTimeout = 90 * time.Second
	// modelMaxResponse bounds what is read from one answer.
	modelMaxResponse = 4 << 20
	// modelRetries is how many times one Anthropic request is sent again
	// after the API said it was busy, on top of the first try.
	modelRetries = 2
	// maxModelRetryAfter is the longest wait before a retry. Longer than that,
	// the answer would come after the person stopped waiting for it.
	maxModelRetryAfter = 20 * time.Second
)

// retryBackoff is the wait before the first retry when the API names none,
// doubled before the second. retryMinRoom is what must be left of the
// caller's deadline once the wait is over, or the retry is not made: a
// request sent with less than that left would be cut off before it could
// answer, and the caller is better told now. Variables so tests can shorten
// them.
var (
	retryBackoff = time.Second
	retryMinRoom = 5 * time.Second
)

// modelCall is one tool call a model asked for. bad is set when its
// arguments were not a JSON object, which is answered as an error without
// reaching the gate.
type modelCall struct {
	id   string
	name string
	args map[string]any
	bad  string
}

// modelReply is one answer from a model. message is the answer in the
// provider's own shape, appended to the conversation as it came, so that
// anything the provider needs back unchanged (Anthropic's thinking blocks)
// goes back unchanged.
type modelReply struct {
	message json.RawMessage
	text    string
	calls   []modelCall
	tokens  int
	// stop is the provider's reason, kept for the two that change what the
	// answer means: a refusal, and an answer cut at max tokens.
	refused bool
	cut     bool
}

// toolOutcome is what a tool call came to, as the model is told.
type toolOutcome struct {
	id      string
	content string
	isError bool
}

// provider speaks one model API. Each conversation is kept in the shape its
// provider reads, so nothing is translated twice.
type provider interface {
	// complete asks for the next answer. With tools false the model is
	// asked to answer in words; any call it makes anyway is not run.
	complete(ctx context.Context, system string, tools []capability.Definition, msgs []json.RawMessage, allowTools bool) (modelReply, error)
	userText(text string) json.RawMessage
	results(outcomes []toolOutcome) []json.RawMessage
	// remembered is an answer as the conversation keeps it for the
	// messages after, once the message it answered is done.
	remembered(answer json.RawMessage) json.RawMessage
}

func newProvider(o ModelOptions) (provider, error) {
	h := modelHTTP{provider: o.Provider, key: o.APIKey, http: noRedirects(modelRequestTimeout)}
	switch o.Provider {
	case ProviderAnthropic:
		h.base = strings.TrimRight(o.baseURL(), "/")
		return &anthropicProvider{h: h, model: o.Model}, nil
	case ProviderOpenAI, ProviderOpenAICompatible:
		h.base = strings.TrimRight(o.baseURL(), "/")
		return &openAIProvider{h: h, model: o.Model, compatible: o.Provider == ProviderOpenAICompatible}, nil
	}
	return nil, fmt.Errorf("unknown model provider %q", o.Provider)
}

// noRedirects is a client that answers a redirect with the redirect itself.
// Whether a model is local decides what it may be sent, and that decision is
// about base_url: a redirect would carry the key and the conversation to an
// address nobody configured, local or not.
func noRedirects(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// baseURL is the address a model's requests go to, with its default.
func (o ModelOptions) baseURL() string {
	switch o.Provider {
	case ProviderAnthropic:
		return orDefault(o.BaseURL, defaultAnthropicURL)
	case ProviderOpenAI:
		return orDefault(o.BaseURL, defaultOpenAIURL)
	}
	return o.BaseURL
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// modelError is a model API that answered with an error: its status, and
// its error code when the code is one of knownErrorCodes. Nothing else of
// the body is kept. A provider's message can repeat the key, whole or in
// part, with or without a prefix, and no redaction rule catches every way
// of doing that; a code from a fixed list cannot carry it.
type modelError struct {
	Provider string
	Status   int
	Kind     string
	// History is whether a 400 was about the conversation the request
	// carried, which every later request resends until /new. That is all
	// that is read from the body's message; the message is not kept.
	History bool
	// retryAfter is the response's retry-after, or 0. shouldRetry is its
	// x-should-retry: "true", "false", or "" when it sent none.
	retryAfter  time.Duration
	shouldRetry string
}

// errorBody is what is read from an error's body: the codes it names,
// known or not, and whether it is about the conversation history.
type errorBody struct {
	codes   []string
	history bool
}

// knownErrorCodes are the error types and codes the Anthropic and OpenAI
// APIs document. Anything else a body says is dropped.
var knownErrorCodes = map[string]bool{
	// Anthropic error types.
	"invalid_request_error": true, "authentication_error": true, "permission_error": true,
	"not_found_error": true, "request_too_large": true, "rate_limit_error": true,
	"api_error": true, "overloaded_error": true, "billing_error": true, "timeout_error": true,
	// OpenAI error types and codes.
	"invalid_api_key": true, "insufficient_quota": true, "rate_limit_exceeded": true,
	"model_not_found": true, "context_length_exceeded": true, "server_error": true,
	"invalid_organization": true, "unsupported_country_region_territory": true,
}

func (e *modelError) Error() string {
	s := fmt.Sprintf("%s answered %d", e.Provider, e.Status)
	if e.Kind != "" {
		s += " (" + e.Kind + ")"
	}
	return s
}

// modelHTTP is the part both APIs share: a JSON POST with a key in a header,
// and errors that cannot carry the key or the full address.
type modelHTTP struct {
	provider string
	base     string
	key      string
	http     *http.Client
}

func (h modelHTTP) post(ctx context.Context, path string, headers map[string]string, body any, out any, readError func([]byte) errorBody) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("%s: %w", h.provider, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.base+path, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("%s: base_url is not a URL that can be asked", h.provider)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := h.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Rebuilt from the host alone: a url.Error carries the whole
		// address, which may have a key in its query or userinfo.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			var netErr interface{ Timeout() bool }
			if errors.As(urlErr.Err, &netErr) && netErr.Timeout() {
				return fmt.Errorf("%s at %s did not answer in time", h.provider, safeHost(h.base))
			}
		}
		return fmt.Errorf("could not reach %s at %s", h.provider, safeHost(h.base))
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()
	data, err := io.ReadAll(io.LimitReader(resp.Body, modelMaxResponse))
	if err != nil {
		return fmt.Errorf("%s: the answer could not be read", h.provider)
	}
	if resp.StatusCode/100 == 3 {
		return fmt.Errorf("%s at %s answered with a redirect (%d), which homebutler does not follow; set base_url to the address it answers at",
			h.provider, safeHost(h.base), resp.StatusCode)
	}
	if resp.StatusCode/100 != 2 {
		read := readError(data)
		e := &modelError{
			Provider:    h.provider,
			Status:      resp.StatusCode,
			History:     read.history,
			retryAfter:  parseRetryAfter(resp.Header.Get("retry-after"), time.Now()),
			shouldRetry: strings.ToLower(strings.TrimSpace(resp.Header.Get("x-should-retry"))),
		}
		for _, code := range read.codes {
			if knownErrorCodes[code] {
				e.Kind = code
				break
			}
		}
		return e
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s answered with something that is not its API's JSON", h.provider)
	}
	return nil
}

// The Anthropic Messages API.

type anthropicProvider struct {
	h     modelHTTP
	model string
}

type anthropicBlock struct {
	Type  string          `json:"type"`
	Text  string          `json:"text,omitempty"`
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
}

type anthropicResponse struct {
	Content    []json.RawMessage `json:"content"`
	StopReason string            `json:"stop_reason"`
	Usage      struct {
		// InputTokens is only what was neither read from the cache nor
		// written to it; the three together are what the model read.
		InputTokens              int `json:"input_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
		OutputTokens             int `json:"output_tokens"`
	} `json:"usage"`
}

type anthropicTool struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	InputSchema capability.Schema `json:"input_schema"`
}

// cacheControl marks the end of a prefix the API caches for five minutes.
var cacheControl = map[string]string{"type": "ephemeral"}

func (p *anthropicProvider) complete(ctx context.Context, system string, tools []capability.Definition, msgs []json.RawMessage, allowTools bool) (modelReply, error) {
	defs := make([]anthropicTool, 0, len(tools))
	for _, t := range tools {
		defs = append(defs, anthropicTool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema})
	}
	sys := map[string]any{"type": "text", "text": system}
	body := map[string]any{
		"model":      p.model,
		"max_tokens": modelMaxTokens,
		"system":     []map[string]any{sys},
		"messages":   msgs,
	}
	// A request with no tools to offer, such as wording an alert, leaves
	// both keys out: neither API takes a tool_choice without tools.
	if len(defs) > 0 {
		// Two cache breakpoints. The first, on the system prompt, caches
		// it and the tools before it, which are the same on every request
		// of every turn and were most of what each one sent. The second,
		// on the last message, caches the conversation so far, which the
		// next request of the turn sends again after a tool call. Wording
		// an alert has no tools and is one request: a cache it never
		// reads would only cost more to write, so it sets neither.
		// A prefix shorter than the model's minimum is not cached, and
		// that is not an error.
		sys["cache_control"] = cacheControl
		body["tools"] = defs
		if allowTools {
			body["messages"] = cachedThrough(msgs)
		} else {
			// The tools stay defined, because the conversation already
			// holds tool_use blocks and the API refuses those without them.
			// A change of tool_choice voids the cached messages, though not
			// the tools and system prompt, and this is the turn's last
			// request: a messages cache written here would not be read.
			body["tool_choice"] = map[string]string{"type": "none"}
		}
	}
	var r anthropicResponse
	headers := map[string]string{
		"x-api-key":         p.h.key,
		"anthropic-version": anthropicVersion,
	}
	for attempt := 0; ; attempt++ {
		err := p.h.post(ctx, "/v1/messages", headers, body, &r, readAnthropicError)
		if err == nil {
			break
		}
		wait, ok := retryWait(ctx, err, attempt)
		if !ok {
			return modelReply{}, err
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return modelReply{}, err
		}
	}
	content, _ := json.Marshal(r.Content)
	if r.Content == nil {
		content = []byte("[]")
	}
	msg, _ := json.Marshal(map[string]json.RawMessage{"role": json.RawMessage(`"assistant"`), "content": content})
	reply := modelReply{
		message: msg,
		tokens: r.Usage.InputTokens + r.Usage.CacheCreationInputTokens + r.Usage.CacheReadInputTokens +
			r.Usage.OutputTokens,
		refused: r.StopReason == "refusal",
		cut:     r.StopReason == "max_tokens",
	}
	var texts []string
	for _, raw := range r.Content {
		var b anthropicBlock
		if json.Unmarshal(raw, &b) != nil {
			continue
		}
		switch b.Type {
		case "text":
			texts = append(texts, b.Text)
		case "tool_use":
			c := modelCall{id: b.ID, name: b.Name}
			if err := json.Unmarshal(b.Input, &c.args); err != nil || c.args == nil {
				c.bad = "the arguments are not a JSON object"
			}
			reply.calls = append(reply.calls, c)
		}
	}
	reply.text = strings.TrimSpace(strings.Join(texts, "\n"))
	return reply, nil
}

// readAnthropicError is the error type a body names, if any, and whether
// it is about the conversation. A 400 about a message in it, such as a
// thinking block whose signature no longer matches, names the message by
// its place first: "messages.3.content.0: ...". A conversation grown past
// the model's context window is refused as "prompt is too long", and a
// shorter one is the cure for that too.
func readAnthropicError(data []byte) errorBody {
	var e struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(data, &e)
	m := e.Error.Message
	return errorBody{
		codes: []string{e.Error.Type},
		history: strings.HasPrefix(m, "messages.") || strings.HasPrefix(m, "messages:") ||
			strings.HasPrefix(m, "prompt is too long"),
	}
}

// retryWait is how long to wait before sending a request again after err,
// and whether to. Only an API that said it is busy is asked again: 529
// overloaded, 500 and 503, and a 429 that says when to come back. A 429
// without retry-after is a spend cap, which fails the same way until it
// resets, and a 400 fails the same way every time. No wait is taken that
// would leave less than retryMinRoom of the caller's deadline.
func retryWait(ctx context.Context, err error, attempt int) (time.Duration, bool) {
	var me *modelError
	if attempt >= modelRetries || !errors.As(err, &me) || me.shouldRetry == "false" {
		return 0, false
	}
	switch me.Status {
	case 529, http.StatusInternalServerError, http.StatusServiceUnavailable:
	case http.StatusTooManyRequests:
		if me.retryAfter <= 0 {
			return 0, false
		}
	default:
		return 0, false
	}
	wait := retryBackoff << attempt
	if me.retryAfter > 0 {
		wait = me.retryAfter
	}
	if wait > maxModelRetryAfter {
		return 0, false
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline)-wait < retryMinRoom {
		return 0, false
	}
	return wait, true
}

// parseRetryAfter reads a retry-after header, in seconds or as a date, as
// 0 when it is missing or makes no sense.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.ParseFloat(v, 64); err == nil {
		if secs <= 0 || secs > 24*60*60 {
			return 0
		}
		return time.Duration(secs * float64(time.Second))
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// cachedThrough is msgs with the last block of the last message marked as
// the end of a cached prefix. Only the request carries the mark: the
// conversation is kept without it, so the next request marks its own end.
func cachedThrough(msgs []json.RawMessage) []json.RawMessage {
	if len(msgs) == 0 {
		return msgs
	}
	var msg map[string]json.RawMessage
	var content []map[string]json.RawMessage
	if json.Unmarshal(msgs[len(msgs)-1], &msg) != nil || json.Unmarshal(msg["content"], &content) != nil ||
		len(content) == 0 || content[len(content)-1] == nil {
		return msgs
	}
	content[len(content)-1]["cache_control"], _ = json.Marshal(cacheControl)
	var err error
	if msg["content"], err = json.Marshal(content); err != nil {
		return msgs
	}
	marked, err := json.Marshal(msg)
	if err != nil {
		return msgs
	}
	out := append([]json.RawMessage(nil), msgs[:len(msgs)-1]...)
	return append(out, marked)
}

func (p *anthropicProvider) userText(text string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": text}}})
	return b
}

// results is one user message holding every result, which is what the API
// expects after an answer with several calls in it.
func (p *anthropicProvider) results(outcomes []toolOutcome) []json.RawMessage {
	blocks := make([]map[string]any, 0, len(outcomes))
	for _, o := range outcomes {
		b := map[string]any{"type": "tool_result", "tool_use_id": o.id, "content": o.content}
		if o.isError {
			b["is_error"] = true
		}
		blocks = append(blocks, b)
	}
	msg, _ := json.Marshal(map[string]any{"role": "user", "content": blocks})
	return []json.RawMessage{msg}
}

// remembered leaves out the thinking blocks. Each one's signature is bound
// to everything the conversation held before it, and what is kept is not
// that: a long tool result is remembered shorter than the model read it, and
// the oldest exchanges are forgotten to fit the budget. A block sent back
// after either is refused with a 400, on every message until /new. The API
// takes an earlier answer without its thinking, and the answer itself, its
// words and its calls, is kept as it came.
func (p *anthropicProvider) remembered(answer json.RawMessage) json.RawMessage {
	var msg map[string]json.RawMessage
	var content []json.RawMessage
	if json.Unmarshal(answer, &msg) != nil || json.Unmarshal(msg["content"], &content) != nil {
		return answer
	}
	kept := make([]json.RawMessage, 0, len(content))
	for _, raw := range content {
		var b anthropicBlock
		if json.Unmarshal(raw, &b) == nil && (b.Type == "thinking" || b.Type == "redacted_thinking") {
			continue
		}
		kept = append(kept, raw)
	}
	if len(kept) == len(content) {
		return answer
	}
	msg["content"], _ = json.Marshal(kept)
	out, _ := json.Marshal(msg)
	return out
}

// OpenAI's chat completions API, which Ollama, llama.cpp and vLLM also speak.

type openAIProvider struct {
	h          modelHTTP
	model      string
	compatible bool
}

type openAIToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type openAIResponse struct {
	Choices []struct {
		Message struct {
			Content   *string          `json:"content"`
			Refusal   *string          `json:"refusal"`
			ToolCalls []openAIToolCall `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		TotalTokens int `json:"total_tokens"`
	} `json:"usage"`
}

func (p *openAIProvider) complete(ctx context.Context, system string, tools []capability.Definition, msgs []json.RawMessage, allowTools bool) (modelReply, error) {
	defs := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		defs = append(defs, map[string]any{"type": "function", "function": map[string]any{
			"name": t.Name, "description": t.Description, "parameters": t.InputSchema,
		}})
	}
	sys, _ := json.Marshal(map[string]string{"role": "system", "content": system})
	all := append([]json.RawMessage{sys}, msgs...)
	body := map[string]any{
		"model":    p.model,
		"messages": all,
	}
	if len(defs) > 0 {
		// OpenAI refuses an empty tools list.
		body["tools"] = defs
	}
	if p.compatible {
		// What Ollama, llama.cpp and vLLM read. OpenAI's own reasoning
		// models refuse it for the name below.
		body["max_tokens"] = modelMaxTokens
	} else {
		body["max_completion_tokens"] = modelMaxTokens
	}
	if !allowTools && len(defs) > 0 {
		body["tool_choice"] = "none"
	}
	headers := map[string]string{}
	if p.h.key != "" {
		headers["Authorization"] = "Bearer " + p.h.key
	}
	var r openAIResponse
	if err := p.h.post(ctx, "/chat/completions", headers, body, &r, readOpenAIError); err != nil {
		return modelReply{}, err
	}
	if len(r.Choices) == 0 {
		return modelReply{}, fmt.Errorf("%s answered with no choices", p.h.provider)
	}
	choice := r.Choices[0]
	reply := modelReply{tokens: r.Usage.TotalTokens, cut: choice.FinishReason == "length"}
	if choice.Message.Content != nil {
		reply.text = strings.TrimSpace(*choice.Message.Content)
	}
	if choice.Message.Refusal != nil && *choice.Message.Refusal != "" {
		reply.refused = true
	}
	// Rebuilt rather than kept as it came: the API does not take back
	// every field it sends, and these are all it needs.
	msg := map[string]any{"role": "assistant", "content": reply.text}
	if len(choice.Message.ToolCalls) > 0 {
		msg["tool_calls"] = choice.Message.ToolCalls
	}
	for i, tc := range choice.Message.ToolCalls {
		c := modelCall{id: tc.ID, name: tc.Function.Name}
		if c.id == "" {
			// Some local servers leave it out; the answer still has to be
			// tied to its call.
			c.id = fmt.Sprintf("call_%d", i)
			choice.Message.ToolCalls[i].ID = c.id
		}
		args := strings.TrimSpace(tc.Function.Arguments)
		if args == "" {
			args = "{}"
		}
		if err := json.Unmarshal([]byte(args), &c.args); err != nil || c.args == nil {
			c.bad = "the arguments are not a JSON object"
		}
		reply.calls = append(reply.calls, c)
	}
	reply.message, _ = json.Marshal(msg)
	return reply, nil
}

// readOpenAIError is the code and type a body names, the code first. Any
// 400 counts as about the history: OpenAI and the local servers that speak
// its API do not say so in one way.
func readOpenAIError(data []byte) errorBody {
	var e struct {
		Error struct {
			Type string `json:"type"`
			Code any    `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(data, &e)
	code, _ := e.Error.Code.(string)
	return errorBody{codes: []string{code, e.Error.Type}, history: true}
}

func (p *openAIProvider) userText(text string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"role": "user", "content": text})
	return b
}

// remembered is the answer unchanged: it was rebuilt from the fields the
// API takes back, and nothing in it is bound to what came before.
func (p *openAIProvider) remembered(answer json.RawMessage) json.RawMessage { return answer }

func (p *openAIProvider) results(outcomes []toolOutcome) []json.RawMessage {
	out := make([]json.RawMessage, 0, len(outcomes))
	for _, o := range outcomes {
		content := o.content
		if o.isError {
			content = "Error: " + content
		}
		b, _ := json.Marshal(map[string]string{"role": "tool", "tool_call_id": o.id, "content": content})
		out = append(out, b)
	}
	return out
}
