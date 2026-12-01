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
	swapped, err := checkKnownHosts(path, data)
	if err != nil {
		return nil, err
	}
	content := data
	if swapped != nil {
		content = swapped
	}

	// knownhosts reads files only. A copy of what was checked, rather than
	// path a second time, means it reads exactly the lines that passed.
	var cb ssh.HostKeyCallback
	tmpName, cleanup, err := stageKnownHosts(content)
	if err == nil {
		defer cleanup()
		cb, err = knownhosts.New(tmpName)
		if err != nil {
			// Every line passed the check, so this is knownhosts and the
			// check disagreeing; still name the file someone can open.
			return nil, errors.New(strings.ReplaceAll(err.Error(), tmpName, path))
		}
	} else {
		cb, err = loadKnownHostsInPlace(path, data, swapped != nil, err)
		if err != nil {
			return nil, err
		}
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

// loadKnownHostsInPlace hands path itself to knownhosts, for when no copy can
// be staged: a container with a read-only root and no writable $TMPDIR is a
// common way to run homebutler, and failing every connection there is worse
// than reading the file more than once. The second read has to pass the same
// check and hold the same bytes as the first, and so does a third, after
// knownhosts has read it.
//
// That narrows the window without closing it: knownhosts can only be given a
// path, so a file swapped for other lines while it reads and swapped back
// before the third read goes unseen. Anyone able to do that can already write
// the file.
//
// A file with a DSA line is the exception. The pin that stands in for its key
// exists only in a copy, and without it the host reads as unknown and is
// trusted on first use, so it is refused instead.
func loadKnownHostsInPlace(path string, data []byte, hasDSA bool, stageErr error) (ssh.HostKeyCallback, error) {
	if hasDSA {
		return nil, fmt.Errorf("%s has a DSA (ssh-dss) line, and homebutler can only keep the host it pins from being trusted anew by reading a copy, which could not be written: %w\n"+
			"  → Make $TMPDIR writable, or remove the DSA lines from %s", path, stageErr, path)
	}
	changed := fmt.Errorf("%s changed while it was being read; try again", path)
	again, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if _, err := checkKnownHosts(path, again); err != nil {
		return nil, err
	}
	if !bytes.Equal(again, data) {
		return nil, changed
	}
	cb, err := knownhostsNew(path)
	if err != nil {
		return nil, err
	}
	after, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(after, data) {
		return nil, changed
	}
	return cb, nil
}

// knownhostsNew is knownhosts.New, a variable so a test can change the file
// while knownhosts reads it.
var knownhostsNew = knownhosts.New

// stageKnownHosts writes content to a temporary file for knownhosts to read
// and returns its name and a function that removes it. A variable so tests
// can make staging fail without touching the real $TMPDIR.
var stageKnownHosts = func(content []byte) (string, func(), error) {
	tmp, err := os.CreateTemp("", "homebutler-known_hosts-*")
	if err != nil {
		return "", nil, err
	}
	name := tmp.Name()
	cleanup := func() { os.Remove(name) }
	_, werr := tmp.Write(content)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		cleanup()
		return "", nil, werr
	}
	return name, cleanup, nil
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
// 0.59. When a line holds a DSA key it returns the content to give knownhosts
// instead of data: the same lines, with each DSA key replaced by dsaPin; nil
// means data can be given as it is. It decides only whether a line parses;
// what a line matches is left to knownhosts.
func checkKnownHosts(path string, data []byte) ([]byte, error) {
	var out bytes.Buffer
	swapped := false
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
				swapped = true
			}
		}
		out.Write(raw)
		out.WriteByte('\n')
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !swapped {
		return nil, nil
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
		return dsaCertAlgo, true, checkDSACert(head.Algo, head.Rest)
	}
	key, err := ssh.ParsePublicKey(in)
	if err == nil {
		return key.Type(), false, nil
	}
	// A certificate signed by a DSA authority fails on its signature key
	// alone. 0.58 read it, so it gets the same reading a DSA key does.
	if _, ok := certKeyFields[head.Algo]; ok {
		if certErr := checkDSACert(head.Algo, head.Rest); certErr == nil {
			return head.Algo, true, nil
		} else if !errors.Is(certErr, errNoDSA) {
			return "", false, certErr
		}
	}
	return "", false, err
}

// certKeyFields is how many length-prefixed fields the certified key takes in
// each kind of certificate, which is where its common fields start.
var certKeyFields = map[string]int{
	dsaCertAlgo:               4, // p, q, g, y
	ssh.CertAlgoRSAv01:        2, // e, n
	ssh.CertAlgoECDSA256v01:   2, // curve, point
	ssh.CertAlgoECDSA384v01:   2,
	ssh.CertAlgoECDSA521v01:   2,
	ssh.CertAlgoSKECDSA256v01: 3, // curve, point, application
	ssh.CertAlgoED25519v01:    1, // key
	ssh.CertAlgoSKED25519v01:  2, // key, application
	ssh.CertAlgoMLDSA44v01Go:  1,
	ssh.CertAlgoMLDSA65v01Go:  1,
	ssh.CertAlgoMLDSA87v01Go:  1,
}

var errNoDSA = errors.New("no DSA key in this certificate")

// checkDSACert checks a certificate whose key or signing authority is DSA as
// fully as 0.58 did. The DSA parts get 0.58's DSA checks; the certificate is
// then rebuilt with non-DSA keys in their place and handed to
// ssh.ParsePublicKey, so the nonce, principals, options, signature key and
// signature are read by the same code 0.58 read them with. It returns errNoDSA
// for a certificate with neither part DSA, which is not its to judge.
func checkDSACert(algo string, body []byte) error {
	var nonce struct {
		Nonce []byte
		Rest  []byte `ssh:"rest"`
	}
	if err := ssh.Unmarshal(body, &nonce); err != nil {
		return err
	}
	keyFields := make([][]byte, certKeyFields[algo])
	rest := nonce.Rest
	for i := range keyFields {
		var f struct {
			Field []byte
			Rest  []byte `ssh:"rest"`
		}
		if err := ssh.Unmarshal(rest, &f); err != nil {
			return err
		}
		keyFields[i], rest = f.Field, f.Rest
	}
	var tail struct {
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
	if err := ssh.Unmarshal(rest, &tail); err != nil {
		return err
	}

	dsaCert := algo == dsaCertAlgo
	var sigAlgo struct {
		Algo string
		Rest []byte `ssh:"rest"`
	}
	dsaCA := ssh.Unmarshal(tail.SignatureKey, &sigAlgo) == nil && sigAlgo.Algo == dsaKeyAlgo
	if !dsaCert && !dsaCA {
		return errNoDSA
	}

	pin := dsaPin.Marshal()
	if dsaCert {
		var w struct{ P, Q, G, Y *big.Int }
		if err := ssh.Unmarshal(ssh.Marshal(struct{ P, Q, G, Y []byte }{keyFields[0], keyFields[1], keyFields[2], keyFields[3]}), &w); err != nil {
			return err
		}
		if err := checkDSAKey(w.P, w.Q, w.G, w.Y); err != nil {
			return err
		}
		var pinKey struct {
			Algo string
			Key  []byte
		}
		if err := ssh.Unmarshal(pin, &pinKey); err != nil {
			return err
		}
		algo, keyFields = ssh.CertAlgoED25519v01, [][]byte{pinKey.Key}
	}
	if dsaCA {
		var w struct{ P, Q, G, Y *big.Int }
		if err := ssh.Unmarshal(sigAlgo.Rest, &w); err != nil {
			return err
		}
		if err := checkDSAKey(w.P, w.Q, w.G, w.Y); err != nil {
			return err
		}
		tail.SignatureKey = pin
	}

	rebuilt := ssh.Marshal(struct {
		Algo  string
		Nonce []byte
	}{algo, nonce.Nonce})
	for _, f := range keyFields {
		rebuilt = append(rebuilt, ssh.Marshal(struct{ F []byte }{f})...)
	}
	rebuilt = append(rebuilt, ssh.Marshal(tail)...)
	_, err := ssh.ParsePublicKey(rebuilt)
	return err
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
