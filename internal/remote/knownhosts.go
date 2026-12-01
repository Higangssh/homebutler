package remote

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// loadKnownHosts is the only way homebutler reads a known_hosts file. It
// refuses the whole file at the first line knownhosts cannot parse, naming the
// file and the line, and only then hands the file to knownhosts for matching.
//
// knownhosts itself stopped doing that in x/crypto 0.59: a line it cannot
// parse is skipped, and the file fails only when no line parses at all. For
// homebutler a skipped line is a host that reads as unknown, and an unknown
// host signing in with a key is trusted on first use, so a corrupt entry for a
// host would quietly turn into trusting whatever key answers there next and
// writing it down beside the corrupt one.
func loadKnownHosts(path string) (ssh.HostKeyCallback, error) {
	if err := checkKnownHosts(path); err != nil {
		return nil, err
	}
	return knownhosts.New(path)
}

// checkKnownHosts reads path line by line the way knownhosts.Read does and
// returns "knownhosts: <path>:<line>: <reason>" for the first line it would
// skip, the error knownhosts returned itself before 0.59. It decides only
// whether a line parses; what a line matches is left to knownhosts.
func checkKnownHosts(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := bytes.Trim(scanner.Bytes(), " \t")
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		if err := checkKnownHostsLine(line); err != nil {
			return fmt.Errorf("knownhosts: %s:%d: %v", path, lineNum, err)
		}
	}
	return scanner.Err()
}

// checkKnownHostsLine mirrors the checks knownhosts makes on one trimmed,
// non-comment line: an optional @cert-authority or @revoked marker, a host
// field, a key type, and a key of that type; then, for anything but a revoked
// key, a host field it can build a matcher from.
func checkKnownHostsLine(line []byte) error {
	const markerCert, markerRevoked = "@cert-authority", "@revoked"

	marker := ""
	if w, next := knownHostsWord(line); w == markerCert || w == markerRevoked {
		marker = w
		line = next
	}

	host, line := knownHostsWord(line)
	if len(host) > 0 && host[0] == '@' {
		return fmt.Errorf("knownhosts: unexpected marker: %q", host)
	}
	if len(line) == 0 {
		return errors.New("knownhosts: missing host pattern")
	}

	wantType, line := knownHostsWord(line)
	if len(line) == 0 {
		return errors.New("knownhosts: missing key type pattern")
	}

	keyBlob, _ := knownHostsWord(line)
	keyBytes, err := base64.StdEncoding.DecodeString(keyBlob)
	if err != nil {
		return err
	}
	key, err := ssh.ParsePublicKey(keyBytes)
	if err != nil {
		return err
	}
	if key.Type() != wantType {
		return fmt.Errorf("knownhosts: key type mismatch: found %q, want %q", key.Type(), wantType)
	}

	if marker == markerRevoked {
		return nil
	}
	if host[0] == '|' {
		return checkHashedHost(host)
	}
	return checkHostPatterns(host)
}

// knownHostsWord splits off the first space- or tab-separated word.
func knownHostsWord(line []byte) (string, []byte) {
	i := bytes.IndexAny(line, "\t ")
	if i == -1 {
		return string(line), nil
	}
	return string(line[:i]), bytes.Trim(line[i:], " \t")
}

// checkHashedHost accepts the |1|salt|hash form OpenSSH writes when
// HashKnownHosts is on.
func checkHashedHost(encoded string) error {
	components := strings.Split(encoded, "|")
	if len(components) != 4 {
		return fmt.Errorf("knownhosts: got %d components, want 3", len(components))
	}
	if _, err := base64.StdEncoding.DecodeString(components[2]); err != nil {
		return err
	}
	if _, err := base64.StdEncoding.DecodeString(components[3]); err != nil {
		return err
	}
	if components[1] != "1" {
		return fmt.Errorf("knownhosts: got hash type %s, must be '1'", components[1])
	}
	return nil
}

// checkHostPatterns accepts a comma-separated host list. Only a negation with
// nothing after it, or a bracketed host whose port cannot be split off, fails.
func checkHostPatterns(pattern string) error {
	for _, p := range strings.Split(pattern, ",") {
		if len(p) == 0 {
			continue
		}
		p = strings.TrimPrefix(p, "!")
		if len(p) == 0 {
			return errors.New("knownhosts: negation without following hostname")
		}
		if p[0] == '[' {
			if _, _, err := net.SplitHostPort(p); err != nil {
				return err
			}
		}
	}
	return nil
}
