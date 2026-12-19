package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ChatPatch changes the Telegram chat. A nil field is not written.
//
// max_risk is not here. It is the highest class of tool the chat will offer
// to run, and raising it from a browser would hand whoever holds the
// dashboard token a way to widen what a Telegram message can do on the
// machine; it is changed in the file, where the person doing it is at the
// machine.
type ChatPatch struct {
	Enabled      *bool
	AllowedUsers *[]int64
	// AuditLog is a path; an empty string goes back to the default.
	AuditLog *string
	Model    *ChatModelPatch
	Digest   *ChatDigestPatch
}

// ChatModelPatch changes chat.model. Remove deletes the block, api_key and
// all.
type ChatModelPatch struct {
	Provider *string
	Model    *string
	APIKey   *Secret
	// BaseURL is the API's address; an empty string removes it.
	BaseURL *string
	// LocalSet says Local is being written. Local nil with LocalSet removes
	// the key, which goes back to judging by the address.
	LocalSet bool
	Local    *bool
	Remove   bool
}

// ChatDigestPatch changes chat.digest. Remove deletes the block, and no
// digest is sent.
type ChatDigestPatch struct {
	At     *string
	Remove bool
}

func (p *ChatPatch) isEmpty() bool {
	if p == nil {
		return true
	}
	m, d := p.Model, p.Digest
	modelEmpty := m == nil || (!m.Remove && m.Provider == nil && m.Model == nil && m.APIKey == nil && m.BaseURL == nil && !m.LocalSet)
	digestEmpty := d == nil || (!d.Remove && d.At == nil)
	return p.Enabled == nil && p.AllowedUsers == nil && p.AuditLog == nil && modelEmpty && digestEmpty
}

func (p *ChatPatch) validate() error {
	if p.AllowedUsers != nil {
		for i, id := range *p.AllowedUsers {
			if id <= 0 {
				return fmt.Errorf("chat.allowed_users[%d]: %d is not a Telegram user ID; user IDs are positive, and a negative number is a group's chat ID", i, id)
			}
		}
	}
	if p.AuditLog != nil && *p.AuditLog != "" {
		if err := checkAuditLogPath(*p.AuditLog); err != nil {
			return err
		}
	}
	if m := p.Model; m != nil && !m.Remove {
		if m.Provider != nil {
			switch *m.Provider {
			case ProviderAnthropic, ProviderOpenAI, ProviderOpenAICompatible:
			default:
				return fmt.Errorf(`chat.model.provider: %q is not a provider; use "anthropic", "openai" or "openai-compatible"`, *m.Provider)
			}
		}
		if m.Model != nil && strings.TrimSpace(*m.Model) == "" {
			return errors.New("chat.model.model: a model needs an ID")
		}
		if m.BaseURL != nil && *m.BaseURL != "" {
			u, err := url.Parse(*m.BaseURL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return fmt.Errorf("chat.model.base_url: %q is not an http or https URL", *m.BaseURL)
			}
		}
	}
	if d := p.Digest; d != nil && !d.Remove && d.At != nil {
		if _, _, ok := (ChatDigestConfig{At: *d.At}).DigestTime(); !ok {
			return fmt.Errorf(`chat.digest.at: %q is not a time of day; use HH:MM on a 24-hour clock, such as "08:00"`, *d.At)
		}
	}
	return nil
}

// checkAuditLogPath holds audit_log, when it comes from the dashboard, to a
// .jsonl file inside ~/.homebutler, where the default one lives.
//
// The audit log is appended to with what Telegram users sent — tool
// arguments, error text — by a process that may run as root. Pointed at
// ~/.bashrc, a line holding $(…) in an argument would run at the next login,
// and the dashboard token would have become a way to run a command, which is
// what keeping exec rules out of the dashboard is for. A .jsonl name alone
// still let it write anywhere the process can, so the directory is
// homebutler's own as well.
func checkAuditLogPath(path string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return errors.New("chat.audit_log: the home directory is unknown, so the audit log cannot be placed under ~/.homebutler")
	}
	state := filepath.Join(home, ".homebutler")
	refuse := fmt.Errorf("chat.audit_log: %q has to be a .jsonl file inside ~/.homebutler, such as ~/.homebutler/chat/audit.jsonl", path)

	abs := path
	if strings.HasPrefix(path, "~/") {
		abs = filepath.Join(home, path[2:])
	}
	if !filepath.IsAbs(abs) || strings.ContainsAny(path, "\n\r\x00") || filepath.Ext(abs) != ".jsonl" {
		return refuse
	}
	rel, err := filepath.Rel(state, filepath.Clean(abs))
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return refuse
	}
	return nil
}

// checkChatDestination refuses to send the saved api_key somewhere new.
//
// The key goes to whatever provider and base_url say. Changing either one
// without sending the key again would carry a working key to an address it
// was never given to — an OpenAI key to an "openai-compatible" server on
// somebody's laptop, say — the same move the server password rule refuses.
func checkChatDestination(current []byte, p *ChatPatch) error {
	m := p.Model
	if m == nil || m.Remove || m.APIKey != nil || (m.Provider == nil && m.BaseURL == nil) {
		return nil
	}
	var onDisk Config
	if err := yaml.Unmarshal(current, &onDisk); err != nil {
		return fmt.Errorf("failed to parse config: %w", err)
	}
	was := onDisk.Chat.Model
	if was == nil || was.APIKey == "" {
		return nil
	}
	moved := (m.Provider != nil && *m.Provider != was.Provider) || (m.BaseURL != nil && *m.BaseURL != was.BaseURL)
	if moved {
		return errors.New("chat.model: the saved api_key would be sent to a different provider or address. Send the api_key again with the change, or clear it")
	}
	return nil
}

func chatEdits(p *ChatPatch) ([]edit, []removal) {
	var edits []edit
	var removals []removal
	at := func(keys ...string) []step {
		path := []step{mapKey("chat")}
		for _, k := range keys {
			path = append(path, mapKey(k))
		}
		return path
	}

	if p.Enabled != nil {
		edits = append(edits, edit{path: at("enabled"), value: strconv.FormatBool(*p.Enabled)})
	}
	if p.AllowedUsers != nil {
		// Numbers, written bare: a quoted ID would be a string, and
		// allowed_users holds integers.
		ids := make([]string, len(*p.AllowedUsers))
		for i, id := range *p.AllowedUsers {
			ids[i] = strconv.FormatInt(id, 10)
		}
		edits = append(edits, edit{path: at("allowed_users"), list: ids, isList: true})
	}
	if p.AuditLog != nil {
		if *p.AuditLog == "" {
			removals = append(removals, removal{path: at("audit_log")})
		} else {
			edits = append(edits, edit{path: at("audit_log"), value: quoteIfNeeded(*p.AuditLog)})
		}
	}

	if m := p.Model; m != nil {
		if m.Remove {
			removals = append(removals, removal{path: at("model")})
		} else {
			if m.Provider != nil {
				edits = append(edits, edit{path: at("model", "provider"), value: quoteIfNeeded(*m.Provider)})
			}
			if m.Model != nil {
				edits = append(edits, edit{path: at("model", "model"), value: quoteIfNeeded(*m.Model)})
			}
			// A cleared key is removed rather than written empty: an empty
			// api_key reads as "set to nothing" to someone looking at the
			// file, and validate reports a missing one the same either way.
			if m.APIKey != nil && m.APIKey.clear {
				removals = append(removals, removal{path: at("model", "api_key")})
			} else if value, write := m.APIKey.resolve(); write {
				edits = append(edits, edit{path: at("model", "api_key"), value: quoteIfNeeded(value)})
			}
			if m.BaseURL != nil {
				if *m.BaseURL == "" {
					removals = append(removals, removal{path: at("model", "base_url")})
				} else {
					edits = append(edits, edit{path: at("model", "base_url"), value: quoteIfNeeded(*m.BaseURL)})
				}
			}
			if m.LocalSet {
				if m.Local == nil {
					removals = append(removals, removal{path: at("model", "local")})
				} else {
					edits = append(edits, edit{path: at("model", "local"), value: strconv.FormatBool(*m.Local)})
				}
			}
		}
	}

	if d := p.Digest; d != nil {
		if d.Remove {
			removals = append(removals, removal{path: at("digest")})
		} else if d.At != nil {
			edits = append(edits, edit{path: at("digest", "at"), value: quoteIfNeeded(*d.At)})
		}
	}
	return edits, removals
}
