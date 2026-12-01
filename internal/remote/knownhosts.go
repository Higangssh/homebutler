package remote

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// loadKnownHosts is the only way homebutler reads a known_hosts file. It
// reads the file once, refuses it at the first line knownhosts cannot parse,
// naming the file and the line, and hands those same bytes to knownhosts for
// matching.
//
// knownhosts itself stopped refusing in x/crypto 0.59: a line it cannot parse
// is skipped, and the file fails only when no line parses at all. For
// homebutler a skipped line is a host that reads as unknown, and an unknown
// host signing in with a key is trusted on first use, so a corrupt entry for a
// host would quietly turn into trusting whatever key answers there next and
// writing it down beside the corrupt one.
//
// 0.59 also dropped DSA, so an ssh-dss line is one knownhosts skips too. It is
// still checked as 0.58 checked it, and is handed to knownhosts as dsaPin, a
// key no server can present: the host stays pinned, a connection to it is
// refused as a mismatch rather than trusted on first use, and every other
// line in the file keeps working.
func loadKnownHosts(path string) (ssh.HostKeyCallback, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	content, err := checkKnownHosts(path, data)
	if err != nil {
		return nil, err
	}

	// knownhosts reads files only. A copy of what was checked, rather than
	// path a second time, means it reads exactly the lines that passed.
	tmp, err := os.CreateTemp("", "homebutler-known_hosts-*")
	if err != nil {
		return nil, fmt.Errorf("cannot stage %s for reading: %w", path, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	_, werr := tmp.Write(content)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return nil, fmt.Errorf("cannot stage %s for reading: %w", path, werr)
	}

	cb, err := knownhosts.New(tmpName)
	if err != nil {
		// Every line passed the check, so this is knownhosts and the check
		// disagreeing; still name the file someone can open.
		return nil, errors.New(strings.ReplaceAll(err.Error(), tmpName, path))
	}
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := cb(hostname, remote, key)
		var keyErr *knownhosts.KeyError
		var revokedErr *knownhosts.RevokedError
		switch {
		case errors.As(err, &keyErr):
			for i := range keyErr.Want {
				keyErr.Want[i].Filename = path
			}
		case errors.As(err, &revokedErr):
			revokedErr.Revoked.Filename = path
		}
		return err
	}, nil
}

// dsaPin stands in for a DSA key from known_hosts. Its bytes are a hash, not
// a point anyone holds the private key for, so no server can present it.
var dsaPin = func() ssh.PublicKey {
	sum := sha256.Sum256([]byte("homebutler: a DSA host key x/crypto can no longer check"))
	key, err := ssh.ParsePublicKey(ssh.Marshal(struct {
		Algo string
		Key  []byte
	}{ssh.KeyAlgoED25519, sum[:]}))
	if err != nil {
		panic(err)
	}
	return key
}()

// pinnedOnlyByDSA says whether every key known_hosts holds for a host, as a
// KeyError lists them, is a DSA key homebutler can no longer check.
func pinnedOnlyByDSA(want []knownhosts.KnownKey) bool {
	if len(want) == 0 {
		return false
	}
	pin := dsaPin.Marshal()
	for _, k := range want {
		if !bytes.Equal(k.Key.Marshal(), pin) {
			return false
		}
	}
	return true
}

// checkKnownHosts reads data, the contents of path, line by line the way
// knownhosts.Read does, and returns "knownhosts: <path>:<line>: <reason>" for
// the first line it would skip, the error knownhosts returned itself before
// 0.59. Otherwise it returns the content to give knownhosts: the same lines,
// with each DSA key replaced by dsaPin. It decides only whether a line parses;
// what a line matches is left to knownhosts.
func checkKnownHosts(path string, data []byte) ([]byte, error) {
	var out bytes.Buffer
	scanner := bufio.NewScanner(bytes.NewReader(data))
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		raw := scanner.Bytes()
		line := bytes.Trim(raw, " \t")
		if len(line) > 0 && line[0] != '#' {
			pinned, err := checkKnownHostsLine(line)
			if err != nil {
				return nil, fmt.Errorf("knownhosts: %s:%d: %v", path, lineNum, err)
			}
			if pinned != nil {
				raw = pinned
			}
		}
		out.Write(raw)
		out.WriteByte('\n')
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// checkKnownHostsLine mirrors the checks knownhosts makes on one trimmed,
// non-comment line: an optional @cert-authority or @revoked marker, a host
// field, a key type, and a key of that type; then, for anything but a revoked
// key, a host field it can build a matcher from. For a line holding a DSA key
// it also returns the line to give knownhosts in its place.
func checkKnownHostsLine(line []byte) ([]byte, error) {
	const markerCert, markerRevoked = "@cert-authority", "@revoked"

	marker := ""
	if w, next := knownHostsWord(line); w == markerCert || w == markerRevoked {
		marker = w
		line = next
	}

	host, line := knownHostsWord(line)
	if len(host) > 0 && host[0] == '@' {
		return nil, fmt.Errorf("knownhosts: unexpected marker: %q", host)
	}
	if len(line) == 0 {
		return nil, errors.New("knownhosts: missing host pattern")
	}

	wantType, line := knownHostsWord(line)
	if len(line) == 0 {
		return nil, errors.New("knownhosts: missing key type pattern")
	}

	keyBlob, _ := knownHostsWord(line)
	keyBytes, err := base64.StdEncoding.DecodeString(keyBlob)
	if err != nil {
		return nil, err
	}
	keyType, isDSA, err := checkPublicKey(keyBytes)
	if err != nil {
		return nil, err
	}
	if keyType != wantType {
		return nil, fmt.Errorf("knownhosts: key type mismatch: found %q, want %q", keyType, wantType)
	}

	if marker != markerRevoked {
		if host[0] == '|' {
			err = checkHashedHost(host)
		} else {
			err = checkHostPatterns(host)
		}
		if err != nil {
			return nil, err
		}
	}

	if !isDSA {
		return nil, nil
	}
	pinned := host + " " + dsaPin.Type() + " " + base64.StdEncoding.EncodeToString(dsaPin.Marshal())
	if marker != "" {
		pinned = marker + " " + pinned
	}
	return []byte(pinned), nil
}

const (
	dsaKeyAlgo  = "ssh-dss"
	dsaCertAlgo = "ssh-dss-cert-v01@openssh.com"
)

// checkPublicKey parses a key the way ssh.ParsePublicKey does and returns its
// type, accepting the DSA keys and certificates 0.58 accepted and 0.59 does
// not.
func checkPublicKey(in []byte) (keyType string, isDSA bool, err error) {
	var head struct {
		Algo string
		Rest []byte `ssh:"rest"`
	}
	if err := ssh.Unmarshal(in, &head); err != nil {
		return "", false, err
	}
	switch head.Algo {
	case dsaKeyAlgo:
		var w struct{ P, Q, G, Y *big.Int }
		if err := ssh.Unmarshal(head.Rest, &w); err != nil {
			return "", false, err
		}
		return dsaKeyAlgo, true, checkDSAKey(w.P, w.Q, w.G, w.Y)
	case dsaCertAlgo:
		// The certificate's layout, as 0.58's parseCert read it, down to
		// the signature. The principal list, options and signature inside
		// are not taken apart further: a DSA certificate can no longer be
		// verified by anything this binary links, so only the line's shape
		// decides whether it parses.
		var w struct {
			Nonce                   []byte
			P, Q, G, Y              *big.Int
			Serial                  uint64
			CertType                uint32
			KeyID                   string
			ValidPrincipals         []byte
			ValidAfter, ValidBefore uint64
			CriticalOptions         []byte
			Extensions              []byte
			Reserved                []byte
			SignatureKey            []byte
			Signature               []byte
		}
		if err := ssh.Unmarshal(head.Rest, &w); err != nil {
			return "", false, err
		}
		return dsaCertAlgo, true, checkDSAKey(w.P, w.Q, w.G, w.Y)
	}
	key, err := ssh.ParsePublicKey(in)
	if err != nil {
		return "", false, err
	}
	return key.Type(), false, nil
}

// checkDSAKey makes the checks 0.58's parseDSA made on a DSA public key.
func checkDSAKey(p, q, g, y *big.Int) error {
	if l := p.BitLen(); l != 1024 {
		return fmt.Errorf("ssh: unsupported DSA key size %d", l)
	}
	if l := q.BitLen(); l != 160 {
		return fmt.Errorf("ssh: unsupported DSA sub-prime size %d", l)
	}
	if g.Cmp(p) >= 0 {
		return errors.New("ssh: DSA generator larger than modulus")
	}
	if g.Sign() <= 0 {
		return errors.New("ssh: DSA generator must be positive")
	}
	if y.Sign() <= 0 || y.Cmp(p) >= 0 {
		return errors.New("ssh: DSA public value Y out of range")
	}
	return nil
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
