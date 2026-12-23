package chat

import (
	"html"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Messages go out with parse_mode HTML, for bold titles, headings and
// preformatted logs that read on a phone. Tool output is full of text
// somebody else chose — a container called <b>, a log line with an
// ampersand, a model's answer — and under HTML each of those is either markup
// or a 400 from Telegram for an entity that does not close.
//
// So nothing reaches a message unescaped. htmlText is markup this package
// wrote; every value that came from anywhere else goes through esc, or one of
// the helpers built on it, which escape the three characters Telegram's HTML
// gives meaning to. Values are never put inside an attribute, so quotes need
// no escaping. The only tags written are b, i, code and pre, and the one
// attribute is a code block's language, one of preAs's constants. The fake
// Bot API in the tests parses every message it is sent and
// fails the test on a tag outside that set or one left open.

type htmlText string

var escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// esc is text as it reads, made safe to put in a message.
func esc(s string) htmlText { return htmlText(escaper.Replace(s)) }

func bold(s string) htmlText   { return "<b>" + esc(s) + "</b>" }
func italic(s string) htmlText { return "<i>" + esc(s) + "</i>" }
func code(s string) htmlText   { return "<code>" + esc(s) + "</code>" }
func pre(s string) htmlText    { return "<pre>" + esc(s) + "</pre>" }

// preAs is a preformatted block that names what it holds. Telegram's apps
// guess a language for a block that names none, and label and colour it by
// the guess: an approval once read as Lua. lang is one of the constants
// below, never text from outside.
func preAs(lang blockLang, s string) htmlText {
	return htmlText(`<pre><code class="language-`+string(lang)+`">`) + esc(s) + "</code></pre>"
}

type blockLang string

const (
	langLog  blockLang = "log"
	langJSON blockLang = "json"
	langText blockLang = "text"
)

// codeLines sets each line in monospace on its own, with no block around
// them, so nothing is labelled.
func codeLines(s string) htmlText {
	lines := strings.Split(s, "\n")
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = string(code(l))
	}
	return htmlText(strings.Join(out, "\n"))
}

// htmlBuilder assembles a message. write takes markup this package wrote;
// text takes anything else and escapes it.
type htmlBuilder struct{ b strings.Builder }

func (h *htmlBuilder) write(parts ...htmlText) *htmlBuilder {
	for _, p := range parts {
		h.b.WriteString(string(p))
	}
	return h
}

func (h *htmlBuilder) text(s string) *htmlBuilder {
	h.b.WriteString(string(esc(s)))
	return h
}

func (h *htmlBuilder) line(parts ...htmlText) *htmlBuilder {
	h.write(parts...)
	h.b.WriteByte('\n')
	return h
}

func (h *htmlBuilder) String() htmlText {
	return htmlText(strings.TrimRight(h.b.String(), "\n"))
}

// fitHTML cuts a message to what one Telegram message holds, and says it was
// cut. Telegram counts the limit after the markup is parsed, so tags count
// for nothing and an entity such as &amp; for one character. The cut never
// falls inside a tag or an entity, and every tag open at the cut is closed
// after it.
func fitHTML(s htmlText) htmlText { return fitTo(s, telegramMaxText) }

// fitTo is fitHTML for a part of a message, which may take max.
func fitTo(s htmlText, max int) htmlText {
	if visibleLen(s) <= max {
		return s
	}
	note := esc(truncatedNote)
	room := max - visibleLen(note)
	var out strings.Builder
	var open []string
	used := 0
	str := string(s)
	for i := 0; i < len(str); {
		switch str[i] {
		case '<':
			end := strings.IndexByte(str[i:], '>')
			if end < 0 {
				i = len(str)
				continue
			}
			tag := str[i : i+end+1]
			name := tagName(tag)
			if strings.HasPrefix(tag, "</") {
				if n := len(open); n > 0 {
					open = open[:n-1]
				}
			} else {
				open = append(open, name)
			}
			out.WriteString(tag)
			i += end + 1
			continue
		case '&':
			end := strings.IndexByte(str[i:], ';')
			if end < 0 {
				end = 0
			}
			if used+1 > room {
				goto done
			}
			out.WriteString(str[i : i+end+1])
			used++
			i += end + 1
			continue
		}
		r, size := utf8.DecodeRuneInString(str[i:])
		n := utf16.RuneLen(r)
		if n < 0 {
			n = 1
		}
		if used+n > room {
			goto done
		}
		out.WriteString(str[i : i+size])
		used += n
		i += size
	}
done:
	for j := len(open) - 1; j >= 0; j-- {
		out.WriteString("</" + open[j] + ">")
	}
	out.WriteString(string(note))
	return htmlText(out.String())
}

// tagName is the name in a tag this package wrote, without its attributes.
func tagName(tag string) string {
	name := strings.Trim(tag, "</>")
	if i := strings.IndexByte(name, ' '); i >= 0 {
		name = name[:i]
	}
	return name
}

// visibleLen is the length Telegram counts: UTF-16 units of the text with
// tags removed and each entity as one character.
func visibleLen(s htmlText) int {
	n := 0
	str := string(s)
	for i := 0; i < len(str); {
		switch str[i] {
		case '<':
			end := strings.IndexByte(str[i:], '>')
			if end < 0 {
				return n
			}
			i += end + 1
			continue
		case '&':
			end := strings.IndexByte(str[i:], ';')
			if end < 0 {
				end = 0
			}
			n++
			i += end + 1
			continue
		}
		r, size := utf8.DecodeRuneInString(str[i:])
		if l := utf16.RuneLen(r); l > 0 {
			n += l
		} else {
			n++
		}
		i += size
	}
	return n
}

// plainText is a message as it reads, without its markup: for the audit
// log, which records what was said rather than how it was set.
func plainText(s htmlText) string {
	var out strings.Builder
	str := string(s)
	for i := 0; i < len(str); i++ {
		if str[i] == '<' {
			if end := strings.IndexByte(str[i:], '>'); end >= 0 {
				i += end
				continue
			}
		}
		out.WriteByte(str[i])
	}
	return html.UnescapeString(out.String())
}
