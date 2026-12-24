package util

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Shown reports whether a terminal shows s as it is. A control character can
// move the cursor over what stands before it, and a formatting one can turn the
// order of the letters round.
func Shown(s string) bool { return !strings.ContainsFunc(s, hides) }

// OneLine is s for a terminal, with a ? for each character that Shown is about.
// It is for text from elsewhere, such as the names in an archive.
func OneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if hides(r) {
			return '?'
		}
		return r
	}, s)
}

// Lines is OneLine for text that has lines of its own.
func Lines(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		parts := strings.Split(line, "\t")
		for j := range parts {
			parts[j] = OneLine(parts[j])
		}
		lines[i] = strings.Join(parts, "\t")
	}
	return strings.Join(lines, "\n")
}

func hides(r rune) bool { return r == utf8.RuneError || !unicode.IsGraphic(r) }
