package alerts

import (
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/config"
)

// One sample over the threshold, from a build, sends nothing; a level held
// for the sustain is reported once, and so is coming back from it.
func TestAThresholdHasToHoldBeforeItIsReported(t *testing.T) {
	prev := newPrevState()
	ch := make(chan Event, 16)
	start := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	sample := func(after time.Duration, cpu float64) {
		checkResource(prev, ch, start.Add(after), "cpu", cpu, 90, "CPU", time.Minute)
	}

	sample(0, 10)
	sample(10*time.Second, 95) // a build
	sample(20*time.Second, 10)
	if got := drain(ch); len(got) != 0 {
		t.Fatalf("one sample over sent %v", got)
	}

	sample(30*time.Second, 95)
	sample(60*time.Second, 96)
	if got := drain(ch); len(got) != 0 {
		t.Fatalf("reported before the minute was up: %v", got)
	}
	sample(90*time.Second, 97)
	if got := drain(ch); len(got) != 1 || got[0] != "critical cpu" {
		t.Fatalf("a minute over: %v", got)
	}

	sample(100*time.Second, 10) // one quiet sample
	sample(110*time.Second, 95)
	if got := drain(ch); len(got) != 0 {
		t.Fatalf("one sample under sent %v", got)
	}
	sample(120*time.Second, 10)
	sample(181*time.Second, 12)
	if got := drain(ch); len(got) != 1 || got[0] != "ok cpu" {
		t.Fatalf("a minute back: %v", got)
	}
}

func TestSustainDefaultsToAMinute(t *testing.T) {
	for in, want := range map[string]time.Duration{"": time.Minute, "0s": 0, "90s": 90 * time.Second, "nonsense": time.Minute, "-1m": time.Minute} {
		if got := (config.AlertConfig{Sustain: in}).SustainFor(); got != want {
			t.Errorf("sustain %q: %s, want %s", in, got, want)
		}
	}
}

func TestEventTitlesReadOnAPhone(t *testing.T) {
	for _, tc := range []struct {
		e    Event
		want string
	}{
		{Event{Resource: "cpu", Severity: "critical", Label: "CPU", Current: 91.04, Threshold: 90}, "CPU at 91% (threshold 90%)"},
		{Event{Resource: "cpu", Severity: "ok", Label: "CPU", Current: 10}, "CPU back to 10%"},
		{Event{Resource: "disk:/", Severity: "warning", Label: "Disk /", Current: 82, Threshold: 90}, "Disk / at 82% (threshold 90%)"},
		{Event{Resource: "container:web", Severity: "critical", Message: "Container 'web' is restarting"}, "web is restarting"},
		{Event{Resource: "container:web", Severity: "ok", Message: "Container 'web' recovered (running)"}, "web is running again"},
	} {
		if got := tc.e.Title(); got != tc.want {
			t.Errorf("%q, want %q", got, tc.want)
		}
	}
}
