package chat

import (
	"strings"
	"testing"
)

func TestFitMessageKeepsToTelegramsLimit(t *testing.T) {
	cases := map[string]string{
		"ascii":       strings.Repeat("a", 10000),
		"two units":   strings.Repeat("🐳", 3000), // each is a surrogate pair
		"mixed":       strings.Repeat("é🐳x", 2000),
		"exact limit": strings.Repeat("b", telegramMaxText),
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			out := fitMessage(in)
			if n := utf16Len(out); n > telegramMaxText {
				t.Fatalf("%d UTF-16 units, limit %d", n, telegramMaxText)
			}
			if utf16Len(in) <= telegramMaxText {
				if out != in {
					t.Fatal("a message that fits was changed")
				}
				return
			}
			if !strings.HasSuffix(out, truncatedNote) {
				t.Fatal("a cut message does not say it was cut")
			}
			if !strings.HasPrefix(in, strings.TrimSuffix(out, truncatedNote)) {
				t.Fatal("cut somewhere other than the end, or mid-character")
			}
		})
	}
}

// Messages go out without a parse mode, so markup in a container name or a
// log line is shown as typed rather than read as markup.
func TestRenderedOutputIsSentAsTyped(t *testing.T) {
	h := newHarness(t, "destructive")
	h.deliver(message(alice, aliceDM, "/restart <b>x</b>"))
	sent := h.tg.sentMessages()
	if len(sent) != 1 || sent[0].ParseMode != "" || !strings.Contains(sent[0].Text, "<b>x</b>") {
		t.Fatalf("got %+v", sent)
	}
}
