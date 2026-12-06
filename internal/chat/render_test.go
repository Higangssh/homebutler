package chat

import (
	"strings"
	"testing"
)

func TestFitHTMLKeepsToTelegramsLimit(t *testing.T) {
	cases := map[string]htmlText{
		"ascii":        esc(strings.Repeat("a", 10000)),
		"two units":    esc(strings.Repeat("🐳", 3000)), // each is a surrogate pair
		"mixed":        esc(strings.Repeat("é🐳x", 2000)),
		"exact limit":  esc(strings.Repeat("b", telegramMaxText)),
		"entities":     esc(strings.Repeat("a&<b>", 3000)),
		"open tags":    "<b>" + bold("title") + "</b>\n" + pre(strings.Repeat("log line & <tag>\n", 600)),
		"nested":       "<b><i>" + esc(strings.Repeat("x", 5000)) + "</i></b>",
		"entity limit": esc(strings.Repeat("&", telegramMaxText)),
		"entity off 1": esc("x" + strings.Repeat("&", telegramMaxText)),
		"entity off 2": esc("xy" + strings.Repeat("&", telegramMaxText)),
		"entity off 3": esc("xyz" + strings.Repeat("<", telegramMaxText)),
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			out := fitHTML(in)
			text, err := parseTelegramHTML(string(out))
			if err != nil {
				t.Fatalf("the cut broke the markup: %v", err)
			}
			if n := utf16Len(text); n > telegramMaxText {
				t.Fatalf("%d UTF-16 units once parsed, limit %d", n, telegramMaxText)
			}
			if visibleLen(in) <= telegramMaxText {
				if out != in {
					t.Fatal("a message that fits was changed")
				}
				return
			}
			if !strings.HasSuffix(text, truncatedNote) {
				t.Fatal("a cut message does not say it was cut")
			}
			whole, _ := parseTelegramHTML(string(in))
			if !strings.HasPrefix(whole, strings.TrimSuffix(text, truncatedNote)) {
				t.Fatal("cut somewhere other than the end, or mid-character")
			}
		})
	}
}

// Markup in anything that is not this package's own reads as typed: a
// container name, a command, a model's words, a log line.
func TestUntrustedTextReadsAsTyped(t *testing.T) {
	for _, in := range []string{
		"<b>x</b>",
		`<a href="https://evil.example">tap</a>`,
		"Tom & Jerry",
		"<b>unclosed",
		"</pre></b> after",
		"&amp; already escaped",
		"<script>alert(1)</script>",
	} {
		for _, markup := range []htmlText{esc(in), bold(in), italic(in), code(in), pre(in)} {
			text, err := parseTelegramHTML(string(markup))
			if err != nil {
				t.Fatalf("%q: %v", markup, err)
			}
			if text != in {
				t.Errorf("%q reads as %q", in, text)
			}
		}
	}
}

func TestCommandWithMarkupIsRefusedAsTyped(t *testing.T) {
	h := newHarness(t, "destructive")
	h.deliver(message(alice, aliceDM, "/restart <b>x</b>"))
	sent := h.tg.sentMessages()
	if len(sent) != 1 || sent[0].ParseMode != "HTML" || !strings.Contains(sent[0].Text, "<b>x</b>") {
		t.Fatalf("got %+v", sent)
	}
}

// A block names its language, so Telegram's apps do not guess one and label
// an approval or a log as some programming language; a cut through such a
// block still closes it.
func TestBlocksNameTheirLanguageAndSurviveACut(t *testing.T) {
	for _, lang := range []blockLang{langLog, langJSON, langText} {
		msg := fitHTML(bold("title") + "\n" + preAs(lang, strings.Repeat("log line & <tag>\n", 600)))
		if _, err := parseTelegramHTML(string(msg)); err != nil {
			t.Fatalf("%s: %v\n%s", lang, err, msg[len(msg)-200:])
		}
		if !strings.Contains(string(msg), `<pre><code class="language-`+string(lang)+`">`) {
			t.Fatalf("%s: block lost its language", lang)
		}
	}
	if _, err := parseTelegramHTML(`<code class="language-text">x</code>`); err == nil {
		t.Fatal("a language outside a pre was accepted")
	}
	if _, err := parseTelegramHTML(`<pre><code class="language-lua">x</code></pre>`); err == nil {
		t.Fatal("a language outside the fixed set was accepted")
	}
}
