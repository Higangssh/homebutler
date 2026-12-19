package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/Higangssh/homebutler/internal/alerts"
	"github.com/Higangssh/homebutler/internal/config"
	"gopkg.in/yaml.v3"
)

// alertRule is one alerts.rules entry as the dashboard shows it.
//
// A rule that runs a command comes back locked and without its command.
// A dashboard started without a token serves GET /api/config to anyone who
// can reach it, and a command line is where a curl with a token in it ends
// up; the dashboard needs to know the rule is
// there and why it cannot touch it, not what it runs.
type alertRule struct {
	Name       string   `json:"name"`
	Metric     string   `json:"metric"`
	Threshold  float64  `json:"threshold,omitempty"`
	Duration   string   `json:"duration,omitempty"`
	Watch      []string `json:"watch,omitempty"`
	Kind       string   `json:"kind,omitempty"`
	Action     string   `json:"action"`
	Notify     string   `json:"notify,omitempty"`
	Cooldown   string   `json:"cooldown,omitempty"`
	MaxRetries int      `json:"max_retries,omitempty"`
	Locked     bool     `json:"locked,omitempty"`
	LockReason string   `json:"lock_reason,omitempty"`
}

// alertRules says where the rules watch runs come from and whether the
// dashboard can change them.
type alertRules struct {
	// Source is "config" for alerts.rules in the config file, or "legacy"
	// for ~/.homebutler/alerts.yaml, which watch still reads when the config
	// file has neither rules nor a notification channel.
	Source string `json:"source"`
	Path   string `json:"path"`
	// Editable is false for the legacy file: the dashboard does not write it,
	// and writing a rule into the config file would stop it being read.
	Editable bool        `json:"editable"`
	Rules    []alertRule `json:"rules"`
}

func ruleOf(r alerts.Rule, lock config.RuleLock) alertRule {
	out := alertRule{
		Name: r.Name, Metric: r.Metric, Threshold: r.Threshold, Duration: r.Duration,
		Watch: r.Watch, Kind: r.Kind, Action: r.Action, Notify: r.Notify,
		Cooldown: r.Cooldown, MaxRetries: r.MaxRetries,
	}
	if lock.Locked() {
		out.Locked, out.LockReason = true, lock.Reason()
	}
	return out
}

// legacyRulesPath is the file watch falls back to, the way cmd/alerts.go
// looks for it.
func legacyRulesPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".homebutler", "alerts.yaml")
}

// alertRulesOf reads the rules watch will run, from wherever it will read
// them.
func alertRulesOf(cfg *config.Config) alertRules {
	out := alertRules{Source: "config", Path: cfg.Path, Editable: true, Rules: []alertRule{}}

	var fromConfig struct {
		Alerts struct {
			Rules []alerts.Rule `yaml:"rules"`
		} `yaml:"alerts"`
	}
	data, err := os.ReadFile(cfg.Path)
	if err == nil {
		_ = yaml.Unmarshal(data, &fromConfig)
	}

	if len(fromConfig.Alerts.Rules) == 0 && cfg.Notify.IsEmpty() {
		if legacy := legacyRulesPath(); legacy != "" {
			if raw, err := os.ReadFile(legacy); err == nil {
				var file alerts.AlertsConfig
				_ = yaml.Unmarshal(raw, &file)
				out = alertRules{Source: "legacy", Path: legacy, Rules: []alertRule{}}
				for _, r := range file.Rules {
					rule := ruleOf(r, config.RuleLock{})
					rule.Locked = true
					rule.LockReason = "Read from " + legacy + ", which the dashboard does not change. Move the rules into alerts.rules in the config file to edit them here."
					out.Rules = append(out.Rules, rule)
				}
				return out
			}
		}
	}

	locks, err := config.AlertRuleLocks(data)
	if err != nil {
		// alerts.rules is not a plain list, so none of it can be edited
		// safely. Shown, but locked.
		out.Editable = false
	}
	for _, r := range fromConfig.Alerts.Rules {
		lock := locks[r.Name]
		if err != nil {
			lock.Shared = true
		}
		out.Rules = append(out.Rules, ruleOf(r, lock))
	}
	return out
}

type alertRulesRequest struct {
	Revision string           `json:"revision"`
	Rules    []alertRuleInput `json:"rules"`
}

// alertRuleInput is one rule as the dashboard sends it. Exec and Timeout are
// here only to be refused by name: left out, a request carrying them would be
// decoded without them and saved, and the person who sent a command would be
// told it was saved.
type alertRuleInput struct {
	Name       string    `json:"name"`
	Rename     string    `json:"rename,omitempty"`
	Metric     *string   `json:"metric,omitempty"`
	Threshold  *float64  `json:"threshold,omitempty"`
	Duration   *string   `json:"duration,omitempty"`
	Watch      *[]string `json:"watch,omitempty"`
	Kind       *string   `json:"kind,omitempty"`
	Action     *string   `json:"action,omitempty"`
	Notify     *string   `json:"notify,omitempty"`
	Cooldown   *string   `json:"cooldown,omitempty"`
	MaxRetries *int      `json:"max_retries,omitempty"`
	Remove     bool      `json:"remove,omitempty"`

	Exec    *string `json:"exec,omitempty"`
	Timeout *string `json:"timeout,omitempty"`
}

// decodeRules reads a rules request strictly. A key this endpoint does not
// know is refused rather than dropped, so nothing about a rule can be sent
// and then silently not written.
func decodeRules(w http.ResponseWriter, r *http.Request, dst *alertRulesRequest) bool {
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

// rulesPatch turns the request into a patch, refusing exec before anything
// else is looked at.
func (req alertRulesRequest) patch() ([]config.AlertRulePatch, error) {
	out := make([]config.AlertRulePatch, 0, len(req.Rules))
	for _, in := range req.Rules {
		field := fmt.Sprintf("alerts.rules[%s]", in.Name)
		if in.Exec != nil {
			return nil, fmt.Errorf("%s.exec: %w", field, config.ErrExecRule)
		}
		if in.Timeout != nil {
			return nil, fmt.Errorf("%s.timeout: timeout only applies to action: exec, and %w", field, config.ErrExecRule)
		}
		out = append(out, config.AlertRulePatch{
			Name: in.Name, Rename: in.Rename, Metric: in.Metric, Threshold: in.Threshold,
			Duration: in.Duration, Watch: in.Watch, Kind: in.Kind, Action: in.Action,
			Notify: in.Notify, Cooldown: in.Cooldown, MaxRetries: in.MaxRetries, Remove: in.Remove,
		})
	}
	return out, nil
}

func (s *Server) handleSaveAlertRules(w http.ResponseWriter, r *http.Request) {
	var req alertRulesRequest
	if !decodeRules(w, r, &req) {
		return
	}
	if len(req.Rules) == 0 {
		writeError(w, http.StatusBadRequest, "nothing to change")
		return
	}
	rules, err := req.patch()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if current := alertRulesOf(s.config()); current.Source == "legacy" {
		writeError(w, http.StatusBadRequest, "the rules watch runs are in "+current.Path+", and a rule saved into the config file would stop that file being read. Move them into alerts.rules in the config file first.")
		return
	}

	// watch and alerts load rules when they start.
	s.applySave(w, req.Revision, config.Patch{Rules: rules}, []string{"watch", "alerts"})
}

// demoAlertRules has one rule of each kind the form has to handle, an exec
// rule among them, so the locked state is visible in the demo too.
func demoAlertRules() alertRules {
	return alertRules{
		Source:   "config",
		Path:     "~/.config/homebutler/config.yaml",
		Editable: true,
		Rules: []alertRule{
			{Name: "disk-full", Metric: "disk", Threshold: 85, Action: "notify"},
			{Name: "container-down", Metric: "container", Watch: []string{"vaultwarden", "uptime-kuma"}, Action: "restart", Cooldown: "5m"},
			{Name: "prune-on-full", Metric: "disk", Threshold: 95, Action: "exec", Locked: true, LockReason: config.RuleLock{Exec: true}.Reason()},
		},
	}
}

func (s *Server) demoSaveAlertRules(w http.ResponseWriter, r *http.Request) {
	var req alertRulesRequest
	if !decodeRules(w, r, &req) {
		return
	}
	if req.Revision != demoRevision {
		writeError(w, http.StatusConflict, "the config file changed on disk since this page loaded it; reload before saving")
		return
	}
	if len(req.Rules) == 0 {
		writeError(w, http.StatusBadRequest, "nothing to change")
		return
	}
	rules, err := req.patch()
	if err == nil {
		err = config.Patch{Rules: rules}.Validate()
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, rule := range rules {
		for _, name := range []string{rule.Name, rule.Rename} {
			if name == "prune-on-full" {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("alerts.rules[%s]: %v", name, config.ErrExecRule))
				return
			}
		}
	}
	writeJSON(w, saveResponse{Saved: true, Revision: demoRevision, RestartNeeded: []string{"watch", "alerts"}})
}

// nonNil keeps an empty list a list in JSON, so the form does not have to
// tell null from none.
func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}
