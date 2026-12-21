package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"

	"github.com/Higangssh/homebutler/internal/config"
)

// chatSettings is the chat section as the dashboard shows it. max_risk is
// here to be read, not written: see config.ChatPatch.
type chatSettings struct {
	Enabled      bool    `json:"enabled"`
	AllowedUsers []int64 `json:"allowed_users"`
	// AllowedUsersText is allowed_users again as decimal strings. A browser
	// reads a JSON number above 2^53 rounded, and a Telegram ID can be one,
	// so the dashboard shows these.
	AllowedUsersText []string `json:"allowed_users_text"`
	// MaxRisk is the value in effect, read for a dashboard that shows it
	// and changed only in the config file.
	MaxRisk         string `json:"max_risk"`
	MaxRiskEditable bool   `json:"max_risk_editable"`
	// AuditLog is as written, empty for the default; AuditLogPath is where
	// entries actually go.
	AuditLog     string              `json:"audit_log"`
	AuditLogPath string              `json:"audit_log_path"`
	Model        *chatModelSettings  `json:"model"`
	Digest       *chatDigestSettings `json:"digest"`
	// Problems are what keeps the chat from starting, as config validate
	// reports them.
	Problems []config.Finding `json:"problems"`
}

type chatModelSettings struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// APIKeySet says whether there is a key, never what it is.
	APIKeySet bool   `json:"api_key_set"`
	BaseURL   string `json:"base_url"`
	// Local is as written: null means judged from the address, and IsLocal
	// is what that judgement came to.
	Local   *bool `json:"local"`
	IsLocal bool  `json:"is_local"`
}

type chatDigestSettings struct {
	At string `json:"at"`
}

func chatSettingsOf(cfg *config.Config) chatSettings {
	c := cfg.Chat
	out := chatSettings{
		Enabled:      c.Enabled,
		AllowedUsers: c.AllowedUsers,
		MaxRisk:      string(c.Risk()),
		AuditLog:     c.AuditLog,
		AuditLogPath: c.AuditLogPath(),
		Problems:     cfg.ChatProblems(),
	}
	if out.AllowedUsers == nil {
		out.AllowedUsers = []int64{}
	}
	out.AllowedUsersText = idsText(out.AllowedUsers)
	if out.Problems == nil {
		out.Problems = []config.Finding{}
	}
	if m := c.Model; m != nil {
		out.Model = &chatModelSettings{
			Provider: m.Provider, Model: m.Model, APIKeySet: m.APIKey != "",
			BaseURL: m.BaseURL, Local: m.Local, IsLocal: m.IsLocal(),
		}
	}
	if d := c.Digest; d != nil {
		out.Digest = &chatDigestSettings{At: d.At}
	}
	return out
}

type chatRequest struct {
	Revision     string           `json:"revision"`
	Enabled      *bool            `json:"enabled,omitempty"`
	AllowedUsers *[]int64         `json:"allowed_users,omitempty"`
	AuditLog     *string          `json:"audit_log,omitempty"`
	Model        *chatModelInput  `json:"model,omitempty"`
	Digest       *chatDigestInput `json:"digest,omitempty"`
	// MaxRisk is decoded only to be refused by name. Dropped silently, a
	// request to raise it would be answered "saved".
	MaxRisk json.RawMessage `json:"max_risk,omitempty"`
	// Confirm is needed when the save sends conversations somewhere new,
	// changes whether logs go to the model, or lets a new user in. Only a
	// JSON true counts.
	Confirm bool `json:"confirm,omitempty"`
}

type chatModelInput struct {
	Provider *string      `json:"provider,omitempty"`
	Model    *string      `json:"model,omitempty"`
	APIKey   *secretInput `json:"api_key,omitempty"`
	BaseURL  *string      `json:"base_url,omitempty"`
	// Local is true, false, or null to go back to judging by the address.
	// RawMessage, because a *bool cannot tell null from not sent.
	Local  json.RawMessage `json:"local,omitempty"`
	Remove bool            `json:"remove,omitempty"`
}

type chatDigestInput struct {
	At     *string `json:"at,omitempty"`
	Remove bool    `json:"remove,omitempty"`
}

func (req chatRequest) patch() (*config.ChatPatch, error) {
	if req.MaxRisk != nil {
		return nil, errors.New("chat.max_risk: the highest risk the chat may run is changed in the config file only, not from the dashboard")
	}
	p := &config.ChatPatch{Enabled: req.Enabled, AllowedUsers: req.AllowedUsers, AuditLog: req.AuditLog}
	if m := req.Model; m != nil {
		mp := &config.ChatModelPatch{Provider: m.Provider, Model: m.Model, APIKey: m.APIKey.secret(), BaseURL: m.BaseURL, Remove: m.Remove}
		if m.Local != nil {
			mp.LocalSet = true
			if !bytes.Equal(bytes.TrimSpace(m.Local), []byte("null")) {
				var v bool
				if err := json.Unmarshal(m.Local, &v); err != nil {
					return nil, errors.New("chat.model.local: true, false, or null to judge by the address")
				}
				mp.Local = &v
			}
		}
		p.Model = mp
	}
	if d := req.Digest; d != nil {
		p.Digest = &config.ChatDigestPatch{At: d.At, Remove: d.Remove}
	}
	return p, nil
}

// decodeChat reads a chat request strictly, for the same reason rules are:
// a key that is not understood is refused rather than dropped.
func decodeChat(w http.ResponseWriter, r *http.Request, dst *chatRequest) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxSaveRequest)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "that is larger than a settings change should ever be")
			return false
		}
		writeError(w, http.StatusBadRequest, "could not read the request: "+err.Error())
		return false
	}
	return true
}

// chatConfirmReasons lists what about a chat save needs confirm=true, judged
// against cfg, the file as it is on disk.
//
// Each of these moves something off the machine or lets someone new in: a
// new provider or base_url sends every conversation, and the tool results in
// it, to a different service; local flipping decides whether container logs
// go to the model; and a user added to allowed_users can use the chat up to
// max_risk at once. The same confirm=true a guest shutdown needs, so a form
// cannot do any of it as a side effect of a save about something else.
// Removing a user, or the model, takes nothing away from the machine and
// needs none.
func chatConfirmReasons(cfg *config.Config, p *config.ChatPatch) []string {
	var out []string
	if p.AllowedUsers != nil {
		for _, id := range *p.AllowedUsers {
			if !slices.Contains(cfg.Chat.AllowedUsers, id) {
				out = append(out, fmt.Sprintf("chat.allowed_users: Telegram user %d can then use the chat, up to max_risk %s", id, cfg.Chat.Risk()))
			}
		}
	}

	m := p.Model
	if m == nil || m.Remove {
		return out
	}
	var before config.ChatModelConfig
	if cfg.Chat.Model != nil {
		before = *cfg.Chat.Model
	}
	after := before
	if m.Provider != nil {
		after.Provider = *m.Provider
	}
	if m.BaseURL != nil {
		after.BaseURL = *m.BaseURL
	}
	if m.LocalSet {
		after.Local = m.Local
	}
	if after.Provider != before.Provider {
		out = append(out, fmt.Sprintf("chat.model.provider: conversations would go to %s", describeProvider(after.Provider)))
	}
	if after.BaseURL != before.BaseURL {
		out = append(out, fmt.Sprintf("chat.model.base_url: conversations would go to %s", describeURL(after.BaseURL, after.Provider)))
	}
	if cfg.Chat.Model != nil && before.IsLocal() != after.IsLocal() {
		if after.IsLocal() {
			out = append(out, "chat.model.local: the model would be treated as local, so container logs can be sent to it")
		} else {
			out = append(out, "chat.model.local: the model would be treated as hosted, so it stops being sent container logs")
		}
	}
	return out
}

func describeProvider(p string) string {
	if p == "" {
		return "no provider"
	}
	return p
}

func describeURL(u, provider string) string {
	if u == "" {
		return provider + "'s own API"
	}
	return u
}

func (s *Server) handleSaveChat(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	if !decodeChat(w, r, &req) {
		return
	}
	p, err := req.patch()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	patch := config.Patch{Chat: p}
	if patch.IsEmpty() {
		writeError(w, http.StatusBadRequest, "nothing to change")
		return
	}

	reasons, ok := s.confirmAgainstDisk(w, req.Revision, req.Confirm, func(onDisk *config.Config) []string {
		return chatConfirmReasons(onDisk, p)
	})
	if !ok {
		return
	}
	// The chat runs inside watch start, and on its own as homebutler chat;
	// both read the config when they start.
	if !s.applySave(w, req.Revision, patch, []string{"watch", "chat"}, reasons...) {
		return
	}
	for _, line := range reasons {
		log.Print("config: " + line)
	}
}

// idsText is each ID as a decimal string.
func idsText(ids []int64) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = strconv.FormatInt(id, 10)
	}
	return out
}

func demoChatSettings() chatSettings {
	users := []int64{123456789}
	return chatSettings{
		Enabled:          true,
		AllowedUsers:     users,
		AllowedUsersText: idsText(users),
		MaxRisk:          "read",
		AuditLogPath:     "~/.homebutler/chat/audit.jsonl",
		Model:            &chatModelSettings{Provider: "openai-compatible", Model: "llama3.1:8b", BaseURL: "http://127.0.0.1:11434/v1", IsLocal: true},
		Digest:           &chatDigestSettings{At: "08:00"},
		Problems:         []config.Finding{},
	}
}

func (s *Server) demoSaveChat(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	if !decodeChat(w, r, &req) {
		return
	}
	if req.Revision != demoRevision {
		writeError(w, http.StatusConflict, "the config file changed on disk since this page loaded it; reload before saving")
		return
	}
	p, err := req.patch()
	if err == nil {
		patch := config.Patch{Chat: p}
		if patch.IsEmpty() {
			writeError(w, http.StatusBadRequest, "nothing to change")
			return
		}
		err = patch.Validate()
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// The demo holds to the confirm rule against the settings it shows.
	demo := demoChatSettings()
	shown := &config.Config{Chat: config.ChatConfig{
		AllowedUsers: demo.AllowedUsers,
		Model:        &config.ChatModelConfig{Provider: demo.Model.Provider, Model: demo.Model.Model, BaseURL: demo.Model.BaseURL},
	}}
	reasons := chatConfirmReasons(shown, p)
	if len(reasons) > 0 && !req.Confirm {
		writeConfirmNeeded(w, reasons)
		return
	}
	writeJSON(w, saveResponse{Saved: true, Revision: demoRevision, RestartNeeded: []string{"watch", "chat"}, Notices: reasons})
}
