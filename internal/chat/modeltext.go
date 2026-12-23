package chat

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A model asked to answer in a few marks of Markdown is set as a message is:
// bold, monospace, bullets and headings. Nothing else is read. A link stays
// as typed, so the address a person would open is always the one they see,
// and so does HTML. Every character that is not one of those marks goes
// through esc, and a mark without its pair is left where it is: a glob or a
// product written 2**3 is not lost to formatting.

var (
	modelHeading = regexp.MustCompile(`^ {0,3}#{1,6}[ \t]+(.+?)[ \t]*#*$`)
	modelBullet  = regexp.MustCompile(`^([ \t]*)[-*•][ \t]+(.+)$`)
	modelFence   = regexp.MustCompile("^[ \t]*```[^`]*$")
)

// modelText is what a model wrote, as a message.
func modelText(s string) htmlText {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if modelFence.MatchString(line) {
			if end := fenceEnd(lines, i+1); end > 0 {
				for _, l := range lines[i+1 : end] {
					if l != "" {
						l = string(code(l))
					}
					out = append(out, l)
				}
				i = end
				continue
			}
		}
		if m := modelHeading.FindStringSubmatch(line); m != nil {
			out = append(out, string(bold(unmarked(m[1]))))
			continue
		}
		if m := modelBullet.FindStringSubmatch(line); m != nil {
			indent := strings.Repeat("  ", min(len(strings.ReplaceAll(m[1], "\t", "  "))/2, 3))
			out = append(out, indent+string(bullet(modelInline(m[2]))))
			continue
		}
		out = append(out, string(modelInline(line)))
	}
	return htmlText(strings.TrimSpace(strings.Join(out, "\n")))
}

// fenceEnd is the line that closes a fence opened before from, or -1.
func fenceEnd(lines []string, from int) int {
	for i := from; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "```" {
			return i
		}
	}
	return -1
}

// modelInline sets **bold** and `code` in one line.
func modelInline(s string) htmlText {
	var h htmlBuilder
	plain := 0
	for i := 0; i < len(s); {
		inner, size, set := "", 0, bold
		switch {
		case s[i] == '`':
			inner, size, set = codeSpan(s[i:]), 2, code
		case strings.HasPrefix(s[i:], "**"):
			if inner = boldSpan(s, i); inner != "" {
				size = 4
			}
		}
		if inner == "" {
			i++
			continue
		}
		h.text(s[plain:i])
		if size == 4 {
			// Telegram takes no code inside bold, so the backticks go.
			h.write(set(unmarked(inner)))
		} else {
			h.write(set(inner))
		}
		i += len(inner) + size
		plain = i
	}
	h.text(s[plain:])
	return htmlText(h.b.String())
}

// codeSpan is what is between the backtick s starts with and the next one,
// or "" when it is not one pair around something.
func codeSpan(s string) string {
	inner, _, ok := strings.Cut(s[1:], "`")
	if !ok || strings.TrimSpace(inner) == "" {
		return ""
	}
	return inner
}

// boldSpan is what is between the ** at i and the next, or "" when they are
// not a pair around words: the first after a letter or a digit, either with
// a space on its inner side, or both part of a glob.
func boldSpan(s string, i int) string {
	if before, _ := utf8.DecodeLastRuneInString(s[:i]); i > 0 && (before == '*' || before < utf8.RuneSelf && (unicode.IsLetter(before) || unicode.IsDigit(before))) {
		return ""
	}
	inner, after, ok := strings.Cut(s[i+2:], "**")
	if !ok || inner == "" || inner != strings.TrimSpace(inner) || inner[0] == '*' {
		return ""
	}
	// A path in bold, such as **/mnt/data**, and not a glob, such as
	// **/cache/** or **/a,**/b.
	if inner[0] == '/' && (len(inner) > 1 && inner[len(inner)-1] == '/' || strings.HasPrefix(after, "/")) {
		return ""
	}
	return inner
}

// unmarked is text that is set as a whole, without the marks inside it.
func unmarked(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '`' {
			if inner := codeSpan(s[i:]); inner != "" {
				out.WriteString(inner)
				i += len(inner) + 2
				continue
			}
		}
		if strings.HasPrefix(s[i:], "**") {
			if inner := boldSpan(s, i); inner != "" {
				out.WriteString(inner)
				i += len(inner) + 4
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}
