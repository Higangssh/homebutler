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

func (h modelHTTP) post(ctx context.Context, path string, headers map[string]string, body any, out any, readError func([]byte) []string) error {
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
		e := &modelError{Provider: h.provider, Status: resp.StatusCode}
		for _, code := range readError(data) {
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
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

type anthropicTool struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	InputSchema capability.Schema `json:"input_schema"`
}

func (p *anthropicProvider) complete(ctx context.Context, system string, tools []capability.Definition, msgs []json.RawMessage, allowTools bool) (modelReply, error) {
	defs := make([]anthropicTool, 0, len(tools))
	for _, t := range tools {
		defs = append(defs, anthropicTool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema})
	}
	body := map[string]any{
		"model":      p.model,
		"max_tokens": modelMaxTokens,
		"system":     system,
		"messages":   msgs,
	}
	// A request with no tools to offer, such as wording an alert, leaves
	// both keys out: neither API takes a tool_choice without tools.
	if len(defs) > 0 {
		body["tools"] = defs
		if !allowTools {
			// The tools stay defined, because the conversation already
			// holds tool_use blocks and the API refuses those without them.
			body["tool_choice"] = map[string]string{"type": "none"}
		}
	}
	var r anthropicResponse
	err := p.h.post(ctx, "/v1/messages", map[string]string{
		"x-api-key":         p.h.key,
		"anthropic-version": anthropicVersion,
	}, body, &r, readAnthropicError)
	if err != nil {
		return modelReply{}, err
	}
	content, _ := json.Marshal(r.Content)
	if r.Content == nil {
		content = []byte("[]")
	}
	msg, _ := json.Marshal(map[string]json.RawMessage{"role": json.RawMessage(`"assistant"`), "content": content})
	reply := modelReply{
		message: msg,
		tokens:  r.Usage.InputTokens + r.Usage.OutputTokens,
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

// readAnthropicError is the error type a body names, if any.
func readAnthropicError(data []byte) []string {
	var e struct {
		Error struct {
			Type string `json:"type"`
		} `json:"error"`
	}
	_ = json.Unmarshal(data, &e)
	return []string{e.Error.Type}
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
// that: tool results are remembered shorter than the model read them, and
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

// readOpenAIError is the code and type a body names, the code first.
func readOpenAIError(data []byte) []string {
	var e struct {
		Error struct {
			Type string `json:"type"`
			Code any    `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(data, &e)
	code, _ := e.Error.Code.(string)
	return []string{code, e.Error.Type}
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
