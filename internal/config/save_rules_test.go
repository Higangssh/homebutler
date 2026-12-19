package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func ruleStr(v string) *string       { return &v }
func ruleNum(v float64) *float64     { return &v }
func ruleList(v ...string) *[]string { return &v }

const execRule = `  - name: prune     # frees space when the disk fills
    metric: disk
    threshold: 95
    action: exec
    exec: docker system prune -f
    timeout: 2m
`

const rulesFile = `# rules
alerts:
  cpu: 90
  rules:
  - name: disk-full
    metric: disk
    threshold: 85
    action: notify   # just tell me
` + execRule + `  - name: container-down
    metric: container
    watch:
      - nginx
      - vaultwarden
    action: restart
    cooldown: 5m
experimental:
  something: true
`

func saveErr(t *testing.T, path string, patch Patch) error {
	t.Helper()
	rev, err := ReadRevision(path)
	if err != nil {
		t.Fatal(err)
	}
	return Save(path, rev, patch)
}

func TestRuleSaveChangesOnlyTheRuleItWasAskedTo(t *testing.T) {
	path := writeSaveFixture(t, rulesFile)
	saveOne(t, path, Patch{Rules: []AlertRulePatch{
		{Name: "disk-full", Threshold: ruleNum(80)},
		{Name: "container-down", Watch: ruleList("nginx", "uptime-kuma", "pi-hole"), Cooldown: ruleStr("")},
	}})

	got := readFile(t, path)
	want := strings.Replace(rulesFile, "    threshold: 85\n", "    threshold: 80\n", 1)
	want = strings.Replace(want, "      - vaultwarden\n", "      - uptime-kuma\n      - pi-hole\n", 1)
	want = strings.Replace(want, "    cooldown: 5m\n", "", 1)
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestRuleSaveAddsAndRemovesRules(t *testing.T) {
	path := writeSaveFixture(t, rulesFile)
	saveOne(t, path, Patch{Rules: []AlertRulePatch{
		{Name: "disk-full", Remove: true},
		{Name: "cpu-spike", Metric: ruleStr("cpu"), Threshold: ruleNum(95), Action: ruleStr("notify"), Duration: ruleStr("5m")},
		{Name: "pm2-apps", Metric: ruleStr("container"), Kind: ruleStr("pm2"), Watch: ruleList("api"), Action: ruleStr("restart")},
	}})

	got := readFile(t, path)
	if strings.Contains(got, "disk-full") {
		t.Fatalf("the removed rule is still there:\n%s", got)
	}
	if !strings.Contains(got, execRule) {
		t.Fatalf("the exec rule did not survive byte for byte:\n%s", got)
	}
	var parsed struct {
		Alerts struct {
			Rules []map[string]any `yaml:"rules"`
		} `yaml:"alerts"`
	}
	if err := yaml.Unmarshal([]byte(got), &parsed); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range parsed.Alerts.Rules {
		names = append(names, r["name"].(string))
	}
	if strings.Join(names, ",") != "prune,container-down,cpu-spike,pm2-apps" {
		t.Fatalf("rules are %v:\n%s", names, got)
	}
}

// Two new rules in a file with no alerts.rules each found the key missing,
// and each wrote it.
func TestRuleSaveAddsSeveralRulesWhereThereWereNone(t *testing.T) {
	path := writeSaveFixture(t, handWritten)
	saveOne(t, path, Patch{Rules: []AlertRulePatch{
		{Name: "a", Metric: ruleStr("cpu"), Threshold: ruleNum(90), Action: ruleStr("notify")},
		{Name: "b", Metric: ruleStr("container"), Watch: ruleList("web"), Action: ruleStr("restart")},
	}})
	got := readFile(t, path)
	if strings.Count(got, "rules:") != 1 || !strings.Contains(got, "- name: a") || !strings.Contains(got, "- name: b") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestRuleSaveRefusesEveryWayToReachAnExecRule(t *testing.T) {
	for name, rule := range map[string]AlertRulePatch{
		"edit its threshold":     {Name: "prune", Threshold: ruleNum(90)},
		"move it off exec":       {Name: "prune", Action: ruleStr("notify")},
		"rename it":              {Name: "prune", Rename: "prune-old"},
		"remove it":              {Name: "prune", Remove: true},
		"rename another onto":    {Name: "disk-full", Rename: "prune"},
		"make a rule exec":       {Name: "disk-full", Action: ruleStr("exec")},
		"add an exec rule":       {Name: "new", Metric: ruleStr("cpu"), Threshold: ruleNum(90), Action: ruleStr("exec")},
		"add one by its name":    {Name: "prune", Metric: ruleStr("cpu"), Threshold: ruleNum(90), Action: ruleStr("notify")},
		"clear its cooldown":     {Name: "prune", Cooldown: ruleStr("")},
		"change what it watches": {Name: "prune", Watch: ruleList("x")},
	} {
		path := writeSaveFixture(t, rulesFile)
		err := saveErr(t, path, Patch{Rules: []AlertRulePatch{rule}})
		if !errors.Is(err, ErrExecRule) {
			t.Errorf("%s: got %v, want ErrExecRule", name, err)
		}
		if readFile(t, path) != rulesFile {
			t.Errorf("%s: the file changed", name)
		}
	}
}

// A rule with an exec key is locked even when its action is something else:
// changing the action is all it would take to run the command.
func TestRuleWithAnExecKeyIsLockedWhateverItsAction(t *testing.T) {
	file := strings.Replace(rulesFile, "    action: exec\n", "    action: notify\n", 1)
	path := writeSaveFixture(t, file)
	err := saveErr(t, path, Patch{Rules: []AlertRulePatch{{Name: "prune", Action: ruleStr("restart")}}})
	if !errors.Is(err, ErrExecRule) {
		t.Fatalf("got %v", err)
	}
}

// Rules written with anchors and merge keys share text: editing one can
// change another, an exec rule among them.
func TestRuleSaveRefusesRulesThatShareThroughAnchors(t *testing.T) {
	const file = `alerts:
  rules:
    - &base
      name: base
      metric: container
      watch: [web]
      action: notify
    - <<: *base
      name: fixer
      action: exec
      exec: systemctl restart web
`
	path := writeSaveFixture(t, file)
	err := saveErr(t, path, Patch{Rules: []AlertRulePatch{{Name: "base", Watch: ruleList("db")}}})
	if !errors.Is(err, ErrSharedRule) {
		t.Fatalf("got %v", err)
	}
	if readFile(t, path) != file {
		t.Fatal("the file changed")
	}
}

// A rules list that comes from an anchor elsewhere cannot be edited in place;
// a literal rules: key written beside a merge would hide every rule in it.
func TestRuleSaveRefusesARulesListMergedFromElsewhere(t *testing.T) {
	const file = `base: &base
  rules:
    - name: fixer
      metric: disk
      threshold: 95
      action: exec
      exec: /usr/local/bin/cleanup
alerts:
  <<: *base
  cpu: 90
`
	path := writeSaveFixture(t, file)
	err := saveErr(t, path, Patch{Rules: []AlertRulePatch{{Name: "new", Metric: ruleStr("cpu"), Threshold: ruleNum(90), Action: ruleStr("notify")}}})
	if err == nil {
		t.Fatalf("a rule was added over a merged exec rule:\n%s", readFile(t, path))
	}
	if readFile(t, path) != file {
		t.Fatal("the file changed")
	}
}

// Values go into the file through quoteIfNeeded. A line break that reached
// the file bare would end the line and start a key of the sender's choosing.
func TestRuleValuesCannotWriteKeysOfTheirOwn(t *testing.T) {
	for _, hostile := range []string{
		"x\n    exec: rm -rf /",
		"x\n    action: exec",
		"x\r\n    exec rm",
		"x\u2028exec: rm",
		"!!binary cm0gLXJmIC8=",
		"- exec",
		"x\x00y",
	} {
		path := writeSaveFixture(t, rulesFile)
		err := saveErr(t, path, Patch{Rules: []AlertRulePatch{
			{Name: "disk-full", Notify: ruleStr(hostile)},
			{Name: "container-down", Watch: ruleList("nginx", hostile)},
		}})
		got := readFile(t, path)
		if err != nil {
			if got != rulesFile {
				t.Errorf("%q: refused, but the file changed", hostile)
			}
			continue
		}
		var parsed struct {
			Alerts struct {
				Rules []map[string]any `yaml:"rules"`
			} `yaml:"alerts"`
		}
		if err := yaml.Unmarshal([]byte(got), &parsed); err != nil {
			t.Fatalf("%q: %v", hostile, err)
		}
		if len(parsed.Alerts.Rules) != 3 {
			t.Fatalf("%q: rules are now %v", hostile, parsed.Alerts.Rules)
		}
		first, last := parsed.Alerts.Rules[0], parsed.Alerts.Rules[2]
		if first["notify"] != hostile || first["action"] != "notify" || first["exec"] != nil {
			t.Errorf("%q: the first rule reads back as %v", hostile, first)
		}
		if watch := last["watch"].([]any); len(watch) != 2 || watch[1] != hostile || last["exec"] != nil {
			t.Errorf("%q: the last rule reads back as %v", hostile, last)
		}
	}
}

func TestAlertsIgnoreAndSustainRoundTrip(t *testing.T) {
	const file = `alerts:
  cpu: 90
  ignore: [nightly]   # stopped by cron
  sustain: 1m
servers: []
`
	path := writeSaveFixture(t, file)
	saveOne(t, path, Patch{Alerts: &AlertsPatch{Ignore: ruleList("nightly", "batch"), Sustain: ruleStr("90s")}})
	got := readFile(t, path)
	want := "alerts:\n  cpu: 90\n  ignore: [nightly, batch]   # stopped by cron\n  sustain: 90s\nservers: []\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}

	saveOne(t, path, Patch{Alerts: &AlertsPatch{Ignore: ruleList(), Sustain: ruleStr("")}})
	if got := readFile(t, path); got != "alerts:\n  cpu: 90\nservers: []\n" {
		t.Fatalf("clearing both left:\n%s", got)
	}
}

func TestAlertsIgnoreKeepsABlockListsIndentAndComment(t *testing.T) {
	const file = "alerts:\n  ignore:   # cron\n  - a\n  - b\n  cpu: 90\n"
	path := writeSaveFixture(t, file)
	saveOne(t, path, Patch{Alerts: &AlertsPatch{Ignore: ruleList("c")}})
	if got := readFile(t, path); got != "alerts:\n  ignore:   # cron\n  - c\n  cpu: 90\n" {
		t.Fatalf("got:\n%s", got)
	}
}

func TestRulePatchRefusesWhatValidateWould(t *testing.T) {
	for _, tc := range []struct {
		rule  AlertRulePatch
		field string
	}{
		{AlertRulePatch{Name: "disk-full", Metric: ruleStr("temperature")}, "alerts.rules[disk-full].metric"},
		{AlertRulePatch{Name: "disk-full", Threshold: ruleNum(120)}, "alerts.rules[disk-full].threshold"},
		{AlertRulePatch{Name: "disk-full", Action: ruleStr("reboot")}, "alerts.rules[disk-full].action"},
		{AlertRulePatch{Name: "disk-full", Kind: ruleStr("k8s")}, "alerts.rules[disk-full].kind"},
		{AlertRulePatch{Name: "disk-full", Cooldown: ruleStr("soon")}, "alerts.rules[disk-full].cooldown"},
		{AlertRulePatch{Name: "new", Threshold: ruleNum(90)}, "alerts.rules[new].metric"},
		{AlertRulePatch{Name: "disk-full"}, "alerts.rules[disk-full]: nothing to change"},
		{AlertRulePatch{Name: "new", Metric: ruleStr("cpu")}, "alerts.rules[new].action"},
		{AlertRulePatch{Name: "nope", Rename: "x"}, "alerts.rules[nope]"},
	} {
		path := writeSaveFixture(t, rulesFile)
		err := saveErr(t, path, Patch{Rules: []AlertRulePatch{tc.rule}})
		if err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%+v: got %v, want a refusal naming %s", tc.rule, err, tc.field)
		}
		if readFile(t, path) != rulesFile {
			t.Errorf("%+v: the file changed", tc.rule)
		}
	}
}

func TestAlertRuleLocksNamesExecAndSharedRules(t *testing.T) {
	locks, err := AlertRuleLocks([]byte(rulesFile))
	if err != nil {
		t.Fatal(err)
	}
	if !locks["prune"].Exec || locks["disk-full"].Locked() || locks["container-down"].Locked() {
		t.Fatalf("locks: %+v", locks)
	}
}

// watch reads ~/.homebutler/alerts.yaml only while the config file has no
// rule and no channel. A save that removed the last of both woke that file's
// rules, exec ones included, and one that added the first put them to sleep.
func TestSaveWillNotSwitchToOrFromTheLegacyRulesFile(t *testing.T) {
	legacy := filepath.Join(os.Getenv("HOME"), ".homebutler", "alerts.yaml")
	if err := os.MkdirAll(filepath.Dir(legacy), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("rules:\n  - name: wipe\n    metric: disk\n    threshold: 90\n    action: exec\n    exec: /usr/local/bin/wipe\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(legacy) })

	const lastRule = "alerts:\n  cpu: 90\n  rules:\n    - name: a\n      metric: cpu\n      threshold: 90\n      action: notify\n"
	path := writeSaveFixture(t, lastRule)
	if err := saveErr(t, path, Patch{Rules: []AlertRulePatch{{Name: "a", Remove: true}}}); !errors.Is(err, ErrLegacyRules) {
		t.Fatalf("removing the last rule: got %v", err)
	}

	path = writeSaveFixture(t, handWritten)
	err := saveErr(t, path, Patch{Notify: map[string]*NotifyPatch{"gotify": {Values: map[string]string{"url": "https://g.example.com"}, Secrets: map[string]*Secret{"token": SetSecret("x")}}}})
	if !errors.Is(err, ErrLegacyRules) {
		t.Fatalf("adding the first channel: got %v", err)
	}
	if readFile(t, path) != handWritten {
		t.Fatal("the file changed")
	}

	// A save that leaves the source where it was is not affected.
	path = writeSaveFixture(t, lastRule)
	saveOne(t, path, Patch{Rules: []AlertRulePatch{{Name: "a", Threshold: ruleNum(80)}}})
}

func TestRuleWatchNamesAreHeldToWatchAdd(t *testing.T) {
	for _, name := range []string{"-H", "--help", "/tmp/ecosystem.json", "a b", "getty@tty1"} {
		path := writeSaveFixture(t, rulesFile)
		err := saveErr(t, path, Patch{Rules: []AlertRulePatch{{Name: "container-down", Watch: ruleList("nginx", name)}}})
		if err == nil || !strings.Contains(err.Error(), "alerts.rules[container-down].watch[1]") {
			t.Errorf("%q: got %v", name, err)
		}
	}
}

// Each layer of the exec rule is tested on its own here, not only through
// Save, where the check on the result would catch what a layer above it
// missed and hide that it had.

func TestPatchValidationRefusesExecAsExec(t *testing.T) {
	err := Patch{Rules: []AlertRulePatch{{Name: "x", Action: ruleStr("exec")}}}.Validate()
	if !errors.Is(err, ErrExecRule) {
		t.Fatalf("got %v, want ErrExecRule", err)
	}
}

func TestAnExecKeyLocksARuleWhateverItsAction(t *testing.T) {
	locks, err := AlertRuleLocks([]byte("alerts:\n  rules:\n    - name: set\n      metric: cpu\n      action: notify\n      exec: /usr/local/bin/x\n    - name: empty\n      metric: cpu\n      action: notify\n      exec: \"\"\n    - name: plain\n      metric: cpu\n      action: notify\n    - <<: {exec: /usr/local/bin/y}\n      name: merged\n      metric: cpu\n      action: notify\n"))
	if err != nil {
		t.Fatal(err)
	}
	// merged gets its exec through a merge key, which only decoding sees.
	if !locks["set"].Exec || !locks["empty"].Exec || !locks["merged"].Exec || locks["plain"].Locked() {
		t.Fatalf("locks: %+v", locks)
	}
}

func TestRenamingOntoAnotherRuleIsRefusedByTheLockCheck(t *testing.T) {
	err := checkRuleLocks([]byte(rulesFile), []AlertRulePatch{{Name: "disk-full", Rename: "container-down"}})
	if err == nil || !strings.Contains(err.Error(), `already a rule called "container-down"`) {
		t.Fatalf("got %v", err)
	}
	if err := checkRuleLocks([]byte(rulesFile), []AlertRulePatch{{Name: "disk-full", Rename: "disk-full-2"}}); err != nil {
		t.Fatalf("a free name: %v", err)
	}
}
