package config

import (
	"strings"
	"testing"
	"time"
)

func strp(v string) *string { return &v }
func intp(v int) *int       { return &v }
func boolp(v bool) *bool    { return &v }

func TestWatchSaveKeepsCommentsAndUnknownKeys(t *testing.T) {
	path := writeSaveFixture(t, `# my homelab
watch:
  notify:
    enabled: true    # tell me
    notify_on: flapping
    cooldown: 5m
  flapping:
    short_window: 10m
    short_threshold: 3
  # keep a month of history
  retention:
    max_incidents: 200
experimental:
  something: true
`)
	saveOne(t, path, Patch{Watch: &WatchPatch{
		NotifyOn:       strp("all"),
		ShortThreshold: intp(4),
		LongWindow:     strp("12h"),
		MaxIncidents:   intp(-1),
	}})

	got := readFile(t, path)
	for _, want := range []string{
		"# my homelab",
		"    enabled: true    # tell me",
		"    notify_on: all",
		"    cooldown: 5m",
		"    short_threshold: 4",
		"    long_window: 12h",
		"  # keep a month of history",
		"    max_incidents: -1",
		"experimental:\n  something: true",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Watch.Notify.NotifyOn != "all" || cfg.Watch.Flapping.ShortThreshold != 4 ||
		cfg.Watch.Flapping.LongWindow != 12*time.Hour || cfg.Watch.Retention.MaxIncidents != 0 {
		t.Fatalf("read back %+v", cfg.Watch)
	}
}

func TestWatchSaveWritesASectionThatWasNotThere(t *testing.T) {
	path := writeSaveFixture(t, handWritten)
	saveOne(t, path, Patch{Watch: &WatchPatch{Enabled: boolp(true), Cooldown: strp("10m")}})

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	n := cfg.Watch.Notify
	// notify_on is written even though only enabled and cooldown were asked
	// for: the file says which mode it is in rather than leaving it implied.
	if !n.Enabled || n.Cooldown != "10m" || n.NotifyOn != "flapping" {
		t.Fatalf("read back %+v", n)
	}
	if got := readFile(t, path); !strings.Contains(got, "    notify_on: flapping") {
		t.Fatalf("notify_on was not written:\n%s", got)
	}
}

// The flat keys are ignored as soon as a watch.notify block exists. Writing
// only cooldown into a new block switched notifications off, because the
// flat enabled: true stopped being read.
func TestWatchSaveCarriesFlatKeysIntoTheBlock(t *testing.T) {
	path := writeSaveFixture(t, `watch:
  enabled: true
  on_incident: true
  flapping:
    short_threshold: 3
notify:
  ntfy:
    url: https://ntfy.sh
    topic: t
`)
	saveOne(t, path, Patch{Watch: &WatchPatch{Cooldown: strp("1m")}})

	got := readFile(t, path)
	for _, gone := range []string{"\n  enabled:", "on_incident", "on_flapping"} {
		if strings.Contains(got, gone) {
			t.Errorf("%q is still in the file:\n%s", gone, got)
		}
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	n := cfg.Watch.Notify
	// on_incident: true without notify_on means "all" since #453.
	if !n.Enabled || n.NotifyOn != "all" || n.Cooldown != "1m" {
		t.Fatalf("read back %+v from:\n%s", n, got)
	}
	if cfg.Watch.Flapping.ShortThreshold != 3 {
		t.Fatalf("flapping was disturbed:\n%s", got)
	}
	if r := Validate(path); r.Warnings() > 0 || r.Errors() > 0 {
		t.Fatalf("the saved file has findings: %+v\n%s", r.Findings, got)
	}
}

// Flat keys beside a block were never read. They are dropped, not carried: a
// save about cooldown must not turn on what the block had off.
func TestWatchSaveDropsIgnoredFlatKeysWithoutCarryingThem(t *testing.T) {
	path := writeSaveFixture(t, `watch:
  enabled: true
  notify:
    enabled: false
    notify_on: off
`)
	saveOne(t, path, Patch{Watch: &WatchPatch{Cooldown: strp("1m")}})

	got := readFile(t, path)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Watch.Notify.Enabled || cfg.Watch.Notify.NotifyOn != "off" {
		t.Fatalf("read back %+v from:\n%s", cfg.Watch.Notify, got)
	}
	if strings.Count(got, "enabled:") != 1 {
		t.Fatalf("the ignored flat key is still there:\n%s", got)
	}
}

func TestWatchSaveReplacesTheBooleansWithNotifyOn(t *testing.T) {
	path := writeSaveFixture(t, `watch:
  notify:
    enabled: false
    on_incident: true
    on_flapping: false
    cooldown: 5m
`)
	saveOne(t, path, Patch{Watch: &WatchPatch{Enabled: boolp(true)}})

	got := readFile(t, path)
	if strings.Contains(got, "on_incident") || strings.Contains(got, "on_flapping") {
		t.Fatalf("the booleans are still there:\n%s", got)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := cfg.Watch.Notify; !n.Enabled || n.NotifyOn != "incident" {
		t.Fatalf("read back %+v from:\n%s", n, got)
	}
}

// Changing only flapping or retention leaves the notification keys exactly as
// they were, booleans included: the save was not about them.
func TestWatchSaveAboutFlappingLeavesNotifyAlone(t *testing.T) {
	const before = `watch:
  enabled: true
  on_incident: true
`
	path := writeSaveFixture(t, before)
	saveOne(t, path, Patch{Watch: &WatchPatch{MaxIncidents: intp(50)}})

	got := readFile(t, path)
	if !strings.HasPrefix(got, before) {
		t.Fatalf("the notification keys moved:\n%s", got)
	}
}

func TestLegacyWatchKeysNamesWhatASaveRewrites(t *testing.T) {
	got := LegacyWatchKeys([]byte(`watch:
  enabled: true
  notify:
    on_flapping: true
`))
	want := "watch.enabled,watch.notify.on_flapping"
	if strings.Join(got, ",") != want {
		t.Fatalf("got %v, want %s", got, want)
	}
}

func TestWatchPatchRefusesWhatConfigValidateWould(t *testing.T) {
	for _, tc := range []struct {
		patch WatchPatch
		field string
	}{
		{WatchPatch{NotifyOn: strp("sometimes")}, "watch.notify.notify_on"},
		{WatchPatch{Cooldown: strp("5 minutes")}, "watch.notify.cooldown"},
		{WatchPatch{ShortWindow: strp("-1m")}, "watch.flapping.short_window"},
		{WatchPatch{LongWindow: strp("0s")}, "watch.flapping.long_window"},
		{WatchPatch{ShortThreshold: intp(0)}, "watch.flapping.short_threshold"},
		{WatchPatch{LongThreshold: intp(-2)}, "watch.flapping.long_threshold"},
		{WatchPatch{MaxIncidents: intp(0)}, "watch.retention.max_incidents"},
		{WatchPatch{MaxIncidents: intp(-5)}, "watch.retention.max_incidents"},
	} {
		path := writeSaveFixture(t, handWritten)
		rev, _ := ReadRevision(path)
		err := Save(path, rev, Patch{Watch: &tc.patch})
		if err == nil || !strings.HasPrefix(err.Error(), tc.field+":") {
			t.Errorf("%+v: got %v, want a refusal naming %s", tc.patch, err, tc.field)
		}
		if readFile(t, path) != handWritten {
			t.Errorf("%+v: the file changed although the save was refused", tc.patch)
		}
	}
}

func TestFormatDurationReadsLikeTheConfig(t *testing.T) {
	for d, want := range map[time.Duration]string{
		10 * time.Minute:           "10m",
		24 * time.Hour:             "24h",
		90 * time.Second:           "1m30s",
		time.Hour + 30*time.Minute: "1h30m",
		time.Hour + 30*time.Second: "1h0m30s",
		0:                          "0s",
	} {
		if got := FormatDuration(d); got != want {
			t.Errorf("FormatDuration(%s) = %q, want %q", d, got, want)
		}
	}
}

// The flat key being carried is the last line of watch, so the block that
// replaces it is inserted at the very line being deleted. Deleting first put
// the block under the next section.
func TestWatchSaveReplacesTheLastLineOfTheSection(t *testing.T) {
	path := writeSaveFixture(t, "watch:\n  enabled: true\nalerts:\n  cpu: 90\n")
	saveOne(t, path, Patch{Watch: &WatchPatch{NotifyOn: strp("incident")}})

	want := "watch:\n  notify:\n    enabled: true\n    notify_on: incident\n    cooldown: 5m\nalerts:\n  cpu: 90\n"
	if got := readFile(t, path); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// The default config has no watch section. A save touching two of its groups
// each wrote `watch:`, and was refused as "mapping key watch already
// defined"; a full form is exactly that save.
func TestWatchSaveOfEveryGroupIntoAFileWithoutWatch(t *testing.T) {
	path := writeSaveFixture(t, handWritten)
	saveOne(t, path, Patch{Watch: &WatchPatch{
		Enabled: boolp(true), NotifyOn: strp("all"), Cooldown: strp("5m"),
		ShortWindow: strp("10m"), ShortThreshold: intp(3), LongWindow: strp("24h"), LongThreshold: intp(5),
		MaxIncidents: intp(200),
	}})
	got := readFile(t, path)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Watch.Notify.Enabled || cfg.Watch.Notify.NotifyOn != "all" || cfg.Watch.Flapping.LongThreshold != 5 || cfg.Watch.Retention.MaxIncidents != 200 {
		t.Fatalf("read back %+v from:\n%s", cfg.Watch, got)
	}
	if strings.Count(got, "watch:") != 1 {
		t.Fatalf("watch written twice:\n%s", got)
	}
}

// A watch with only a notify block, saved from the whole form: notify_on and
// cooldown were written under the new flapping block.
func TestWatchSaveOfTheWholeFormKeepsNotifyKeysInNotify(t *testing.T) {
	path := writeSaveFixture(t, "watch:\n  notify:\n    enabled: true\n")
	saveOne(t, path, Patch{Watch: &WatchPatch{
		Enabled: boolp(true), NotifyOn: strp("incident"), Cooldown: strp("2m"),
		ShortWindow: strp("10m"), ShortThreshold: intp(3), MaxIncidents: intp(50),
	}})
	want := "watch:\n  notify:\n    enabled: true\n    notify_on: incident\n    cooldown: 2m\n  flapping:\n    short_window: 10m\n    short_threshold: 3\n  retention:\n    max_incidents: 50\n"
	if got := readFile(t, path); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}
