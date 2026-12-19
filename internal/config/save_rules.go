package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/watch"
	"gopkg.in/yaml.v3"
)

// AlertRulePatch adds, changes, renames or removes one alerts.rules entry,
// addressed by the name it has now. A nil field is not written; an empty
// string removes an optional key.
//
// There is no Exec and no Timeout, and Action cannot be "exec". A rule that
// runs a command runs it as whoever runs watch, so the only way to write one
// is to edit the file on the machine — the same reason a server's key file
// is not settable from a browser. Rules that already run a command are not
// editable here at all; see ErrExecRule.
type AlertRulePatch struct {
	Name       string
	Rename     string
	Metric     *string
	Threshold  *float64
	Duration   *string
	Watch      *[]string
	Kind       *string
	Action     *string
	Notify     *string
	Cooldown   *string
	MaxRetries *int
	Remove     bool
}

// ErrExecRule is a save that would create, change, rename or remove a rule
// that runs a command. Every way of reaching one is refused rather than only
// some: an edit to the metric or the watch list of an exec rule changes when
// its command runs as surely as editing the command does, and removing one
// is a change to what runs on the machine that nobody at the machine made.
var ErrExecRule = errors.New("rules that run a command (action: exec) are only changed in the config file itself")

// ErrSharedRule is a save that would edit a rule written with a YAML anchor,
// alias or merge key. Editing the text of one such rule can change another,
// including one that runs a command, so they are left to the file.
var ErrSharedRule = errors.New("that rule shares its settings with another through a YAML anchor or alias; change it in the config file")

func (p AlertRulePatch) validate() error {
	field := fmt.Sprintf("alerts.rules[%s]", p.Name)
	if p.Name == "" {
		return errors.New("alerts.rules: a rule needs a name")
	}
	if p.Remove {
		return nil
	}
	if p.Rename == "" && p.Metric == nil && p.Threshold == nil && p.Duration == nil && p.Watch == nil &&
		p.Kind == nil && p.Action == nil && p.Notify == nil && p.Cooldown == nil && p.MaxRetries == nil {
		return fmt.Errorf("%s: nothing to change", field)
	}
	if p.Action != nil && *p.Action == "exec" {
		return fmt.Errorf("%s.action: %w", field, ErrExecRule)
	}
	if p.Action != nil && *p.Action != "notify" && *p.Action != "restart" {
		return fmt.Errorf(`%s.action: %q is not an action; use "notify" or "restart"`, field, *p.Action)
	}
	if p.Metric != nil {
		switch *p.Metric {
		case "cpu", "memory", "disk", "container":
		default:
			return fmt.Errorf(`%s.metric: %q is not a metric; use "cpu", "memory", "disk" or "container"`, field, *p.Metric)
		}
	}
	if p.Threshold != nil && (*p.Threshold <= 0 || *p.Threshold > 100) {
		return fmt.Errorf("%s.threshold: %g is not a percentage between 1 and 100", field, *p.Threshold)
	}
	if p.Kind != nil && *p.Kind != "" && !slices.Contains(watch.Kinds(), *p.Kind) {
		return fmt.Errorf("%s.kind: %q is not a kind; use %s", field, *p.Kind, strings.Join(watch.Kinds(), ", "))
	}
	for _, d := range []struct {
		key   string
		value *string
	}{{"duration", p.Duration}, {"cooldown", p.Cooldown}} {
		if d.value == nil || *d.value == "" {
			continue
		}
		if v, err := time.ParseDuration(*d.value); err != nil || v < 0 {
			return fmt.Errorf(`%s.%s: %q is not a duration; use one such as "5m"`, field, d.key, *d.value)
		}
	}
	if p.MaxRetries != nil && *p.MaxRetries < 0 {
		return fmt.Errorf("%s.max_retries: %d is not a number of retries", field, *p.MaxRetries)
	}
	if p.Watch != nil {
		for i, name := range *p.Watch {
			// The same rule watch add holds a target to. A restart rule hands
			// these names to docker, systemctl or pm2 as an argument, and one
			// starting with - would be read as an option, one with a / as a
			// file — pm2 restart takes an ecosystem file.
			if !watch.ValidName(name) {
				return fmt.Errorf("%s.watch[%d]: %q is not a name homebutler can watch; use letters, digits, -, _ and ., not starting with -", field, i, name)
			}
		}
	}
	return nil
}

// RuleLock says why a rule cannot be changed from the dashboard, or nothing
// when it can.
type RuleLock struct {
	Exec   bool
	Shared bool
}

// Locked reports whether the rule is read-only.
func (l RuleLock) Locked() bool { return l.Exec || l.Shared }

// Reason is what the dashboard shows beside a locked rule.
func (l RuleLock) Reason() string {
	switch {
	case l.Exec:
		return "Runs a command. Rules with action: exec are changed in the config file only."
	case l.Shared:
		return "Shares settings with another rule through a YAML anchor or alias. Change it in the config file."
	}
	return ""
}

// AlertRuleLocks reads alerts.rules from a config file and returns, by rule
// name, the rules the dashboard may not change.
//
// It decodes the rules the way watch does, so an alias or a merge key that
// gives a rule exec is seen as exec, and it also looks at the text: a rule
// with an exec key is locked even when its action is something else, since
// changing the action is all it would take to run it.
func AlertRuleLocks(data []byte) (map[string]RuleLock, error) {
	locks := map[string]RuleLock{}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}
	root := rootMapping(&doc)
	if root == nil {
		return locks, nil
	}
	rules := lookup(lookup(root, "alerts"), "rules")
	if rules == nil {
		return locks, nil
	}
	if rules.Kind != yaml.SequenceNode {
		// An alias, or something that is not a list at all. Either way no
		// rule in it can be addressed safely.
		return nil, ErrSharedRule
	}

	for _, item := range rules.Content {
		var decoded struct {
			Name   string `yaml:"name"`
			Action string `yaml:"action"`
			Exec   string `yaml:"exec"`
		}
		_ = item.Decode(&decoded)
		lock := locks[decoded.Name]
		if decoded.Action == "exec" || decoded.Exec != "" || hasMappingKey(item, "exec") {
			lock.Exec = true
		}
		if usesAnchors(item) {
			lock.Shared = true
		}
		locks[decoded.Name] = lock
	}
	return locks, nil
}

// usesAnchors reports an anchor, alias or merge key anywhere in a node.
func usesAnchors(n *yaml.Node) bool {
	if n.Anchor != "" || n.Kind == yaml.AliasNode {
		return true
	}
	for i, c := range n.Content {
		if n.Kind == yaml.MappingNode && i%2 == 0 && c.Value == "<<" {
			return true
		}
		if usesAnchors(c) {
			return true
		}
	}
	return false
}

// checkRuleLocks refuses a patch that reaches a locked rule by any of its
// names: the one it has, or the one a rename would give it.
func checkRuleLocks(current []byte, rules []AlertRulePatch) error {
	locks, err := AlertRuleLocks(current)
	if err != nil {
		return err
	}
	for _, r := range rules {
		for _, name := range []string{r.Name, r.Rename} {
			if name == "" {
				continue
			}
			lock := locks[name]
			switch {
			case lock.Exec:
				return fmt.Errorf("alerts.rules[%s]: %w", name, ErrExecRule)
			case lock.Shared:
				return fmt.Errorf("alerts.rules[%s]: %w", name, ErrSharedRule)
			}
		}
		if r.Rename != "" && r.Rename != r.Name {
			if _, taken := locks[r.Rename]; taken {
				return fmt.Errorf("alerts.rules[%s]: there is already a rule called %q", r.Name, r.Rename)
			}
		}
	}
	return nil
}

// ruleEdits turns rule patches into edits. Keys are written in the order the
// documentation lists them, so a rule added from the dashboard reads like one
// written by hand.
//
// existing is every rule name in the file. A rule that is not there is being
// added, and has to say what it watches and what it does: a rule with a name
// and nothing else would be refused by validate anyway, with a message about
// the file rather than about the form.
func ruleEdits(rules []AlertRulePatch, existing map[string]RuleLock) ([]edit, []removal, error) {
	var edits []edit
	var removals []removal
	for _, r := range rules {
		_, exists := existing[r.Name]
		if !exists && !r.Remove {
			field := fmt.Sprintf("alerts.rules[%s]", r.Name)
			switch {
			case r.Rename != "":
				return nil, nil, fmt.Errorf("%s: there is no rule called %q to rename", field, r.Name)
			case r.Metric == nil:
				return nil, nil, fmt.Errorf("%s.metric: a new rule needs a metric", field)
			case r.Action == nil:
				return nil, nil, fmt.Errorf("%s.action: a new rule needs an action", field)
			}
			edits = append(edits, edit{path: []step{mapKey("alerts"), mapKey("rules"), seqItem(r.Name), mapKey("name")}, value: quoteIfNeeded(r.Name)})
		}
		at := func(key string) []step {
			return []step{mapKey("alerts"), mapKey("rules"), seqItem(r.Name), mapKey(key)}
		}
		if r.Remove {
			removals = append(removals, removal{path: []step{mapKey("alerts"), mapKey("rules"), seqItem(r.Name)}})
			continue
		}
		optional := func(key string, value *string) {
			switch {
			case value == nil:
			case *value == "":
				removals = append(removals, removal{path: at(key)})
			default:
				edits = append(edits, edit{path: at(key), value: quoteIfNeeded(*value)})
			}
		}

		if r.Rename != "" && r.Rename != r.Name {
			edits = append(edits, edit{path: at("name"), value: quoteIfNeeded(r.Rename)})
		}
		if r.Metric != nil {
			edits = append(edits, edit{path: at("metric"), value: quoteIfNeeded(*r.Metric)})
		}
		if r.Threshold != nil {
			edits = append(edits, edit{path: at("threshold"), value: formatNumber(*r.Threshold)})
		}
		optional("duration", r.Duration)
		if r.Watch != nil {
			edits = append(edits, listEdit(at("watch"), *r.Watch))
		}
		optional("kind", r.Kind)
		if r.Action != nil {
			edits = append(edits, edit{path: at("action"), value: quoteIfNeeded(*r.Action)})
		}
		optional("notify", r.Notify)
		optional("cooldown", r.Cooldown)
		if r.MaxRetries != nil {
			edits = append(edits, edit{path: at("max_retries"), value: strconv.Itoa(*r.MaxRetries)})
		}
	}
	return edits, removals, nil
}

// checkExecRulesUnchanged is the rule the dashboard is held to, checked on the
// result rather than on the request: every rule that runs a command decodes to
// exactly what it decoded to before, in the same order. The checks above say
// why a request is refused; this one is what makes a way round them that
// nobody thought of fail anyway — a removal that runs into the next rule, a
// merge key that a new literal key would shadow.
func checkExecRulesUnchanged(before, after []byte) error {
	old, err := execRules(before)
	if err != nil {
		return err
	}
	now, err := execRules(after)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(old, now) {
		return fmt.Errorf("alerts.rules: %w", ErrExecRule)
	}
	return nil
}

// ErrLegacyRules is a save that would change which file watch reads its rules
// from.
//
// watch reads ~/.homebutler/alerts.yaml only while the config file has
// neither alerts.rules nor a notification channel. A save that removes the
// last of both wakes that file's rules — exec rules among them — at the next
// watch start, and a save that adds the first one puts every rule in it to
// sleep. Either is a change to what runs on the machine that the person
// saving could not see from the form.
var ErrLegacyRules = errors.New("this save would change which file watch reads its alert rules from")

// LegacyRulesPath is the file watch falls back to, as cmd/alerts.go finds it.
func LegacyRulesPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".homebutler", "alerts.yaml")
}

// RulesFromConfig reports whether watch takes its rules from the config file
// rather than from LegacyRulesPath: the same test cmd/alerts.go makes.
func RulesFromConfig(data []byte) bool {
	var top struct {
		Alerts struct {
			Rules []yaml.Node `yaml:"rules"`
		} `yaml:"alerts"`
	}
	_ = yaml.Unmarshal(data, &top)
	var cfg Config
	_ = yaml.Unmarshal(data, &cfg)
	return len(top.Alerts.Rules) > 0 || !cfg.Notify.IsEmpty()
}

func checkLegacyRulesUnaffected(before, after []byte) error {
	legacy := LegacyRulesPath()
	if legacy == "" {
		return nil
	}
	if _, err := os.Stat(legacy); err != nil {
		return nil
	}
	was, now := RulesFromConfig(before), RulesFromConfig(after)
	switch {
	case was && !now:
		return fmt.Errorf("%w: with no rule and no notification channel left in the config file, watch would run the rules in %s instead. Delete that file, or keep a rule or a channel here", ErrLegacyRules, legacy)
	case !was && now:
		return fmt.Errorf("%w: watch runs the rules in %s while the config file has no rule and no notification channel, and this save adds one, so those rules would stop running. Move them into alerts.rules in the config file first", ErrLegacyRules, legacy)
	}
	return nil
}

// execRules decodes alerts.rules the way watch does, aliases and merge keys
// resolved, and returns the rules that run a command.
func execRules(data []byte) ([]map[string]any, error) {
	var top struct {
		Alerts struct {
			Rules []map[string]any `yaml:"rules"`
		} `yaml:"alerts"`
	}
	if err := yaml.Unmarshal(data, &top); err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}
	var out []map[string]any
	for _, r := range top.Alerts.Rules {
		_, hasExec := r["exec"]
		if hasExec || r["action"] == "exec" {
			out = append(out, r)
		}
	}
	return out, nil
}
