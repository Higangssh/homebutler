package config

import (
	"bytes"
	"errors"
	"io/fs"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// ErrEmptyConfig is a config file that holds no settings: empty, only
// whitespace or comments, a lone "---", or a document that is null or {}.
// LoadWithRevision refuses it rather than loading the defaults, because an
// editor that truncates and then writes leaves the file like this for a
// moment, and serve picking that moment up would swap every setting.
var ErrEmptyConfig = errors.New("the config file holds no settings")

// ErrOpenPermissions is Load refusing a file with secrets in it that other
// users can read.
var ErrOpenPermissions = errors.New("config permissions too open")

type openPermissionsError struct{ msg string }

func (e openPermissionsError) Error() string        { return e.msg }
func (e openPermissionsError) Is(target error) bool { return target == ErrOpenPermissions }

func holdsNothing(data []byte) bool {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(data)) == 0 {
		return true
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		// Not empty: broken. Parsing says so in its own words.
		return false
	}
	if len(doc.Content) == 0 {
		return true
	}
	top := doc.Content[0]
	switch {
	case top.Kind == yaml.ScalarNode && top.Tag == "!!null":
		return true
	case top.Kind == yaml.MappingNode && len(top.Content) == 0:
		return true
	}
	return false
}

var (
	// "yaml: line 3: did not find expected key"
	syntaxLine = regexp.MustCompile(`(?s)^(?:yaml: )?line (\d+): (.*)$`)
	// A parser message with nothing of the file in it: lowercase words, and
	// at most single characters in quotes ("expected ',' or ']'"). Anything
	// else, such as "unknown anchor 'hunter2' referenced", is not repeated.
	plainPhrase = regexp.MustCompile(`^[a-z][a-z ]*(?:'[^'\s]'[a-z ]*)*$`)
	// "line 2: cannot unmarshal !!str `sk-secr...` into float64"
	typeLine = regexp.MustCompile(`^line (\d+): cannot unmarshal `)
)

// DescribeLoadError says why a config file did not load, in words that hold
// nothing of the file's values. The parser's own messages quote what it
// could not use (a credential, an anchor named after one), and the dashboard
// is never sent a credential, so only what is known to be safe is passed on:
// line numbers, fixed parser phrases, and homebutler's own sentences.
func DescribeLoadError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrEmptyConfig):
		return "it holds no settings (it is empty, or only comments)"
	case errors.Is(err, ErrOpenPermissions):
		return "it holds secrets and other users can read it; run chmod 600 on it"
	case errors.Is(err, fs.ErrPermission):
		return "it could not be read: permission denied"
	}

	var typeErr *yaml.TypeError
	if errors.As(err, &typeErr) {
		var lines []string
		for _, e := range typeErr.Errors {
			if m := typeLine.FindStringSubmatch(e); m != nil {
				lines = append(lines, "line "+m[1]+": a value is not the kind its key takes")
			} else if m := syntaxLine.FindStringSubmatch(e); m != nil {
				lines = append(lines, "line "+m[1]+": a value is not one homebutler accepts")
			} else {
				lines = append(lines, "a value is not one homebutler accepts")
			}
		}
		if len(lines) > 0 {
			return strings.Join(lines, "\n")
		}
	}

	msg := err.Error()
	msg = strings.TrimPrefix(msg, "failed to parse config: ")
	if m := syntaxLine.FindStringSubmatch(msg); m != nil {
		if plainPhrase.MatchString(m[2]) {
			return "line " + m[1] + ": " + m[2]
		}
		return "line " + m[1] + ": something there is not YAML homebutler can read"
	}
	return "a value in it is not one homebutler accepts"
}
