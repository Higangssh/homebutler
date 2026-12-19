package config

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/watch"
	"gopkg.in/yaml.v3"
)

// WatchPatch changes what `watch start` does with an incident: whether it is
// sent, when a restart loop counts as flapping, and how much history is kept.
// A nil field is not written.
type WatchPatch struct {
	Enabled  *bool
	NotifyOn *string
	Cooldown *string

	ShortWindow    *string
	ShortThreshold *int
	LongWindow     *string
	LongThreshold  *int

	// MaxIncidents is the number of incidents kept, or -1 for all of them.
	// Zero is refused: in the file it means "the default", which is not a
	// number someone picking a cap from a form means.
	MaxIncidents *int
}

func (p *WatchPatch) notifyChanged() bool {
	return p.Enabled != nil || p.NotifyOn != nil || p.Cooldown != nil
}

func (p *WatchPatch) isEmpty() bool {
	return p == nil || (!p.notifyChanged() &&
		p.ShortWindow == nil && p.ShortThreshold == nil &&
		p.LongWindow == nil && p.LongThreshold == nil &&
		p.MaxIncidents == nil)
}

// validate holds a watch save to the rules config validate applies to the
// same keys, and names the key in each refusal so a form can put the message
// beside the field it is about.
func (p *WatchPatch) validate() error {
	if p.NotifyOn != nil {
		switch *p.NotifyOn {
		case "all", "incident", "flapping", "off":
		default:
			return fmt.Errorf(`watch.notify.notify_on: %q is not a mode; use "all", "incident", "flapping" or "off"`, *p.NotifyOn)
		}
	}
	if p.Cooldown != nil {
		if d, err := time.ParseDuration(*p.Cooldown); err != nil || d < 0 {
			return fmt.Errorf(`watch.notify.cooldown: %q is not a duration; use one such as "5m" or "30s"`, *p.Cooldown)
		}
	}
	for _, w := range []struct {
		key   string
		value *string
	}{{"short_window", p.ShortWindow}, {"long_window", p.LongWindow}} {
		if w.value == nil {
			continue
		}
		// A window of nothing would call every restart a loop, or none.
		if d, err := time.ParseDuration(*w.value); err != nil || d <= 0 {
			return fmt.Errorf(`watch.flapping.%s: %q is not a positive duration; use one such as "10m" or "24h"`, w.key, *w.value)
		}
	}
	for _, t := range []struct {
		key   string
		value *int
	}{{"short_threshold", p.ShortThreshold}, {"long_threshold", p.LongThreshold}} {
		if t.value != nil && *t.value < 1 {
			return fmt.Errorf("watch.flapping.%s: %d is not a number of restarts; use 1 or more", t.key, *t.value)
		}
	}
	if p.MaxIncidents != nil && *p.MaxIncidents < 1 && *p.MaxIncidents != -1 {
		return fmt.Errorf("watch.retention.max_incidents: %d is not a number of incidents to keep; use 1 or more, or -1 to keep all of them", *p.MaxIncidents)
	}
	return nil
}

// The flat spellings WatchRuntimeConfig.UnmarshalYAML still reads, and the two
// booleans notify_on took over from.
var (
	flatWatchNotifyKeys = []string{"enabled", "notify_on", "on_incident", "on_flapping", "cooldown"}
	notifyBooleanKeys   = []string{"on_incident", "on_flapping"}
)

// LegacyWatchKeys lists the keys a watch notification save rewrites: the flat
// watch.* spellings and the on_incident and on_flapping booleans. The
// dashboard says so after the save rather than leaving someone to find their
// file changed shape.
func LegacyWatchKeys(data []byte) []string {
	var top map[string]yaml.Node
	if yaml.Unmarshal(data, &top) != nil {
		return nil
	}
	node, ok := top["watch"]
	if !ok || node.Kind != yaml.MappingNode {
		return nil
	}
	var out []string
	for _, key := range flatWatchNotifyKeys {
		if hasMappingKey(&node, key) {
			out = append(out, "watch."+key)
		}
	}
	if nested := lookup(&node, "notify"); nested != nil {
		for _, key := range notifyBooleanKeys {
			if hasMappingKey(nested, key) {
				out = append(out, "watch.notify."+key)
			}
		}
	}
	return out
}

// watchEdits turns a watch patch into edits against the file as it is now.
//
// A save that touches notification settings leaves them in one shape:
// a watch.notify block with notify_on written out. Two older shapes are still
// read and both would make a partial write mean something other than it
// says.
//
// The flat keys (watch.enabled and the rest) are ignored the moment a
// watch.notify block exists, so writing only the changed key into a new
// block would quietly switch off whatever the flat keys had switched on.
// They are carried into the block with the values watch was acting on, and
// removed. Flat keys beside an existing block were already ignored; they are
// removed without being carried, because carrying them would change what
// watch does.
//
// on_incident and on_flapping are replaced by the notify_on they imply. #453
// made notify_on the one that decides when both are written, and a file that
// keeps the booleans beside a notify_on the dashboard wrote reads as though
// they still did something. Writing the derived notify_on keeps behaviour the
// same: it is what Normalize computes from them.
func watchEdits(current []byte, p *WatchPatch) ([]edit, []removal, error) {
	var edits []edit
	var removals []removal
	key := func(parts ...string) []step {
		path := []step{mapKey("watch")}
		for _, part := range parts {
			path = append(path, mapKey(part))
		}
		return path
	}

	if p.notifyChanged() {
		var top map[string]yaml.Node
		_ = yaml.Unmarshal(current, &top)
		watchNode, hasWatch := top["watch"]

		// What watch acts on now, decoded the way Load decodes it.
		effective := newDefaultConfig()
		if len(bytes.TrimSpace(current)) > 0 {
			if err := yaml.Unmarshal(current, effective); err != nil {
				return nil, nil, fmt.Errorf("failed to parse config: %w", err)
			}
		}
		n := effective.Watch.Notify
		n.Normalize()

		nested := hasWatch && lookup(&watchNode, "notify") != nil
		migrate := false
		if hasWatch && !nested {
			for _, k := range flatWatchNotifyKeys {
				if hasMappingKey(&watchNode, k) {
					migrate = true
				}
			}
		}

		enabled, notifyOn := p.Enabled, p.NotifyOn
		if enabled == nil && migrate {
			enabled = &n.Enabled
		}
		if notifyOn == nil {
			notifyOn = &n.NotifyOn
		}
		cooldown := p.Cooldown
		if cooldown == nil && migrate && n.Cooldown != "" {
			cooldown = &n.Cooldown
		}

		if enabled != nil {
			edits = append(edits, edit{path: key("notify", "enabled"), value: strconv.FormatBool(*enabled)})
		}
		edits = append(edits, edit{path: key("notify", "notify_on"), value: *notifyOn})
		if cooldown != nil {
			edits = append(edits, edit{path: key("notify", "cooldown"), value: quoteIfNeeded(*cooldown)})
		}

		if hasWatch {
			for _, k := range flatWatchNotifyKeys {
				if hasMappingKey(&watchNode, k) {
					removals = append(removals, removal{path: key(k)})
				}
			}
		}
		for _, k := range notifyBooleanKeys {
			removals = append(removals, removal{path: key("notify", k)})
		}
	}

	if p.ShortWindow != nil {
		edits = append(edits, edit{path: key("flapping", "short_window"), value: quoteIfNeeded(*p.ShortWindow)})
	}
	if p.ShortThreshold != nil {
		edits = append(edits, edit{path: key("flapping", "short_threshold"), value: strconv.Itoa(*p.ShortThreshold)})
	}
	if p.LongWindow != nil {
		edits = append(edits, edit{path: key("flapping", "long_window"), value: quoteIfNeeded(*p.LongWindow)})
	}
	if p.LongThreshold != nil {
		edits = append(edits, edit{path: key("flapping", "long_threshold"), value: strconv.Itoa(*p.LongThreshold)})
	}
	if p.MaxIncidents != nil {
		edits = append(edits, edit{path: key("retention", "max_incidents"), value: strconv.Itoa(*p.MaxIncidents)})
	}
	return edits, removals, nil
}

// FormatDuration writes a duration the way a person writes one in the
// config: 24h rather than Go's 24h0m0s.
func FormatDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// WatchRetentionSetting is retention.max_incidents as a save takes it back:
// the cap, or -1 for keeping every incident. Load turns -1 into 0, which in
// the file would mean the default instead.
func WatchRetentionSetting(r watch.RetentionConfig) int {
	if r.MaxIncidents <= 0 {
		return -1
	}
	return r.MaxIncidents
}
