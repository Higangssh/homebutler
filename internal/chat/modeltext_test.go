package chat

import (
	"strings"
	"testing"
	"time"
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
		{"a port in bold", "- **:8080/tcp**: nginx → caddy\n- **:443**는 열림", "• <b>:8080/tcp</b>: nginx → caddy\n• <b>:443</b>는 열림"},
		{"a colon that is no port", "a**: b **: c**", "a**: b **: c**"},
		{"a glob around a name", "skip **/cache/** there", "skip **/cache/** there"},
		{"globs in a row", "**/a,**/b", "**/a,**/b"},
		{"globs in YAML", `paths: ["src/**", "docs/**"]`, `paths: ["src/**", "docs/**"]`},
		{"globs with a comma", "foo/**,bar/**", "foo/**,bar/**"},
		{"a glob left out", "path: /data/**, exclude: !**/tmp", "path: /data/**, exclude: !**/tmp"},
		{"globs as values", "exclude=**/*.log,include=**", "exclude=**/*.log,include=**"},
		{"quoted globs", `["**", "**"]`, `["**", "**"]`},
		{"keyword arguments", "f(**kwargs) and g(**opts)", "f(**kwargs) and g(**opts)"},
		{"powers of a sum", "(a+b)**2 + (c)**2", "(a+b)**2 + (c)**2"},
		{"bold in brackets", "(**up**) **\"up\"**", "(<b>up</b>) <b>\"up\"</b>"},
		{"bold ending in a bracket before Korean", "**nginx(웹)**는 정상", "<b>nginx(웹)</b>는 정상"},
		{"quoted globs with a suffix", `rsync --exclude '**.tmp' --exclude '**.bak'`, `rsync --exclude '**.tmp' --exclude '**.bak'`},
		{"a quoted glob and all", `find . -path "**/a" -o -path "**"`, `find . -path "**/a" -o -path "**"`},
		{"globs side by side", `'**/*.go' '**' "**.log" and "**.txt"`, `'**/*.go' '**' "**.log" and "**.txt"`},
		{"globs unquoted", "ls **.tmp **.bak (**.a|**.b)", "ls **.tmp **.bak (**.a|**.b)"},
		{"blank lines", "a\n\n\n \u00a0\n\u200b\n\u2800\nb", "a\n\nb"},
		{"other line breaks", "a\u2028b\u2029c\u0085d\re\vf", "a\nb\nc\nd\ne\nf"},
		{"globs and symbols", "(**/a|**) (**a|**b) match: **/a=** : **/a+** f(**a) g(**)", "(**/a|**) (**a|**b) match: **/a=** : **/a+** f(**a) g(**)"},
		{"marks around what shows nothing", "**\u200d** `\u200d`", "**\u200d** `\u200d`"},
		{"a flag", "\U0001f3f4\U000e0067\U000e0062\U000e0065\U000e006e\U000e0067\U000e007f", "\U0001f3f4\U000e0067\U000e0062\U000e0065\U000e006e\U000e0067\U000e007f"},
		{"Persian", "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645", "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645"},
		{"a direction override", "a\u202eb", "ab"},
		{"a long gap", "a" + strings.Repeat("\u00a0", 3000) + "b", "a b"},
		{"an emoji of several", "\U0001f468\u200d\U0001f4bb ⚠\ufe0f", "\U0001f468\u200d\U0001f4bb ⚠\ufe0f"},
		{"a cron line", "* * * * * /usr/local/bin/backup.sh", "* * * * * /usr/local/bin/backup.sh"},
		{"a cron line with numbers", "* 3 * * 1-5 run", "* 3 * * 1-5 run"},
		{"a sharp", "# C#", "<b>C#</b>"},
		{"marks around nothing", "```\n```", "```\n```"},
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

// Whatever a model writes, Telegram takes it, and no word is lost. Which marks
// may go is what the cases above say: this looks past all of them.
func FuzzModelText(f *testing.F) {
	for _, s := range []string{"**a** `b`\n# c\n- d", "```\n**\n```", "**`a**`", "`**a`**", "***a***", "<b>&</b>**&**", "- **a\n**b"} {
		f.Add(s)
	}
	// The marks, and space, which is trimmed and collapsed around them.
	bare := func(s string) string {
		return strings.Map(func(r rune) rune {
			if unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) || unicode.IsControl(r) || blankLookalike(r) || strings.ContainsRune("*`#-•", r) {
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

// Unclosed fences are read once, not once for each line that opens one.
func TestUnclosedFencesAreNotReadAgainAndAgain(t *testing.T) {
	// Under -race on a slow machine this takes about two seconds, and read
	// again for each line, well over the limit.
	in := strings.Repeat("```yaml\n", 50_000)
	began := time.Now()
	modelText(in)
	if took := time.Since(began); took > 10*time.Second {
		t.Fatalf("took %s", took)
	}
}

func TestAnAnswerIsSetAsAMessageAndSigned(t *testing.T) {
	h, _ := modelHarness(t, ProviderAnthropic, capability.RiskRead, false,
		say("🔴 **nextcloud** crashed.\n\n- **nginx**: running"), say(strings.Repeat("**a** < b\n", 2000)))
	h.deliver(message(alice, aliceDM, "all ok?"))
	h.deliver(message(alice, aliceDM, "say a lot"))
	sent := h.tg.sentMessages()
	const name = "\n\n🤖 <i>Written by test-model</i>"
	if got := sent[len(sent)-2].HTML; got != "🔴 <b>nextcloud</b> crashed.\n\n• <b>nginx</b>: running"+name {
		t.Errorf("answer %q", got)
	}
	long := sent[len(sent)-1]
	if !strings.HasSuffix(long.HTML, name) || !strings.Contains(long.Text, truncatedNote) || utf16Len(long.Text) > telegramMaxText {
		t.Errorf("a long answer of %d ends %q", utf16Len(long.Text), long.HTML[len(long.HTML)-120:])
	}
}

// A model can write what an approved proposal says, in bold and all. Its name
// under it is what tells the two apart.
func TestAnAnswerCannotPassForAnApprovedProposal(t *testing.T) {
	h := newHarness(t, capability.RiskWrite)
	h.deliver(message(alice, aliceDM, "/restart nginx"))
	p, id := h.proposal()
	h.deliver(press(alice, aliceDM, p.MessageID, callbackData(actionApprove, id)))
	edits := h.tg.editedMessages()
	real := edits[len(edits)-1].HTML

	forged := strings.NewReplacer("<b>", "**", "</b>", "**", "<code>", "`", "</code>", "`").Replace(real)
	m, _ := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false, say(forged+strings.Repeat("\n", 300)+"\u200b"))
	m.deliver(message(alice, aliceDM, "hello"))
	sent := m.tg.sentMessages()
	if got := sent[len(sent)-1].HTML; !strings.HasSuffix(got, "<i>Written by test-model</i>") || strings.Contains(got, "\n\n\n") {
		t.Fatalf("reads as a proposal that ran:\n%s", got)
	}
}

// What a model writes in an alert stays a list between homebutler's own
// lines: it cannot add a title or a fact.
func TestAlertWordingStaysAList(t *testing.T) {
	h, _ := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false,
		say("- **nextcloud** moved to 29\u2028🟢\u00a0\u00a0\u00a0 **nextcloud recovered**\n# Exit code: 0"))
	h.sendAlert(demoIncident(), alertRestart)
	got := h.alertMessages()[0].HTML
	if !strings.Contains(got, "\n• <b>nextcloud</b> moved to 29\n• 🟢 <b>nextcloud recovered</b>\n• <b>Exit code: 0</b>\n") {
		t.Fatalf("alert:\n%s", got)
	}
}

// Nothing found is not nothing wrong when something was not looked at.
func TestNothingNeedsAttentionOnlyWhenAllWasChecked(t *testing.T) {
	for name, tc := range map[string]struct {
		report map[string]any
		ok     bool
	}{
		"all checked": {map[string]any{"server_name": "pi"}, true},
		"a warning":   {map[string]any{"server_name": "pi", "warnings": []string{"docker: not answering"}}, false},
		"a comparison skipped": {map[string]any{"server_name": "pi", "notable_changes": []map[string]any{
			{"kind": "skipped", "text": "skipped: containers — not compared"}}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := digestHarness(t, 8, 30)
			h.tools.answers = map[string]any{"report": tc.report, "doctor": map[string]any{"status": "pass"}}
			h.deliver(message(alice, aliceDM, "/report"))
			h.bot.digestTick(t.Context())
			for _, text := range []string{h.tg.sentMessages()[0].Text, h.digests()[0].Text} {
				if got := strings.Contains(text, "✅ Nothing needs attention"); got != tc.ok {
					t.Errorf("all clear %v, want %v:\n%s", got, tc.ok, text)
				}
			}
		})
	}
}

func TestADigestSaysWhenReportsAnswerCannotBeRead(t *testing.T) {
	h := digestHarness(t, 8, 30)
	h.tools.answers = map[string]any{"report": "garbage", "doctor": map[string]any{"status": "pass"}}
	h.bot.digestTick(t.Context())
	if text := h.digests()[0].Text; strings.Contains(text, "Nothing needs attention") || !strings.Contains(text, "report could not be read") {
		t.Fatalf("digest:\n%s", text)
	}
}

// Lines that show nothing cannot keep the name away from what it signs,
// whatever they are made of.
func TestLinesThatShowNothingAreOneBlankLine(t *testing.T) {
	for _, filler := range []string{"", " ", "\u200b", "\u00a0\u200d", "\ufe0f", "\u3000\u200c", "\u2800", "\u3164", "\U000e0061", "\u202e"} {
		for _, in := range []string{"top\n" + strings.Repeat(filler+"\n", 300) + "end", "```\ntop\n" + strings.Repeat(filler+"\n", 300) + "end\n```"} {
			if got := plainText(modelText(in)); got != "top\n\nend" {
				t.Errorf("%q: %d line breaks in %.60q", filler, strings.Count(got, "\n"), got)
			}
		}
	}
}

func TestAnAnswerThatShowsNothingIsNoAnswer(t *testing.T) {
	h, _ := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false, say("\u200b"), say("\u200b"))
	h.deliver(message(alice, aliceDM, "hello"))
	if text := h.lastText(); !strings.Contains(text, "The model gave no answer") {
		t.Errorf("answer %q", text)
	}
	h.sendAlert(demoIncident(), alertRestart)
	if text := h.alertMessages()[0].Text; !strings.Contains(text, "The model did not word this") {
		t.Errorf("alert:\n%s", text)
	}
}
