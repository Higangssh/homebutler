package chat

import (
	"fmt"
	"regexp"
	"strings"
)

// codeLanguage is the one attribute this package writes: the language of a
// code block directly inside a pre.
var codeLanguage = regexp.MustCompile(`^class="language-(log|json|text)"$`)

// allowedTags are the tags this package writes. Telegram accepts more; a
// message here using any other is a mistake.
var allowedTags = map[string]bool{"b": true, "i": true, "code": true, "pre": true}

// parseTelegramHTML checks a message the way Telegram's HTML parser reads it
// and returns its text: tags balanced and from allowedTags, with no
// attribute but a pre's code language, a bare < or > nowhere, and & only in &lt; &gt; &amp; &quot; or
// a numeric entity.
func parseTelegramHTML(s string) (string, error) {
	var out strings.Builder
	var open []string
	for i := 0; i < len(s); {
		switch s[i] {
		case '<':
			end := strings.IndexByte(s[i:], '>')
			if end < 0 {
				return "", fmt.Errorf("a < that opens no tag at byte %d", i)
			}
			tag := s[i+1 : i+end]
			closing := strings.HasPrefix(tag, "/")
			name := strings.TrimPrefix(tag, "/")
			if attrs, ok := strings.CutPrefix(name, "code "); ok && !closing {
				// The one attribute written: the language of a code block
				// directly inside a pre, from a fixed set.
				if !codeLanguage.MatchString(attrs) || len(open) == 0 || open[len(open)-1] != "pre" {
					return "", fmt.Errorf("tag <%s> is not one this package writes", tag)
				}
				name = "code"
			}
			if !allowedTags[name] {
				return "", fmt.Errorf("tag <%s> is not one this package writes", tag)
			}
			if closing {
				if len(open) == 0 || open[len(open)-1] != name {
					return "", fmt.Errorf("</%s> closes nothing open (open: %v)", name, open)
				}
				open = open[:len(open)-1]
			} else {
				open = append(open, name)
			}
			i += end + 1
		case '>':
			return "", fmt.Errorf("a bare > at byte %d", i)
		case '&':
			end := strings.IndexByte(s[i:], ';')
			if end < 0 {
				return "", fmt.Errorf("an & that starts no entity at byte %d", i)
			}
			ent := s[i : i+end+1]
			switch ent {
			case "&lt;":
				out.WriteByte('<')
			case "&gt;":
				out.WriteByte('>')
			case "&amp;":
				out.WriteByte('&')
			case "&quot;":
				out.WriteByte('"')
			default:
				return "", fmt.Errorf("entity %s is not one Telegram reads", ent)
			}
			i += end + 1
		default:
			out.WriteByte(s[i])
			i++
		}
	}
	if len(open) > 0 {
		return "", fmt.Errorf("tags left open: %v", open)
	}
	return out.String(), nil
}
