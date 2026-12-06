package chat

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/capability"
)

// digestHarness is a chat with a digest at hh:mm, on the harness clock
// (2026-12-06 09:00 UTC).
func digestHarness(t *testing.T, hour, minute int, allowed ...int64) *harness {
	t.Helper()
	return newHarnessWith(t, capability.RiskRead, func(o *Options) {
		o.Digest = &DigestOptions{Hour: hour, Minute: minute}
	}, allowed...)
}

// restarted is a second chat on the same audit log and state, the way a
// restarted process finds them.
func (h *harness) restarted() *Bot {
	h.t.Helper()
	b, err := New(Options{
		Token: testToken, APIURL: h.tg.srv.URL, AllowedUsers: h.bot.allowed, MaxRisk: h.bot.maxRisk,
		Tools: h.tools, AuditPath: h.audit, Log: h.log, Now: h.clock.Now,
		Digest: h.bot.digest,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return b
}

func (h *harness) digests() []sentMessage {
	var out []sentMessage
	for _, m := range h.tg.sentMessages() {
		if strings.HasPrefix(m.Text, "📋 Daily digest") {
			out = append(out, m)
		}
	}
	return out
}

func TestDigestIsSentOncePerDayAndNotAgainAfterARestart(t *testing.T) {
	h := digestHarness(t, 8, 30, alice, bob)
	if !h.bot.digestTick(t.Context()) {
		t.Fatal("the 08:30 digest was not sent at 09:00")
	}
	if got := h.digests(); len(got) != 2 || got[0].ChatID != aliceDM || got[1].ChatID != bobDM {
		t.Fatalf("digests %+v; want one to each allowed user", got)
	}
	if h.bot.digestTick(t.Context()) {
		t.Fatal("the same digest was sent twice")
	}

	// A restart a minute later finds it sent.
	h.clock.Advance(time.Minute)
	again := h.restarted()
	if again.digestTick(t.Context()) || len(h.digests()) != 2 {
		t.Fatal("a restart sent the digest again")
	}

	info, err := os.Stat(filepath.Join(filepath.Dir(h.audit), digestStateFile))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("digest state is %04o; want 0600", info.Mode().Perm())
	}

	// The next day's goes out at its time, not before.
	h.clock.Advance(23*time.Hour - 2*time.Minute) // 2026-12-07 07:59
	if again.digestTick(t.Context()) {
		t.Fatal("tomorrow's digest went out early")
	}
	h.clock.Advance(31 * time.Minute) // 08:30
	if !again.digestTick(t.Context()) || len(h.digests()) != 4 {
		t.Fatalf("tomorrow's digest: %d sent", len(h.digests()))
	}
}

// A digest more than an hour late is skipped, and days the chat was not
// running are not sent in a burst: one digest, for the latest slot.
func TestMissedDigestsAreNotReplayed(t *testing.T) {
	h := digestHarness(t, 7, 0)
	if h.bot.digestTick(t.Context()) {
		t.Fatal("a digest two hours late was sent")
	}
	if _, err := os.Stat(h.bot.digestPath); err == nil {
		t.Error("a skipped digest was recorded as sent")
	}

	h2 := digestHarness(t, 8, 30)
	// Last sent five days ago.
	if err := h2.bot.saveSlot(time.Date(2026, 12, 1, 8, 30, 0, 0, time.UTC), nil); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		h2.bot.digestTick(t.Context())
	}
	if n := len(h2.digests()); n != 1 {
		t.Fatalf("%d digests after five missed days; want one", n)
	}
	if !strings.Contains(h2.digests()[0].Text, "since the last digest, Tue 1 Dec 08:30") {
		t.Errorf("digest:\n%s", h2.digests()[0].Text)
	}
}

// A state file that cannot be read sends nothing: it cannot say what was
// sent, so it cannot keep a restart from sending it again.
func TestDigestWithAnUnreadableStateSendsNothing(t *testing.T) {
	h := digestHarness(t, 8, 30)
	if err := os.MkdirAll(filepath.Dir(h.bot.digestPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.bot.digestPath, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if h.bot.digestTick(t.Context()) || len(h.digests()) != 0 {
		t.Fatal("a digest was sent with an unreadable state")
	}
	if !strings.Contains(h.log.String(), "no digest is sent until the digest state can be read") {
		t.Errorf("log: %s", h.log.String())
	}
}

func TestDigestSaysWhatTheToolsSaid(t *testing.T) {
	h := digestHarness(t, 8, 30)
	h.tools.answers = map[string]any{"watch_history": []map[string]any{
		{"id": "a", "container": "nextcloud", "detected_at": "2026-12-06T03:10:00Z",
			"crash_analysis": map[string]any{"reason": "killed for running out of memory"}},
		{"id": "b", "container": "postgres", "detected_at": "2026-12-01T03:10:00Z"}, // before the window
	}}
	h.bot.digestTick(t.Context())
	text := h.digests()[0].Text
	for _, want := range []string{
		"Needs attention",
		"• Latest backup is older than expected",
		"Changed since",
		"Incidents",
		"• nextcloud crashed at Sun 03:10: killed for running out of memory",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the digest does not say %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "postgres") {
		t.Error("an incident from before the window is in the digest")
	}
	// The heading says these need attention; a warning is not marked again.
	if strings.Contains(text, "• ⚠️") {
		t.Errorf("a warning under Needs attention is marked twice:\n%s", text)
	}
	// Reads only, and report without saving.
	for _, c := range h.tools.executed() {
		if c.Risk != capability.RiskRead {
			t.Errorf("the digest ran %s at %s", c.Tool, c.Risk)
		}
		if c.Tool == "report" && c.Args["no_save"] != true {
			t.Error("the digest's report saved a snapshot")
		}
	}
}

func TestDigestWordedByAHostedModelGetsNoLogs(t *testing.T) {
	fm := newFakeModel(t, ProviderAnthropic, say("Two warnings from doctor; nothing restarted."))
	h := newHarnessWith(t, capability.RiskRead, func(o *Options) {
		o.Digest = &DigestOptions{Hour: 8, Minute: 30}
		o.Model = &ModelOptions{Provider: ProviderAnthropic, Model: "test-model", APIKey: testAPIKey, BaseURL: fm.srv.URL}
	})
	h.tools.answers = map[string]any{"watch_history": []map[string]any{
		{"id": "a", "container": "nextcloud", "detected_at": "2026-12-06T03:10:00Z", "post_logs": "SECRET_LOG_LINE"},
	},
		// A result that grew a log field: withheld like any other.
		"doctor": map[string]any{"status": "warn", "findings": []map[string]any{
			{"severity": "warn", "category": "backup", "title": "drill failed", "logs": "SECRET_LOG_LINE from the drill"},
		}},
	}
	h.bot.digestTick(t.Context())
	if strings.Contains(fm.raw(0), "SECRET_LOG_LINE") {
		t.Fatal("a hosted model was sent logs in the digest")
	}
	if text := h.digests()[0].Text; !strings.Contains(text, "Two warnings from doctor; nothing restarted.") {
		t.Errorf("digest:\n%s", text)
	}
}

func TestDigestSlot(t *testing.T) {
	d := DigestOptions{Hour: 8, Minute: 0}
	at := func(s string) time.Time {
		t.Helper()
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for now, want := range map[string]string{
		"2026-12-06T07:59:59Z": "2026-12-05T08:00:00Z",
		"2026-12-06T08:00:00Z": "2026-12-06T08:00:00Z",
		"2026-12-06T23:00:00Z": "2026-12-06T08:00:00Z",
		"2026-01-01T03:00:00Z": "2025-12-31T08:00:00Z",
	} {
		if got := d.slotFor(at(now)); !got.Equal(at(want)) {
			t.Errorf("slot at %s is %s; want %s", now, got, want)
		}
	}
}
