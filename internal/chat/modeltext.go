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
//
// Bold is also what this package's own titles are set in, so a model could
// write a message that reads as one of them, such as a proposal somebody
// approved. signed puts the model's name under what it wrote, in italics,
// which it has no mark for; bulleted keeps its words inside a list where
// they stand between lines of ours.

var (
	modelHeading = regexp.MustCompile(`^ {0,3}#{1,6}[ \t]+(.*?\S)(?:[ \t]+#+)?[ \t]*$`)
	modelBullet  = regexp.MustCompile(`^([ \t]*)[-*•][ \t]+(.+)$`)
	// A cron line starts as a list item does.
	cronLine   = regexp.MustCompile(`^[ \t]*\*(?:[ \t]+[0-9*/,-]+){2}`)
	modelFence = regexp.MustCompile("^[ \t]*```[^`]*$")
)

// modelText is what a model wrote, as a message.
func modelText(s string) htmlText {
	lines := modelLines(s)
	out := make([]string, 0, len(lines))
	unclosed := false
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if !unclosed && modelFence.MatchString(line) {
			end := fenceEnd(lines, i+1)
			unclosed = end < 0
			if !unclosed {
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
		if m := modelHeading.FindStringSubmatch(line); m != nil && !showsNothing(m[1]) {
			out = append(out, string(bold(unmarked(m[1]))))
			continue
		}
		if m := modelBullet.FindStringSubmatch(line); m != nil && !cronLine.MatchString(line) {
			indent := strings.Repeat("  ", min(len(strings.ReplaceAll(m[1], "\t", "  "))/2, 3))
			out = append(out, indent+string(bullet(modelInline(m[2]))))
			continue
		}
		out = append(out, string(modelInline(line)))
	}
	set := htmlText(strings.TrimSpace(strings.Join(out, "\n")))
	if showsNothing(plainText(set)) {
		// Marks around nothing: Telegram refuses an empty message.
		return esc(strings.TrimSpace(strings.Join(lines, "\n")))
	}
	return set
}

// signed is a message a model wrote with its name under it and then after,
// cut so that both are always there.
func (b *Bot) signed(text, after htmlText) htmlText {
	end := "\n\n🤖 " + italic("Written by "+oneLine(b.model.Model, 60)) + after
	return fitTo(text, telegramMaxText-visibleLen(end)) + end
}

// bulleted is a model's words with every line an item of a list.
func bulleted(s string) htmlText {
	var h htmlBuilder
	for _, line := range strings.Split(string(modelText(s)), "\n") {
		if line = strings.Join(strings.Fields(line), " "); line == "" {
			continue
		}
		if !strings.HasPrefix(line, "• ") {
			line = string(bullet(htmlText(line)))
		}
		h.line(htmlText(line))
	}
	return h.String()
}

// modelLines is a model's words as lines. Whatever an app may break a line at
// is a line break, lines that show nothing are one blank line however many
// there are, and so is a long run of nothing inside a line one space: none of
// them may hold what is under them away. A control character, and one that
// turns the direction of the text after it, is left out.
func modelLines(s string) []string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\r', r == '\v', r == '\f', r == 0x85, r == 0x2028, r == 0x2029:
			return '\n'
		case r == '\n', r == '\t':
			return r
		case unicode.IsControl(r), r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
			return -1
		}
		return r
	}, strings.ReplaceAll(s, "\r\n", "\n"))
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		if showsNothing(line) {
			if len(lines) > 0 && lines[len(lines)-1] == "" {
				continue
			}
			line = ""
		}
		lines = append(lines, withoutGaps(line))
	}
	return lines
}

// unseen reports whether r shows as nothing on its own.
func unseen(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || blankLookalike(r)
}

func showsNothing(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return !unseen(r) }) < 0
}

// maxGap is how many characters in a row may show as nothing. An indentation
// is shorter, and so is what a flag emoji is made of.
const maxGap = 40

func withoutGaps(s string) string {
	var out strings.Builder
	start, gap := 0, 0 // the gap being read: where it began, and its length
	end := func(at int) {
		if gap > maxGap {
			out.WriteByte(' ')
		} else {
			out.WriteString(s[start:at])
		}
		gap = 0
	}
	for i, r := range s {
		if !unseen(r) {
			end(i)
			out.WriteRune(r)
			start = i + utf8.RuneLen(r)
			continue
		}
		gap++
	}
	end(len(s))
	return out.String()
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
	if !ok || showsNothing(inner) {
		return ""
	}
	return inner
}

// boldSpan is what is between the ** at i and the next, or "" when they are
// not a pair around words. The first has to stand where a word can start,
// the second where one can end, and neither may be part of a glob: a path in
// bold, **/mnt/data**, is one, and **/cache/** and "src/**", "docs/**" are not.
func boldSpan(s string, i int) string {
	if i > 0 {
		before, _ := utf8.DecodeLastRuneInString(s[:i])
		if before < utf8.RuneSelf && !unicode.IsSpace(before) && !strings.ContainsRune("([:>", before) {
			return ""
		}
	}
	inner, after, ok := strings.Cut(s[i+2:], "**")
	if !ok || showsNothing(inner) || inner != strings.TrimSpace(inner) {
		return ""
	}
	// report names a port :8080/tcp, and no glob starts that way.
	port := len(inner) > 1 && inner[0] == ':' && inner[1] >= '0' && inner[1] <= '9'
	if !port && strings.ContainsRune("*.,;:)]}", rune(inner[0])) {
		return ""
	}
	last, _ := utf8.DecodeLastRuneInString(inner)
	if inner[0] == '/' && (len(inner) > 1 && isMark(last) || strings.HasPrefix(after, "/")) {
		return ""
	}
	if strings.ContainsRune("([{|=<", last) {
		return ""
	}
	next, _ := utf8.DecodeRuneInString(after)
	if after != "" && isMark(last) && next < utf8.RuneSelf && (unicode.IsLetter(next) || unicode.IsDigit(next)) {
		return ""
	}
	return inner
}

// isMark reports whether r is ASCII punctuation or a symbol such as | or =.
func isMark(r rune) bool {
	return r < utf8.RuneSelf && (unicode.IsPunct(r) || unicode.IsSymbol(r))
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
