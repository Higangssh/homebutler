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

func runSamples(prev *prevState, ch chan Event, start time.Time, every time.Duration, n int, value func(i int) float64) {
	for i := range n {
		checkResource(prev, ch, start.Add(time.Duration(i)*every), "cpu", value(i), 90, "CPU", time.Minute)
	}
}

// A resource that never drops below warning is reported, however it flips
// between warning and critical, at the level it held throughout.
func TestAFlippingBreachIsReportedAtTheLevelItHeld(t *testing.T) {
	start := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	for name, values := range map[string][2]float64{
		"89/91":  {89, 91},
		"99/85":  {99, 85},
		"91/100": {91, 100},
	} {
		prev, ch := newPrevState(), make(chan Event, 64)
		runSamples(prev, ch, start, 10*time.Second, 24*60*6, func(i int) float64 { return values[i%2] })
		got := drain(ch)
		want := "warning cpu"
		if values[0] >= 90 && values[1] >= 90 {
			want = "critical cpu"
		}
		if len(got) != 1 || got[0] != want {
			t.Errorf("%s for a day: %v, want [%s]", name, got, want)
		}
	}
}

// A critical that is over, while readings still flip between ok and
// warning, comes down to warning; once all are ok, to ok.
func TestAHeldCriticalComesDownThroughWhatHolds(t *testing.T) {
	start := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	prev, ch := newPrevState(), make(chan Event, 64)
	runSamples(prev, ch, start, 10*time.Second, 10, func(int) float64 { return 95 })
	runSamples(prev, ch, start.Add(100*time.Second), 10*time.Second, 20, func(i int) float64 { return []float64{50, 85}[i%2] })
	runSamples(prev, ch, start.Add(300*time.Second), 10*time.Second, 10, func(int) float64 { return 20 })
	got := drain(ch)
	if len(got) != 3 || got[0] != "critical cpu" || got[1] != "warning cpu" || got[2] != "ok cpu" {
		t.Fatalf("%v", got)
	}
}

// A true sawtooth that drops back to ok within every minute is not
// reported: sustain trades it for not waking anyone over a build.
func TestASawtoothThroughOKIsNotReported(t *testing.T) {
	start := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	prev, ch := newPrevState(), make(chan Event, 64)
	runSamples(prev, ch, start, 10*time.Second, 600, func(i int) float64 { return []float64{100, 50}[i%2] })
	if got := drain(ch); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

// The reading a report shows is one at the level it reports: coming down
// from critical through warning to ok, the warning names a warning reading.
func TestTheReadingShownMatchesTheLevel(t *testing.T) {
	start := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	prev, ch := newPrevState(), make(chan Event, 16)
	runSamples(prev, ch, start, 10*time.Second, 8, func(int) float64 { return 95 })
	_ = drain(ch)
	runSamples(prev, ch, start.Add(80*time.Second), 10*time.Second, 7, func(i int) float64 {
		if i < 2 {
			return 85
		}
		return 10
	})
	warnings := 0
	for {
		select {
		case e := <-ch:
			if e.Severity == "warning" {
				warnings++
				if e.Current != 85 {
					t.Fatalf("warning reported with reading %.0f", e.Current)
				}
			}
			if e.Severity == "ok" && e.Current != 10 {
				t.Fatalf("ok reported with reading %.0f", e.Current)
			}
		default:
			if warnings != 1 {
				t.Fatalf("%d warnings; want the one on the way down", warnings)
			}
			return
		}
	}
}
