package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func f64(v float64) *float64 { return &v }

// A config file is written by a person. Saving one value must not reformat
// their file, drop their comments, or delete the keys this version does not
// recognise — which is what regenerating it from a struct would do.
const handWritten = `# my homelab
servers:
  - name: nas          # the noisy one
    host: 192.168.1.20
    local: false

alerts:
  cpu: 90
  # memory is deliberately low here
  memory: 70
  disk: 90

# not a key homebutler knows about
experimental:
  something: true
`

func writeSaveFixture(t *testing.T, contents string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return path
}

func saveOne(t *testing.T, path string, patch Patch) {
	t.Helper()
	rev, err := ReadRevision(path)
	if err != nil {
		t.Fatalf("revision: %v", err)
	}
	if err := Save(path, rev, patch); err != nil {
		t.Fatalf("save: %v", err)
	}
}

func TestSaveChangesOnlyTheLineItWasAskedTo(t *testing.T) {
	path := writeSaveFixture(t, handWritten)
	saveOne(t, path, Patch{Alerts: &AlertsPatch{CPU: f64(75)}})

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	before := strings.Split(handWritten, "\n")
	got := strings.Split(string(after), "\n")
	if len(before) != len(got) {
		t.Fatalf("line count changed from %d to %d:\n%s", len(before), len(got), after)
	}

	var changed []string
	for i := range before {
		if before[i] != got[i] {
			changed = append(changed, before[i]+"  ->  "+got[i])
		}
	}
	if len(changed) != 1 {
		t.Fatalf("expected one changed line, got %d:\n  %s", len(changed), strings.Join(changed, "\n  "))
	}
	if !strings.Contains(changed[0], "75") {
		t.Fatalf("the changed line is not the threshold: %s", changed[0])
	}
}

func TestSaveKeepsCommentsAndUnknownKeys(t *testing.T) {
	path := writeSaveFixture(t, handWritten)
	saveOne(t, path, Patch{Alerts: &AlertsPatch{Memory: f64(80)}})

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(after)

	for _, want := range []string{
		"# my homelab",
		"# the noisy one",
		"# memory is deliberately low here",
		"# not a key homebutler knows about",
		"experimental:",
		"something: true",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("save dropped %q:\n%s", want, text)
		}
	}
}

// Someone with the dashboard open and an editor in another window is ordinary.
// Their edit must not be discarded by a save that never saw it.
func TestSaveRefusesAFileThatChangedSinceItWasRead(t *testing.T) {
	path := writeSaveFixture(t, handWritten)

	rev, err := ReadRevision(path)
	if err != nil {
		t.Fatal(err)
	}

	edited := strings.Replace(handWritten, "disk: 90", "disk: 55", 1)
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}

	err = Save(path, rev, Patch{Alerts: &AlertsPatch{CPU: f64(75)}})
	if !errors.Is(err, ErrStale) {
		t.Fatalf("expected ErrStale, got %v", err)
	}

	after, _ := os.ReadFile(path)
	if !strings.Contains(string(after), "disk: 55") {
		t.Fatal("the hand edit was overwritten")
	}
}

func TestSaveAcceptsAFileThatHasNotChanged(t *testing.T) {
	path := writeSaveFixture(t, handWritten)
	rev, err := ReadRevision(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(path, rev, Patch{Alerts: &AlertsPatch{CPU: f64(75)}}); err != nil {
		t.Fatalf("save: %v", err)
	}
}

// A config kept in a dotfiles repository is usually a symlink. Renaming onto
// the link replaces it with a regular file and detaches it from the repo.
func TestSaveWritesThroughASymlink(t *testing.T) {
	real := writeSaveFixture(t, handWritten)

	linkDir := t.TempDir()
	link := filepath.Join(linkDir, "config.yaml")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	saveOne(t, link, Patch{Alerts: &AlertsPatch{Disk: f64(80)}})

	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the symlink was replaced by a regular file")
	}

	contents, err := os.ReadFile(real)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contents), "disk: 80") {
		t.Fatalf("the change did not reach the real file:\n%s", contents)
	}
}

func TestSaveKeepsThePermissionsTightAndDoesNotLoosenThem(t *testing.T) {
	path := writeSaveFixture(t, handWritten)
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}

	saveOne(t, path, Patch{Alerts: &AlertsPatch{CPU: f64(75)}})

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o400 {
		t.Fatalf("permissions changed from 0400 to %04o", perm)
	}
}

func TestSaveTightensAFileThatWasTooOpen(t *testing.T) {
	path := writeSaveFixture(t, handWritten)
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}

	saveOne(t, path, Patch{Alerts: &AlertsPatch{CPU: f64(75)}})

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 for a file that was world-readable, got %04o", perm)
	}
}

func TestSaveAddsASectionThatWasNotThere(t *testing.T) {
	path := writeSaveFixture(t, "servers:\n  - name: nas\n    host: 192.168.1.20\n")
	saveOne(t, path, Patch{Alerts: &AlertsPatch{CPU: f64(85)}})

	after, _ := os.ReadFile(path)
	if !strings.Contains(string(after), "alerts:") || !strings.Contains(string(after), "cpu: 85") {
		t.Fatalf("the section was not added:\n%s", after)
	}
	if !strings.Contains(string(after), "name: nas") {
		t.Fatalf("the existing content was lost:\n%s", after)
	}
}

func TestSaveRejectsAPatchThatChangesNothing(t *testing.T) {
	path := writeSaveFixture(t, handWritten)
	rev, _ := ReadRevision(path)
	if err := Save(path, rev, Patch{}); err == nil {
		t.Fatal("expected an empty patch to be refused")
	}
}

// A threshold is written the way a person writes one.
func TestSaveWritesNumbersWithoutTrailingZeroes(t *testing.T) {
	path := writeSaveFixture(t, handWritten)
	saveOne(t, path, Patch{Alerts: &AlertsPatch{CPU: f64(92.5), Memory: f64(80)}})

	after, _ := os.ReadFile(path)
	text := string(after)
	if !strings.Contains(text, "cpu: 92.5") {
		t.Errorf("expected cpu: 92.5:\n%s", text)
	}
	if !strings.Contains(text, "memory: 80") || strings.Contains(text, "memory: 80.0") {
		t.Errorf("expected memory: 80 rather than 80.0:\n%s", text)
	}
}

// The saved file has to be one homebutler will load back.
func TestSavedFileLoadsAgain(t *testing.T) {
	path := writeSaveFixture(t, handWritten)
	saveOne(t, path, Patch{Alerts: &AlertsPatch{CPU: f64(75), Memory: f64(80), Disk: f64(85)}})

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("the saved file does not load: %v", err)
	}
	if cfg.Alerts.CPU != 75 || cfg.Alerts.Memory != 80 || cfg.Alerts.Disk != 85 {
		t.Fatalf("thresholds did not round-trip: %+v", cfg.Alerts)
	}
}

// The pre-write validation is not decoration: a save that would produce a file
// homebutler then refuses has to fail before it replaces anything. Flapping
// thresholds are the reachable error today — a negative one is rejected by
// Validate — and a save carrying that shape in the file it is editing must not
// go through.
func TestSaveRefusesWhenTheResultWouldBeInvalid(t *testing.T) {
	path := writeSaveFixture(t, `alerts:
  cpu: 90
watch:
  flapping:
    short_threshold: -3
`)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	rev, err := ReadRevision(path)
	if err != nil {
		t.Fatal(err)
	}
	err = Save(path, rev, Patch{Alerts: &AlertsPatch{CPU: f64(75)}})
	if err == nil {
		t.Fatal("expected the save to be refused")
	}
	if !strings.Contains(err.Error(), "refusing to save") {
		t.Fatalf("unexpected error: %v", err)
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("the file was changed by a save that was refused")
	}
}

// A section that does not exist yet is written once, however many keys the
// patch carries. Appending per key produced two `alerts:` mappings, and the
// duplicate was only caught by the validation at the end — so the save was
// refused and a perfectly ordinary dashboard action failed.
func TestSaveWritesANewSectionOnceForSeveralKeys(t *testing.T) {
	for _, tc := range []struct {
		name     string
		existing string
	}{
		{"a file without the section", "servers: []\n"},
		{"a file that is empty", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeSaveFixture(t, tc.existing)
			saveOne(t, path, Patch{Alerts: &AlertsPatch{CPU: f64(75), Memory: f64(60)}})

			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Count(string(after), "alerts:"); got != 1 {
				t.Fatalf("expected one alerts section, got %d:\n%s", got, after)
			}

			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("the saved file does not load: %v", err)
			}
			if cfg.Alerts.CPU != 75 || cfg.Alerts.Memory != 60 {
				t.Fatalf("values did not round-trip: %+v", cfg.Alerts)
			}
		})
	}
}

// An added key lines up with the keys already in that section, not with
// whatever indentation the first indented line of the file happens to use.
func TestSaveIndentsANewKeyLikeItsSiblings(t *testing.T) {
	path := writeSaveFixture(t, "servers:\n  - name: a\n    host: 10.0.0.2\nalerts:\n    cpu: 90\n")
	saveOne(t, path, Patch{Alerts: &AlertsPatch{Memory: f64(60)}})

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(after), "\n    memory: 60") {
		t.Fatalf("the new key does not match its siblings' indent:\n%s", after)
	}
}

// A config written on Windows and copied to a Pi carries CRLF. Mixing the two
// in one file shows up much later as a diff nobody can explain.
func TestSaveKeepsCarriageReturns(t *testing.T) {
	path := writeSaveFixture(t, "alerts:\r\n  cpu: 90\r\n  disk: 90\r\n")
	saveOne(t, path, Patch{Alerts: &AlertsPatch{CPU: f64(75), Memory: f64(60)}})

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(after)

	if strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\n") {
		t.Fatalf("the file has mixed line endings:\n%q", text)
	}
	if !strings.Contains(text, "cpu: 75\r\n") {
		t.Fatalf("the edited line lost its carriage return:\n%q", text)
	}
	if !strings.Contains(text, "memory: 60\r\n") {
		t.Fatalf("the inserted line has no carriage return:\n%q", text)
	}
}

// A section on one line cannot be edited at a position without rewriting the
// line, so it is refused by name rather than failing later as "invalid".
func TestSaveRefusesASectionWrittenOnOneLine(t *testing.T) {
	path := writeSaveFixture(t, "alerts: {cpu: 90, memory: 85}\n")
	rev, err := ReadRevision(path)
	if err != nil {
		t.Fatal(err)
	}

	err = Save(path, rev, Patch{Alerts: &AlertsPatch{CPU: f64(75)}})
	if !errors.Is(err, ErrFlowStyle) {
		t.Fatalf("expected ErrFlowStyle, got %v", err)
	}
}

// A refusal has to say what is wrong, because #154 puts it in front of a
// person who has to decide what to do about it.
func TestSaveRefusalNamesTheProblem(t *testing.T) {
	path := writeSaveFixture(t, "alerts:\n  cpu: 90\nwatch:\n  flapping:\n    short_threshold: -3\n")
	rev, err := ReadRevision(path)
	if err != nil {
		t.Fatal(err)
	}

	err = Save(path, rev, Patch{Alerts: &AlertsPatch{CPU: f64(75)}})
	if err == nil {
		t.Fatal("expected a refusal")
	}
	if !strings.Contains(err.Error(), "flapping") {
		t.Fatalf("the refusal does not name the field: %v", err)
	}
}

func TestSaveWritesANotifyChannelThatWasNotThere(t *testing.T) {
	path := writeSaveFixture(t, "alerts:\n  cpu: 90\n")
	saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{
		"ntfy": {
			Values:  map[string]string{"url": "https://ntfy.sh"},
			Secrets: map[string]*Secret{"topic": SetSecret("a-topic-nobody-guesses")},
		},
	}})

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("the saved file does not load: %v", err)
	}
	if cfg.Notify.Ntfy == nil || cfg.Notify.Ntfy.URL != "https://ntfy.sh" || cfg.Notify.Ntfy.Topic != "a-topic-nobody-guesses" {
		t.Fatalf("the channel did not round-trip: %+v", cfg.Notify.Ntfy)
	}
}

// A patch that names one setting of a channel leaves the channel's other
// settings, including its credential, exactly as they were.
func TestSaveLeavesTheCredentialsItWasNotGiven(t *testing.T) {
	path := writeSaveFixture(t, `notify:
  ntfy:
    url: https://ntfy.sh
    topic: the-original-topic
    token: tk_original
`)
	saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{
		"ntfy": {Values: map[string]string{"url": "https://ntfy.example.com"}},
	}})

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Notify.Ntfy.URL != "https://ntfy.example.com" {
		t.Fatalf("the url was not changed: %q", cfg.Notify.Ntfy.URL)
	}
	if cfg.Notify.Ntfy.Topic != "the-original-topic" || cfg.Notify.Ntfy.Token != "tk_original" {
		t.Fatalf("a credential nobody sent was changed: %+v", cfg.Notify.Ntfy)
	}
}

// An empty input box sends an empty string, and reading that as "delete the
// token" would destroy a working setup because somebody changed a URL on the
// same page. Clearing is its own call.
func TestSaveSeparatesClearingACredentialFromNotSendingOne(t *testing.T) {
	const fixture = `notify:
  gotify:
    url: https://gotify.example.com
    token: AoriginalToken
`
	t.Run("not sent leaves it alone", func(t *testing.T) {
		path := writeSaveFixture(t, fixture)
		saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{
			"gotify": {Values: map[string]string{"url": "https://new.example.com"}},
		}})
		cfg, _ := Load(path)
		if cfg.Notify.Gotify.Token != "AoriginalToken" {
			t.Fatalf("token changed to %q", cfg.Notify.Gotify.Token)
		}
	})

	t.Run("cleared removes it", func(t *testing.T) {
		path := writeSaveFixture(t, fixture)
		saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{
			"gotify": {Secrets: map[string]*Secret{"token": ClearSecret()}},
		}})
		cfg, _ := Load(path)
		if cfg.Notify.Gotify.Token != "" {
			t.Fatalf("token was not cleared: %q", cfg.Notify.Gotify.Token)
		}
	})
}

func TestSaveRemovesAWholeChannel(t *testing.T) {
	path := writeSaveFixture(t, `notify:
  telegram:
    bot_token: "123:abc"
    chat_id: "456"
  gotify:
    url: https://gotify.example.com
    token: AToken
`)
	saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{"gotify": {Remove: true}}})

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Notify.Gotify != nil {
		t.Fatalf("the channel is still there: %+v", cfg.Notify.Gotify)
	}
	if cfg.Notify.Telegram == nil || cfg.Notify.Telegram.ChatID != "456" {
		t.Fatalf("removing one channel disturbed another: %+v", cfg.Notify.Telegram)
	}
}

// A token that starts with digits and holds a colon is not a string unless it
// is quoted, and a Telegram bot token is exactly that shape.
func TestSaveQuotesValuesThatWouldNotReadBackAsStrings(t *testing.T) {
	path := writeSaveFixture(t, "alerts:\n  cpu: 90\n")
	saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{
		"telegram": {
			Values:  map[string]string{"chat_id": "123456789"},
			Secrets: map[string]*Secret{"bot_token": SetSecret("7654321:AAH-not-a-real-token")},
		},
	}})

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("the saved file does not load: %v", err)
	}
	if cfg.Notify.Telegram.BotToken != "7654321:AAH-not-a-real-token" {
		t.Fatalf("the token did not round-trip: %q", cfg.Notify.Telegram.BotToken)
	}
	if cfg.Notify.Telegram.ChatID != "123456789" {
		t.Fatalf("the chat id did not round-trip as a string: %q", cfg.Notify.Telegram.ChatID)
	}
}

// A caller mistake is caught before the file is read, so it cannot half-apply.
func TestPatchValidationRejectsWhatIsNotAChannelOrASetting(t *testing.T) {
	cases := map[string]Patch{
		"a channel that does not exist": {Notify: map[string]*NotifyPatch{
			"pushover": {Values: map[string]string{"url": "x"}},
		}},
		"a setting the channel does not have": {Notify: map[string]*NotifyPatch{
			"ntfy": {Values: map[string]string{"chat_id": "x"}},
		}},
		"a credential sent as a plain value": {Notify: map[string]*NotifyPatch{
			"gotify": {Values: map[string]string{"token": "AToken"}},
		}},
		"a plain value sent as a credential": {Notify: map[string]*NotifyPatch{
			"gotify": {Secrets: map[string]*Secret{"url": SetSecret("https://x")}},
		}},
	}
	for name, patch := range cases {
		t.Run(name, func(t *testing.T) {
			if err := patch.Validate(); err == nil {
				t.Fatal("expected the patch to be refused")
			}
		})
	}
}

// The second channel is the ordinary case, and it was the broken one: writing
// the whole path again put a second `notify:` in the file, the result no
// longer parsed, and the save was refused. Nothing could be added to a section
// that already existed.
func TestSaveAddsAChannelBesideOneThatIsAlreadyThere(t *testing.T) {
	path := writeSaveFixture(t, `# hand written
notify:
  ntfy:
    url: https://ntfy.sh
    topic: keep-me
`)
	saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{
		"gotify": {
			Values:  map[string]string{"url": "https://gotify.example.com"},
			Secrets: map[string]*Secret{"token": SetSecret("tk_1")},
		},
	}})

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("the saved file does not load: %v", err)
	}
	if cfg.Notify.Gotify == nil || cfg.Notify.Gotify.Token != "tk_1" {
		t.Fatalf("the new channel is not there: %+v", cfg.Notify.Gotify)
	}
	if cfg.Notify.Ntfy == nil || cfg.Notify.Ntfy.Topic != "keep-me" {
		t.Fatalf("the channel that was already there is gone: %+v", cfg.Notify.Ntfy)
	}

	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(saved), "notify:") != 1 {
		t.Fatalf("the file has more than one notify section:\n%s", saved)
	}
}

// Removing one channel removes one channel. The section end was found by
// running on while lines began with a space, which ran straight through the
// channel below into the rest of the file.
func TestSaveRemovesOnlyTheChannelItWasAskedTo(t *testing.T) {
	path := writeSaveFixture(t, `notify:
  ntfy:
    url: https://ntfy.sh
    topic: keep-me
  gotify:
    url: https://gotify.example.com
    token: tk_1

alerts:
  cpu: 90
`)
	saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{"ntfy": {Remove: true}}})

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("the saved file does not load: %v", err)
	}
	if cfg.Notify.Ntfy != nil {
		t.Fatalf("ntfy was not removed: %+v", cfg.Notify.Ntfy)
	}
	if cfg.Notify.Gotify == nil || cfg.Notify.Gotify.Token != "tk_1" {
		t.Fatalf("the channel below it went as well: %+v", cfg.Notify.Gotify)
	}
	if cfg.Alerts.CPU != 90 {
		t.Fatalf("the rest of the file went as well: alerts.cpu is %v", cfg.Alerts.CPU)
	}
}

// A section emptied by removing its last channel is still a key in the file,
// and a channel added afterwards belongs under it rather than under a second
// copy of it.
func TestSaveFillsASectionThatWasLeftEmpty(t *testing.T) {
	path := writeSaveFixture(t, "alerts:\n  cpu: 90\n\nnotify:\n")
	saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{
		"gotify": {
			Values:  map[string]string{"url": "https://gotify.example.com"},
			Secrets: map[string]*Secret{"token": SetSecret("tk_1")},
		},
	}})

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("the saved file does not load: %v", err)
	}
	if cfg.Notify.Gotify == nil || cfg.Notify.Gotify.URL != "https://gotify.example.com" {
		t.Fatalf("the channel did not round-trip: %+v", cfg.Notify.Gotify)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(saved), "notify:") != 1 {
		t.Fatalf("the file has more than one notify section:\n%s", saved)
	}
}

// A threshold saved from the dashboard keeps the alerts keys it does not
// edit: the ignore list from #338, and the rules watch reads.
func TestSavingAThresholdKeepsIgnoreAndRules(t *testing.T) {
	body := "alerts:\n  cpu: 90\n  ignore:\n    - nightly-job\n  rules:\n    - name: web\n      metric: container\n      watch: [nginx]\n      action: notify\n"
	path := writeSaveFixture(t, body)
	saveOne(t, path, Patch{Alerts: &AlertsPatch{CPU: f64(75)}})

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(body, "cpu: 90", "cpu: 75", 1)
	if string(after) != want {
		t.Fatalf("want only the cpu line changed:\n%s\ngot:\n%s", want, after)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Alerts.Ignore) != 1 || cfg.Alerts.Ignore[0] != "nightly-job" {
		t.Fatalf("ignore read back as %v", cfg.Alerts.Ignore)
	}
}

// Two channels in a file with no notify: each found notify missing and each
// wrote it, and the save was refused because the result no longer parsed.
func TestSaveAddsTwoChannelsWhereThereWereNone(t *testing.T) {
	path := writeSaveFixture(t, handWritten)
	saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{
		"ntfy":   {Values: map[string]string{"url": "https://ntfy.sh"}, Secrets: map[string]*Secret{"topic": SetSecret("t")}},
		"gotify": {Values: map[string]string{"url": "https://gotify.example.com"}, Secrets: map[string]*Secret{"token": SetSecret("g")}},
	}})
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Notify.Ntfy == nil || cfg.Notify.Gotify == nil {
		t.Fatalf("read back %+v", cfg.Notify)
	}
}

// A value the dashboard wrote quoted, because it had a space in it, was cut at
// the space on the next save, and the result did not parse.
func TestSaveReplacesAQuotedValueWhole(t *testing.T) {
	path := writeSaveFixture(t, "notify:\n  ntfy:\n    url: https://ntfy.sh\n    topic: \"my #topic\"   # shared\n")
	saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{"ntfy": {Secrets: map[string]*Secret{"topic": SetSecret("other topic")}}}})
	saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{"ntfy": {Secrets: map[string]*Secret{"topic": SetSecret("third")}}}})
	if got := readFile(t, path); got != "notify:\n  ntfy:\n    url: https://ntfy.sh\n    topic: third   # shared\n" {
		t.Fatalf("got:\n%s", got)
	}
	path = writeSaveFixture(t, "notify:\n  ntfy:\n    url: https://ntfy.sh\n    topic: 'it''s mine'\n")
	saveOne(t, path, Patch{Notify: map[string]*NotifyPatch{"ntfy": {Secrets: map[string]*Secret{"topic": SetSecret("t")}}}})
	if got := readFile(t, path); got != "notify:\n  ntfy:\n    url: https://ntfy.sh\n    topic: t\n" {
		t.Fatalf("got:\n%s", got)
	}
}
