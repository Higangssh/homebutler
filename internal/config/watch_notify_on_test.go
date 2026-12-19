package config

import (
	"strings"
	"testing"
)

// notifyOnCases are the combinations of notify_on and the older booleans.
// A boolean the file sets decides the mode unless the file also sets
// notify_on; a boolean the file leaves out keeps its default (on_incident
// false, on_flapping true).
var notifyOnCases = []struct {
	name         string
	keys         []string
	wantNotifyOn string
	wantIncident bool
	wantFlapping bool
}{
	{"neither set", nil, "flapping", false, true},
	{"only on_incident true", []string{"on_incident: true"}, "all", true, true},
	{"only on_incident false", []string{"on_incident: false"}, "flapping", false, true},
	{"only on_flapping false", []string{"on_flapping: false"}, "off", false, false},
	{"only on_flapping true", []string{"on_flapping: true"}, "flapping", false, true},
	{"both booleans true", []string{"on_incident: true", "on_flapping: true"}, "all", true, true},
	{"incident without flapping", []string{"on_incident: true", "on_flapping: false"}, "incident", true, false},
	{"both booleans false", []string{"on_incident: false", "on_flapping: false"}, "off", false, false},
	{"notify_on wins over on_incident", []string{"notify_on: flapping", "on_incident: true"}, "flapping", false, true},
	{"notify_on wins over on_flapping", []string{"notify_on: all", "on_flapping: false"}, "all", true, true},
}

// watchYAML renders keys under watch.notify (nested) or straight under watch
// (flat), with notifications switched on.
func watchYAML(nested bool, keys []string) string {
	var b strings.Builder
	b.WriteString("watch:\n")
	indent := "  "
	if nested {
		b.WriteString("  notify:\n")
		indent = "    "
	}
	b.WriteString(indent + "enabled: true\n")
	for _, k := range keys {
		b.WriteString(indent + k + "\n")
	}
	return b.String()
}

func TestLoadWatchNotifyOnFromBooleans(t *testing.T) {
	for _, form := range []struct {
		name   string
		nested bool
	}{{"nested", true}, {"flat", false}} {
		for _, tc := range notifyOnCases {
			t.Run(form.name+"/"+tc.name, func(t *testing.T) {
				cfg, err := Load(writeConfig(t, watchYAML(form.nested, tc.keys)))
				if err != nil {
					t.Fatalf("load: %v", err)
				}
				n := cfg.Watch.Notify
				if n.NotifyOn != tc.wantNotifyOn || n.OnIncident != tc.wantIncident || n.OnFlapping != tc.wantFlapping {
					t.Errorf("got notify_on=%q on_incident=%t on_flapping=%t, want %q %t %t",
						n.NotifyOn, n.OnIncident, n.OnFlapping, tc.wantNotifyOn, tc.wantIncident, tc.wantFlapping)
				}
			})
		}
	}
}

// config validate must print the mode watch will act on, not the default.
func TestValidateReportsEffectiveNotifyOn(t *testing.T) {
	for _, form := range []struct {
		name   string
		nested bool
	}{{"nested", true}, {"flat", false}} {
		for _, tc := range notifyOnCases {
			t.Run(form.name+"/"+tc.name, func(t *testing.T) {
				r := Validate(writeConfig(t, watchYAML(form.nested, tc.keys)))
				var summary string
				for _, s := range r.Sections {
					if s.Name == "watch" {
						summary = s.Summary
					}
				}
				if want := "notify_on=" + tc.wantNotifyOn + " "; !strings.Contains(summary, want) {
					t.Errorf("watch section = %q, want it to contain %q", summary, want)
				}
			})
		}
	}
}

func TestValidateWarnsWhenABooleanContradictsNotifyOn(t *testing.T) {
	for _, form := range []struct {
		name   string
		nested bool
		field  string
	}{{"nested", true, "watch.notify.on_incident"}, {"flat", false, "watch.on_incident"}} {
		t.Run(form.name, func(t *testing.T) {
			r := Validate(writeConfig(t, watchYAML(form.nested, []string{"notify_on: flapping", "on_incident: true"})))
			f := requireFinding(t, r, form.field, SeverityWarning)
			if !strings.Contains(f.Message, "notify_on") {
				t.Errorf("the warning does not say what decides: %q", f.Message)
			}
		})
	}
}

func TestValidateQuietWhenABooleanAgreesWithNotifyOn(t *testing.T) {
	r := Validate(writeConfig(t, watchYAML(true, []string{"notify_on: all", "on_incident: true", "on_flapping: true"})))
	if f, found := findingFor(r, "on_incident"); found {
		t.Errorf("agreeing boolean was reported: %+v", f)
	}
	if f, found := findingFor(r, "on_flapping"); found {
		t.Errorf("agreeing boolean was reported: %+v", f)
	}
}

// enabled with on_flapping: false and no notify_on derives off. That is the
// one config that goes quiet after upgrading, so validate says so.
func TestValidateWarnsWhenBooleansLeaveNothingToSend(t *testing.T) {
	for _, form := range []struct {
		name   string
		nested bool
		field  string
	}{{"nested", true, "watch.notify.on_flapping"}, {"flat", false, "watch.on_flapping"}} {
		t.Run(form.name, func(t *testing.T) {
			r := Validate(writeConfig(t, watchYAML(form.nested, []string{"on_flapping: false"})))
			f := requireFinding(t, r, form.field, SeverityWarning)
			if !strings.Contains(f.Message, "nothing is sent") {
				t.Errorf("the warning does not say what happens: %q", f.Message)
			}
		})
	}
}

// A written notify_on: off is a choice, not an accident.
func TestValidateQuietOnExplicitNotifyOnOff(t *testing.T) {
	r := Validate(writeConfig(t, watchYAML(true, []string{"notify_on: off"})))
	if f, found := findingFor(r, "nothing is sent"); found {
		t.Errorf("explicit notify_on: off was reported: %+v", f)
	}
}
