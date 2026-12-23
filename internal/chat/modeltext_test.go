package chat

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/Higangssh/homebutler/internal/capability"
)

func TestModelTextSetsAFewMarksAndLeavesTheRest(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"bold", "**nginx** is up", "<b>nginx</b> is up"},
		{"bold before Korean", "**nginx**는 정상", "<b>nginx</b>는 정상"},
		{"two on a line", "**a** and **b**", "<b>a</b> and <b>b</b>"},
		{"code", "run `docker ps -a` there", "run <code>docker ps -a</code> there"},
		{"no code inside bold", "**the `web` app**", "<b>the web app</b>"},
		{"no bold inside code", "`**x**`", "<code>**x**</code>"},
		{"list", "- one\n* two\n• three", "• one\n• two\n• three"},
		{"nested list", "- one\n  - two\n\t- three", "• one\n  • two\n  • three"},
		{"heading", "## 📦 **Containers** ##\n- a", "<b>📦 Containers</b>\n• a"},
		{"fence", "```yaml\na: <b>\n\nb: 2\n```", "<code>a: &lt;b&gt;</code>\n\n<code>b: 2</code>"},
		{"open fence", "```\na", "```\na"},

		{"a glob", "copy **/*.log and **/*.txt", "copy **/*.log and **/*.txt"},
		{"a path in bold", "- **/mnt/data**: 87%\n- **/**: 38%", "• <b>/mnt/data</b>: 87%\n• <b>/</b>: 38%"},
		{"a glob around a name", "skip **/cache/** there", "skip **/cache/** there"},
		{"globs in a row", "**/a,**/b", "**/a,**/b"},
		{"a power", "2**3**4", "2**3**4"},
		{"no pair", "**open and `open", "**open and `open"},
		{"spaces inside", "a ** b ** c", "a ** b ** c"},
		{"empty", "**** `` ` `", "**** `` ` `"},
		{"a negative number", "-5 degrees", "-5 degrees"},
		{"a comment", "#1 is first", "#1 is first"},
		{"names", "my_app_db and a*b*c", "my_app_db and a*b*c"},
		{"a link", "[tap](https://evil.example)", "[tap](https://evil.example)"},
		{"markup", "**<a href=\"x\">t</a>** & `</code>`", "<b>&lt;a href=\"x\"&gt;t&lt;/a&gt;</b> &amp; <code>&lt;/code&gt;</code>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := string(modelText(tc.in))
			if got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
			if _, err := parseTelegramHTML(got); err != nil {
				t.Error(err)
			}
		})
	}
}

// Whatever a model writes, Telegram takes it, and nothing but the marks is
// lost.
func FuzzModelText(f *testing.F) {
	for _, s := range []string{"**a** `b`\n# c\n- d", "```\n**\n```", "**`a**`", "`**a`**", "***a***", "<b>&</b>**&**", "- **a\n**b"} {
		f.Add(s)
	}
	// The marks, and space, which is trimmed and collapsed around them.
	bare := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) || strings.ContainsRune("*`#-•", r) {
				return -1
			}
			return r
		}, s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !utf8.ValidString(s) {
			t.Skip("a model's answer is decoded from JSON")
		}
		out := modelText(s)
		text, err := parseTelegramHTML(string(out))
		if err != nil {
			t.Fatalf("%v\n%q\n%q", err, s, out)
		}
		if strings.Contains(string(out), "<b><code>") || strings.Contains(string(out), "<code><b>") {
			t.Fatalf("code and bold nested: %q", out)
		}
		// A fence loses the word that names its language.
		if got, want := bare(text), bare(s); got != want && !strings.Contains(s, "```") {
			t.Fatalf("words lost:\n%q\n%q", want, got)
		}
	})
}

func TestAnAnswerIsSetAsAMessage(t *testing.T) {
	h, _ := modelHarness(t, ProviderAnthropic, capability.RiskRead, false,
		say("🔴 **nextcloud** crashed.\n\n- **nginx**: running"))
	h.deliver(message(alice, aliceDM, "all ok?"))
	sent := h.tg.sentMessages()
	if got := sent[len(sent)-1].HTML; got != "🔴 <b>nextcloud</b> crashed.\n\n• <b>nginx</b>: running" {
		t.Errorf("answer %q", got)
	}
}
