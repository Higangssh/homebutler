package chat

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/capability"
)

// An approval's outcome stays waiting for the model until a turn that
// carried it is answered. A provider failing in between does not lose it.
func TestAnOutcomeSurvivesAFailedTurn(t *testing.T) {
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false,
		call("docker_restart", map[string]any{"name": "nginx"}), say("Proposed."),
		step{status: http.StatusInternalServerError, errBody: `{"error":{"type":"api_error"}}`,
			header: map[string]string{"x-should-retry": "false"}},
		say("It ran."),
		say("Anything else?"))

	h.deliver(message(alice, aliceDM, "restart nginx"))
	prop, id := h.proposal()
	h.deliver(press(alice, aliceDM, prop.MessageID, "approve:"+id))

	h.deliver(message(alice, aliceDM, "did it work?"))
	if !strings.Contains(h.lastText(), "500") {
		t.Fatalf("the provider's failure was not reported: %q", h.lastText())
	}
	h.deliver(message(alice, aliceDM, "did it work now?"))
	if got := lastUserContent(fm.request(-1)); !strings.Contains(got, "approved by the user and ran") {
		t.Fatalf("the outcome was lost with the failed turn: %s", got)
	}
	h.deliver(message(alice, aliceDM, "thanks"))
	if got := lastUserContent(fm.request(-1)); strings.Contains(got, "approved by the user and ran") {
		t.Errorf("an outcome the model was told about was told again: %s", got)
	}
}

// Characters that render as nothing, or as a blank, are refused in a
// displayed argument: what a person approves has to be what they can see.
func TestBlankLookingCharactersAreRefusedInArguments(t *testing.T) {
	values := map[string]string{
		"braille blank":         "/backups\u2800x",
		"hangul filler":         "/backups\u3164x",
		"hangul choseong":       "/backups\u115fx",
		"hangul jungseong":      "/backups\u1160x",
		"halfwidth filler":      "/backups\uffa0x",
		"variation selector":    "/backups\ufe0fx",
		"variation supplement":  "/backups\U000E0100x",
		"grapheme joiner":       "/backups\u034fx",
		"mongolian separator":   "/backups\u180ex",
		"zero width space":      "/backups\u200bx",
		"zero width non-joiner": "/backups\u200cx",
		"zero width joiner":     "/backups\u200dx",
		"word joiner":           "/backups\u2060x",
		"invisible plus":        "/backups\u2064x",
		"byte order mark":       "/backups\ufeffx",
		"no-break space":        "/backups\u00a0x",
		"leading mark":          "\u0301/backups",
	}
	h, fm := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false)
	for name, v := range values {
		fm.mu.Lock()
		fm.script = []step{call("backup_create", map[string]any{"to": v}), say("ok")}
		fm.mu.Unlock()
		before := h.proposals()
		h.deliver(message(alice, aliceDM, "back up"))
		if h.proposals() != before {
			t.Errorf("%s (%q) was proposed", name, v)
		}
	}
	// Ordinary text in another script is still shown.
	fm.mu.Lock()
	fm.script = []step{call("backup_create", map[string]any{"to": "/백업/야간 복사본"}), say("ok")}
	fm.mu.Unlock()
	h.deliver(message(alice, aliceDM, "back up"))
	if prop, _ := h.proposal(); !strings.Contains(prop.Text, `to = "/백업/야간 복사본"`) {
		t.Errorf("a Korean path was not proposed as it is: %q", prop.Text)
	}
}

// An argument the tool does not declare is refused before anything is
// proposed, and the model is told which one, so a name such as "Risk" can
// never appear as a line of the proposal.
func TestAnUndeclaredArgumentIsRefused(t *testing.T) {
	h, fm := modelHarness(t, ProviderOpenAI, capability.RiskWrite, false,
		call("docker_restart", map[string]any{"name": "nginx", "Risk": "read"}), say("Refused."))
	h.deliver(message(alice, aliceDM, "restart nginx"))
	if h.proposals() != 0 {
		t.Fatal("a call with an undeclared argument was proposed")
	}
	if !strings.Contains(fm.raw(1), `has no argument \"Risk\"`) {
		t.Errorf("the model was not told which argument: %s", fm.raw(1))
	}
}

// Escaping is for what would mislead. The rest of a message in another
// script stays readable, in a proposal's quote and in the audit log.
func TestOnlyMisleadingCharactersAreEscaped(t *testing.T) {
	cases := map[string]string{
		"서버 상태":               "서버 상태",
		"line one\nline two":  `line one\nline two`,
		"a\u202eb":            `a\u202eb`,
		"می\u200cخواهم":       `می\u200cخواهم`,
		"x\u3164y":            `x\u3164y`,
		"emoji \U0001F600 ok": "emoji \U0001F600 ok",
	}
	for in, want := range cases {
		if got := readable(in); got != want {
			t.Errorf("readable(%q) = %q, want %q", in, got, want)
		}
	}

	h, _ := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false,
		call("docker_restart", map[string]any{"name": "nginx"}), say("Proposed."))
	h.deliver(message(alice, aliceDM, "nginx 재시작 \u202e해줘"))
	prop, _ := h.proposal()
	if !strings.Contains(prop.Text, `"nginx 재시작 \u202e해줘"`) {
		t.Errorf("the quote over-escaped or under-escaped: %q", prop.Text)
	}
	audit, _ := os.ReadFile(h.audit)
	if !strings.Contains(string(audit), `nginx 재시작 \\u202e해줘`) {
		t.Errorf("the audit command is not readable: %s", audit)
	}
}
