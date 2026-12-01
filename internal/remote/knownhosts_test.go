package remote

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/Higangssh/homebutler/internal/config"
)

// dsaKey is a 1024-bit DSA public key as an ssh-dss line carries it. x/crypto
// 0.58 parsed it; 0.59 parses no DSA key at all.
const dsaKey = "AAAAB3NzaC1kc3MAAACBAOGt00dscTyjgM9XcwjYOVoo2bXq/H89uq5KIEtD9bGNY5aleX1GK2fyIeZGuPCcjk/b7PJL60i6IW+/n6nkCJ9JBLU8SXGklmKqlza+bbsYNY4WAvUx3Dx1r6S0i2snXAjI4/RTQTz5YYVvA8BmjMoNo48XRwE6lg4cYql44KGnAAAAFQCtejH6WOZZjIzBZxJnjkuyU9nTIwAAAIEAnwcXUKmoi1jkTqceYtlIAX5n62oOLmLb6h4HVMknLZWOj6UpzDCTnAeiKsxBpOBwXqc5tJ/tEpTO+Sb6J02Aj1AhKKaIieXec2yDPpBfz5jwP3+0FiAsN0lT4MEx4pnDa8CE46SJljC1UyU9y2QUuPLXnEqy4GkqpbttnlF9QMUAAACAXywFI5bGlPYlbk+e6K9THPmXKcll568RTY4a3vd1xRcSsMFvHe9ayX+S/6Wmp5npuZz7ZYDUHQV5kIA2irtkvcaa9qAlSNxQQBpEfTN/cQsCJD5XAGWfaLv6halByuMWeEza6zMBSrEs3cKUDwIQt4gXh6s4hh5Zp7ISaqwTGIE="

// dsaParams returns P, Q, G and Y of dsaKey.
func dsaParams(t *testing.T) (p, q, g, y *big.Int) {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(dsaKey)
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Name       string
		P, Q, G, Y *big.Int
	}
	if err := ssh.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	return w.P, w.Q, w.G, w.Y
}

// dsaWith re-encodes dsaKey with its values changed by edit.
func dsaWith(t *testing.T, edit func(p, q, g, y *big.Int) (*big.Int, *big.Int, *big.Int, *big.Int)) string {
	t.Helper()
	p, q, g, y := edit(dsaParams(t))
	return base64.StdEncoding.EncodeToString(ssh.Marshal(struct {
		Name       string
		P, Q, G, Y *big.Int
	}{"ssh-dss", p, q, g, y}))
}

// testCert is a host certificate laid out field by field as OpenSSH writes
// one, so a test can put DSA, or something malformed, in any part of it.
type testCert struct {
	Algo       string
	KeyFields  [][]byte // the certified key's fields, after its algorithm name
	Principals []byte
	Critical   []byte
	SigKey     []byte
	Sig        []byte
	Trailing   []byte
}

// keyFields returns the wire fields of key after its algorithm name.
func keyFields(t *testing.T, key []byte, n int) [][]byte {
	t.Helper()
	var head struct {
		Algo string
		Rest []byte `ssh:"rest"`
	}
	if err := ssh.Unmarshal(key, &head); err != nil {
		t.Fatal(err)
	}
	fields, rest := make([][]byte, n), head.Rest
	for i := range fields {
		var f struct {
			F    []byte
			Rest []byte `ssh:"rest"`
		}
		if err := ssh.Unmarshal(rest, &f); err != nil {
			t.Fatal(err)
		}
		fields[i], rest = f.F, f.Rest
	}
	return fields
}

func rawDSAKey(t *testing.T) []byte {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(dsaKey)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func sigOf(format string, n int) []byte {
	return ssh.Marshal(struct {
		Format string
		Blob   []byte
	}{format, make([]byte, n)})
}

// newTestCert is a certificate of algo for a key with fields, signed by an
// ed25519 authority, or by dsaKey when dsaCA.
func newTestCert(t *testing.T, algo string, fields [][]byte, dsaCA bool) testCert {
	t.Helper()
	c := testCert{
		Algo: algo, KeyFields: fields,
		Principals: ssh.Marshal(struct{ S string }{"nas.lan"}),
		SigKey:     newHostKey(t).Marshal(),
		Sig:        sigOf(ssh.KeyAlgoED25519, 64),
	}
	if dsaCA {
		c.SigKey, c.Sig = rawDSAKey(t), sigOf("ssh-dss", 40)
	}
	return c
}

func (c testCert) String() string {
	out := ssh.Marshal(struct {
		Algo  string
		Nonce []byte
	}{c.Algo, make([]byte, 32)})
	for _, f := range c.KeyFields {
		out = append(out, ssh.Marshal(struct{ F []byte }{f})...)
	}
	out = append(out, ssh.Marshal(struct {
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
	}{
		CertType: ssh.HostCert, KeyID: "nas",
		ValidPrincipals: c.Principals, ValidBefore: ssh.CertTimeInfinity,
		CriticalOptions: c.Critical,
		SignatureKey:    c.SigKey, Signature: c.Sig,
	})...)
	return base64.StdEncoding.EncodeToString(append(out, c.Trailing...))
}

// dsaTestCert is an ssh-dss-cert-v01 host certificate for dsaKey.
func dsaTestCert(t *testing.T, dsaCA bool) testCert {
	t.Helper()
	return newTestCert(t, "ssh-dss-cert-v01@openssh.com", keyFields(t, rawDSAKey(t), 4), dsaCA)
}

// dsaCert is dsaTestCert signed by an ed25519 authority, encoded.
func dsaCert(t *testing.T) string {
	t.Helper()
	return dsaTestCert(t, false).String()
}

// clientKeyFile writes a fresh private key for key authentication and returns
// its path.
func clientKeyFile(t *testing.T) string {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// keyAuthAt is serverAt signing in with a key, which is what gets an unknown
// host trusted on first use.
func keyAuthAt(t *testing.T, addr string) *config.ServerConfig {
	t.Helper()
	target := serverAt(t, addr)
	target.AuthMode = "key"
	target.Password = ""
	target.KeyFile = clientKeyFile(t)
	return target
}

func writeKnownHosts(t *testing.T, home, content string) string {
	t.Helper()
	path := filepath.Join(home, ".ssh", "known_hosts")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertUnchanged(t *testing.T, path, content string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content {
		t.Fatalf("known_hosts was written to:\n%s", data)
	}
}

// A host whose own line in known_hosts is corrupt is not a host homebutler
// has never seen. From x/crypto 0.59 knownhosts skips such a line, so the host
// read as unknown and a key-auth connection trusted whatever key answered and
// appended it below the line it could not read. The connection has to stop
// and name the line instead, as it did before.
func TestACorruptLineForAHostIsNotTrustedOnFirstUse(t *testing.T) {
	home := isolatedHome(t)
	server := startRecordingSSHServer(t)
	content := entry("192.0.2.1", newHostKey(t)) + "\n" +
		knownhosts.Normalize(server.addr) + " ssh-ed25519 AAAAC3NzaC1lZDI1NTE5-truncated\n"
	path := writeKnownHosts(t, home, content)

	_, err := connect(keyAuthAt(t, server.addr))
	if err == nil {
		t.Fatal("connected to a host whose known_hosts line could not be read")
	}
	if !strings.Contains(err.Error(), path+":2:") {
		t.Fatalf("the error does not name %s line 2: %v", path, err)
	}
	assertUnchanged(t, path, content)
}

// A host pinned only by a DSA key is not unknown either. 0.58 read it as a
// changed key, since the DSA pin did not match the key the server presented;
// 0.59 skips the line, which would have read it as unknown and trusted
// whatever answered. It is refused, saying why and what to run.
func TestAHostPinnedOnlyByDSAIsNotTrustedOnFirstUse(t *testing.T) {
	home := isolatedHome(t)
	server := startRecordingSSHServer(t)
	content := entry("192.0.2.1", newHostKey(t)) + "\n" +
		knownhosts.Normalize(server.addr) + " ssh-dss " + dsaKey + "\n"
	path := writeKnownHosts(t, home, content)

	_, err := connect(keyAuthAt(t, server.addr))
	if err == nil {
		t.Fatal("connected to a host pinned by a DSA key")
	}
	for _, want := range []string{"DSA", "can no longer check", "homebutler trust nas --reset"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal does not mention %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "HOST KEY CHANGED") {
		t.Fatalf("a DSA pin was reported as a changed key: %v", err)
	}
	if class := Classify(err); class != ClassHostKey {
		t.Fatalf("classed %q, want %q", class, ClassHostKey)
	}
	assertUnchanged(t, path, content)
}

// One stale DSA entry for some other machine must not stop the rest of the
// file working: 0.58, 0.59's own knownhosts and OpenSSH all load it.
func TestADSALineForAnotherHostDoesNotBlockThisOne(t *testing.T) {
	server := startTestSSHServer(t, func(string) (string, uint32) { return "ok", 0 })
	t.Cleanup(server.cleanup)
	home := tempHome(t)
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	content := "oldnas.lan ssh-dss " + dsaKey + "\n" +
		knownhosts.Line([]string{knownhosts.Normalize(server.addr)}, server.pubKey) + "\n"
	path := writeKnownHosts(t, home, content)

	target := serverAt(t, server.addr)
	target.User, target.Password = "tester", "secret"
	client, err := connect(target)
	if err != nil {
		t.Fatalf("a DSA line for another host blocked this one: %v", err)
	}
	client.Close()
	assertUnchanged(t, path, content)
}

// The DSA pin is handed to knownhosts under the real file and line, and only
// a host with nothing but DSA pins is reported as one.
func TestDSAPinsKeepTheirFileAndLine(t *testing.T) {
	other := newHostKey(t)
	content := "# keyscan\n" +
		"nas.lan ssh-dss " + dsaKey + " old key\n" +
		"@revoked * ssh-dss " + dsaKey + "\n" +
		"mixed.lan ssh-dss " + dsaKey + "\n" +
		entry("mixed.lan", other) + "\n" +
		"@cert-authority *.lan ssh-dss " + dsaKey + "\n" +
		"nas.lan ssh-dss-cert-v01@openssh.com " + dsaCert(t) + "\n"
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cb, err := loadKnownHosts(path)
	if err != nil {
		t.Fatalf("a known_hosts with DSA lines was refused: %v", err)
	}
	remote := &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 22}
	presented := newHostKey(t)

	var keyErr *knownhosts.KeyError
	if err := cb("nas.lan:22", remote, presented); !errors.As(err, &keyErr) {
		t.Fatalf("a DSA-pinned host answered %v, want a KeyError", err)
	}
	if !pinnedOnlyByDSA(keyErr.Want) {
		t.Fatalf("nas.lan is pinned only by DSA lines, but was not reported so: %+v", keyErr.Want)
	}
	// knownhosts lists a matching @cert-authority line among the keys it
	// wanted, so the DSA CA on line 6 is one of nas.lan's pins too.
	var lines []int
	for _, k := range keyErr.Want {
		if k.Filename != path {
			t.Fatalf("a pin names %s, not %s", k.Filename, path)
		}
		lines = append(lines, k.Line)
	}
	if len(lines) != 3 || lines[0] != 2 || lines[1] != 6 || lines[2] != 7 {
		t.Fatalf("nas.lan's pins are on lines %v, want 2, 6 and 7", lines)
	}

	if err := cb("mixed.lan:22", remote, presented); !errors.As(err, &keyErr) || pinnedOnlyByDSA(keyErr.Want) {
		t.Fatalf("a host with an ed25519 pin beside its DSA one was reported as DSA-only: %v", err)
	}
	if err := cb("mixed.lan:22", remote, other); err != nil {
		t.Fatalf("the ed25519 pin beside a DSA one stopped working: %v", err)
	}
	if err := cb("unknown.example:22", remote, presented); !errors.As(err, &keyErr) || len(keyErr.Want) != 0 {
		t.Fatalf("a host with no pins at all was not unknown: %v", err)
	}
}

// Everything OpenSSH itself writes or accepts in known_hosts has to keep
// loading: ssh-keyscan's comment lines, blank lines, hashed hosts, a CA line,
// a revoked key, bracketed ports, negated patterns, a trailing comment. And
// the lines still mean what they meant, since matching is left to knownhosts.
func TestKnownHostsKeepsEveryLineOpenSSHWrites(t *testing.T) {
	plain, hashed, ported, ca, revoked := newHostKey(t), newHostKey(t), newHostKey(t), newHostKey(t), newHostKey(t)

	content := "# 192.168.0.4:22 SSH-2.0-OpenSSH_9.6p1 Ubuntu-3ubuntu13\n" +
		"\n" +
		"   \t\n" +
		"  # an indented comment\n" +
		entry("192.168.0.4,pi.lan", plain) + " root@pi\n" +
		entry(knownhosts.HashHostname("192.168.0.9"), hashed) + "\n" +
		"\t" + entry("[192.168.0.5]:2222", ported) + "\r\n" +
		entry("*.lan,!evil.lan", plain) + "\n" +
		"@cert-authority " + entry("*.example.com", ca) + "\n" +
		"@revoked " + entry("*", revoked) + "\n" +
		"oldnas.lan ssh-dss " + dsaKey + "\n"
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	cb, err := loadKnownHosts(path)
	if err != nil {
		t.Fatalf("a known_hosts of lines OpenSSH writes was refused: %v", err)
	}

	remote := &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 22}
	for _, c := range []struct {
		host string
		key  ssh.PublicKey
		ok   bool
	}{
		{"192.168.0.4:22", plain, true},
		{"pi.lan:22", plain, true},
		{"192.168.0.9:22", hashed, true},
		{"192.168.0.9:22", plain, false},
		{"[192.168.0.5]:2222", ported, true},
		{"nas.lan:22", plain, true},
		{"evil.lan:22", plain, false},
		{"192.168.0.4:22", revoked, false},
	} {
		if got := cb(c.host, remote, c.key) == nil; got != c.ok {
			t.Errorf("%s accepted = %v, want %v", c.host, got, c.ok)
		}
	}
}

// knownHostsCorpus is lines knownhosts parses and lines it does not, chosen so
// that loosening or reordering any rule in checkKnownHostsLine moves at least
// one of them to the wrong side.
func knownHostsCorpus(t *testing.T) (parses, fails []string) {
	t.Helper()
	key := newHostKey(t)
	blob := strings.Fields(entry("h", key))[2]
	rsaBlob := strings.Fields(entry("h", rsaHostKey(t)))[2]

	ecdsaPrivate, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecdsaKey, err := ssh.NewPublicKey(&ecdsaPrivate.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	var ecdsaWire struct {
		Name, Curve string
		Point       []byte
	}
	if err := ssh.Unmarshal(ecdsaKey.Marshal(), &ecdsaWire); err != nil {
		t.Fatal(err)
	}
	skECDSA, err := ssh.ParsePublicKey(ssh.Marshal(struct {
		Name, Curve string
		Point       []byte
		App         string
	}{ssh.KeyAlgoSKECDSA256, "nistp256", ecdsaWire.Point, "ssh:"}))
	if err != nil {
		t.Fatal(err)
	}
	skEd25519, err := ssh.ParsePublicKey(ssh.Marshal(struct {
		Name string
		Key  []byte
		App  string
	}{ssh.KeyAlgoSKED25519, key.Marshal()[19:], "ssh:"}))
	if err != nil {
		t.Fatal(err)
	}

	_, caPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caSigner, err := ssh.NewSignerFromKey(caPrivate)
	if err != nil {
		t.Fatal(err)
	}
	cert := &ssh.Certificate{Key: key, CertType: ssh.HostCert, ValidPrincipals: []string{"h"}, ValidBefore: ssh.CertTimeInfinity}
	if err := cert.SignCert(rand.Reader, caSigner); err != nil {
		t.Fatal(err)
	}

	tabbed := "192.168.0.4\tssh-ed25519\t" + blob
	parses = []string{
		entry("192.168.0.4", key),
		entry("192.168.0.4", key) + " a trailing comment",
		entry(knownhosts.HashHostname("192.168.0.4"), key),
		entry("[192.168.0.4]:2222,192.168.0.4", key),
		entry("!bad,*.lan", key),
		entry("![192.168.0.4]:2222,*.lan", key),
		entry(",,host", key),
		entry("2001:db8::1", key),
		entry("[2001:db8::1]:2222", key),
		entry("fe80::1%eth0", key),
		tabbed,
		"@cert-authority\t" + tabbed,
		"192.168.0.4 \t ssh-ed25519\t \t" + blob + "\t comment",
		entry("192.168.0.4", key) + "\r",   // a CRLF line ending; the scanner drops it
		entry("192.168.0.4", key) + "\r\r", // and base64 skips the CR that is left
		"\v" + entry("192.168.0.4", key),   // a host field may start with anything
		entry("192.168.0.4", ecdsaKey),
		entry("192.168.0.4", skECDSA),
		entry("192.168.0.4", skEd25519),
		entry("192.168.0.4", cert),
		"@cert-authority " + entry("*", key),
		"@cert-authority " + entry(knownhosts.HashHostname("192.168.0.4"), key),
		"@revoked " + entry("*", key),
		"@revoked " + entry("[unclosed", key),            // a revoked key's host field is never read
		"@revoked " + entry("|2|c2FsdA==|aGFzaA==", key), // nor hashed
	}
	fails = []string{
		"192.168.0.4",
		"192.168.0.4 ssh-ed25519",
		"192.168.0.4 ssh-ed25519 not*base64",
		"192.168.0.4 ssh-ed25519 " + blob[:20],
		"192.168.0.4 ssh-rsa " + blob,
		"192.168.0.4 ssh-ed25519 " + rsaBlob,
		"192.168.0.4\tssh-ed25519",
		"@revoked",
		"@cert-authority",
		"@cert-authority @revoked " + entry("*", key),
		"@unknown " + entry("*", key),
		entry("|1|c2FsdA==", key),
		entry("|1|not*base64|aGFzaA==", key),
		entry("|1|c2FsdA==|not*base64", key),
		entry("|2|c2FsdA==|aGFzaA==", key),
		entry("host,!", key),
		entry("[192.168.0.4", key),
		entry("![192.168.0.4", key),
		entry("*.lan,![192.168.0.4", key),
		entry("[192.168.0.4]:22:22", key),
		entry("[2001:db8::1", key),
		"@cert-authority " + entry("[unclosed", key),
		"@cert-authority " + entry("!", key),
		"@cert-authority " + entry("|2|c2FsdA==|aGFzaA==", key),
		"@cert-authority " + entry("|1|c2FsdA==", key),
		entry("192.168.0.4", key) + "\v", // only space and tab are trimmed
		"192.168.0.4 ssh-ed25519\v" + blob,
		"192.168.0.4\rssh-ed25519 " + blob, // CR is not a separator
		"192.168.0.4 ssh-ed25519-cert-v01@openssh.com " + blob,
		"192.168.0.4 ssh-ed25519 " + strings.Fields(entry("h", cert))[2],
		"192.168.0.4 ssh-dss " + blob,
	}
	return parses, fails
}

// The check decides only what knownhosts would skip, so each line has to be
// refused by both or by neither. knownhosts still refuses a file whose only
// line is bad, which is what each line is compared against, so an upgrade
// that changes what it can parse fails here rather than drifting quietly.
func TestKnownHostsCheckAgreesWithKnownhostsOnEachLine(t *testing.T) {
	parses, fails := knownHostsCorpus(t)
	dir := t.TempDir()
	for i, line := range append(parses, fails...) {
		wantErr := i >= len(parses)
		path := filepath.Join(dir, "known_hosts")
		data := []byte(line + "\n")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		_, theirs := knownhosts.New(path)
		_, ours := checkKnownHosts(path, data)
		if (theirs != nil) != wantErr || (ours != nil) != wantErr {
			t.Errorf("line %d %q: want an error %v; knownhosts says %v, the check says %v", i, line, wantErr, theirs, ours)
		}
		if ours != nil && !strings.Contains(ours.Error(), path+":1:") {
			t.Errorf("line %d: the error does not name %s line 1: %v", i, path, ours)
		}
	}
}

// 0.59's knownhosts skips every DSA line, so it cannot be the reference for
// them; these are the lines 0.58 parsed and refused. A DSA line whose key or
// host field is malformed still stops the file, as it did.
func TestDSALinesAreCheckedAsBefore(t *testing.T) {
	parses, fails := dsaCorpus(t)
	dir := t.TempDir()
	for i, line := range append(parses, fails...) {
		wantErr := i >= len(parses)
		path := filepath.Join(dir, "known_hosts")
		data := []byte(line + "\n")
		_, err := checkKnownHosts(path, data)
		if (err != nil) != wantErr {
			t.Errorf("line %d %q: want an error %v, got %v", i, line, wantErr, err)
		}
		if err != nil && !strings.Contains(err.Error(), path+":1:") {
			t.Errorf("line %d: the error does not name %s line 1: %v", i, path, err)
		}
	}
}

// dsaCorpus is DSA lines 0.58 parsed and DSA lines it refused.
func dsaCorpus(t *testing.T) (parses, fails []string) {
	t.Helper()
	cert := dsaCert(t)
	edFields := keyFields(t, newHostKey(t).Marshal(), 1)
	rsaFields := keyFields(t, rsaHostKey(t).Marshal(), 2)
	// broken returns a DSA certificate, or an ed25519 one signed by a DSA
	// authority, with one part spoiled by spoil.
	broken := func(dsaKeyed bool, spoil func(*testCert)) string {
		c := newTestCert(t, ssh.CertAlgoED25519v01, edFields, true)
		if dsaKeyed {
			c = dsaTestCert(t, false)
		}
		spoil(&c)
		return c.String()
	}
	parses = []string{
		"nas.lan ssh-dss " + dsaKey,
		"nas.lan,192.168.0.7 ssh-dss " + dsaKey + " root@nas",
		knownhosts.HashHostname("nas.lan") + " ssh-dss " + dsaKey,
		"[nas.lan]:2222\tssh-dss\t" + dsaKey,
		"@cert-authority *.lan ssh-dss " + dsaKey,
		"@revoked * ssh-dss " + dsaKey,
		"nas.lan ssh-dss-cert-v01@openssh.com " + cert,
		"nas.lan ssh-dss-cert-v01@openssh.com " + dsaTestCert(t, true).String(),
		"nas.lan ssh-ed25519-cert-v01@openssh.com " + newTestCert(t, ssh.CertAlgoED25519v01, edFields, true).String(),
		"nas.lan ssh-rsa-cert-v01@openssh.com " + newTestCert(t, ssh.CertAlgoRSAv01, rsaFields, true).String(),
		"@revoked * ssh-ed25519-cert-v01@openssh.com " + newTestCert(t, ssh.CertAlgoED25519v01, edFields, true).String(),
	}
	bigger := func(p, q, g, y *big.Int) (*big.Int, *big.Int, *big.Int, *big.Int) {
		return new(big.Int).Lsh(p, 1), q, g, y
	}
	zeroY := func(p, q, g, _ *big.Int) (*big.Int, *big.Int, *big.Int, *big.Int) {
		return p, q, g, big.NewInt(0)
	}
	gOverP := func(p, q, _, y *big.Int) (*big.Int, *big.Int, *big.Int, *big.Int) {
		return p, q, new(big.Int).Add(p, big.NewInt(1)), y
	}
	rawKey, _ := base64.StdEncoding.DecodeString(dsaKey)
	fails = []string{
		"nas.lan ssh-dss " + dsaKey[:40] + "*" + dsaKey[41:],
		"nas.lan ssh-dss " + dsaKey[:80],
		"nas.lan ssh-dss " + base64.StdEncoding.EncodeToString(append(rawKey, 0)),
		"nas.lan ssh-dss " + dsaWith(t, bigger),
		"nas.lan ssh-dss " + dsaWith(t, zeroY),
		"nas.lan ssh-dss " + dsaWith(t, gOverP),
		"nas.lan ssh-ed25519 " + dsaKey,
		"nas.lan ssh-dss-cert-v01@openssh.com " + dsaKey,
		"nas.lan ssh-dss " + cert,
		"nas.lan ssh-dss-cert-v01@openssh.com " + cert[:len(cert)-24],
		"[nas.lan ssh-dss " + dsaKey,
		"nas.lan,! ssh-dss " + dsaKey,
		"|1|c2FsdA== ssh-dss " + dsaKey,
		"@cert-authority [unclosed ssh-dss " + dsaKey,
		"@bogus nas.lan ssh-dss " + dsaKey,
	}
	for _, dsaKeyed := range []bool{true, false} {
		algo := "ssh-ed25519-cert-v01@openssh.com"
		if dsaKeyed {
			algo = "ssh-dss-cert-v01@openssh.com"
		}
		for _, spoil := range []func(*testCert){
			func(c *testCert) { c.Principals = []byte{0, 0, 0, 9, 'n'} },
			func(c *testCert) { c.Critical = []byte{0, 0, 0, 3, 'a'} },
			func(c *testCert) {
				c.SigKey = ssh.Marshal(struct{ S string }{ssh.CertAlgoED25519v01})
			},
			func(c *testCert) { c.SigKey = []byte("junk") },
			func(c *testCert) { c.Sig = append(c.Sig, 1) },
			func(c *testCert) { c.Sig = []byte{0, 0, 0, 1} },
			func(c *testCert) { c.Trailing = []byte{0} },
			func(c *testCert) { c.KeyFields = c.KeyFields[:len(c.KeyFields)-1] },
		} {
			fails = append(fails, "nas.lan "+algo+" "+broken(dsaKeyed, spoil))
		}
	}
	badCA, _ := base64.StdEncoding.DecodeString(dsaWith(t, bigger))
	fails = append(fails,
		"nas.lan ssh-ed25519-cert-v01@openssh.com "+broken(false, func(c *testCert) { c.SigKey = badCA }),
		"nas.lan ssh-ed25519-cert-v01@openssh.com "+broken(false, func(c *testCert) { c.KeyFields = [][]byte{make([]byte, 31)} }),
		"nas.lan ssh-dss-cert-v01@openssh.com "+broken(true, func(c *testCert) { c.SigKey = badCA }),
		"nas.lan ssh-ed25519-cert-v01@openssh.com "+newTestCert(t, ssh.CertAlgoRSAv01, rsaFields, true).String(),
	)
	return parses, fails
}

// rsaHostKey is an RSA host key, for a line whose stated type does not match
// the key it carries.
func rsaHostKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(&private.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// noStaging makes staging a copy of known_hosts fail, the way it does with a
// read-only root and no writable $TMPDIR. between, if given, runs between the
// first read of the file and the second.
func noStaging(t *testing.T, between func()) {
	t.Helper()
	orig := stageKnownHosts
	stageKnownHosts = func([]byte) (string, func(), error) {
		if between != nil {
			between()
		}
		return "", nil, errors.New("read-only file system")
	}
	t.Cleanup(func() { stageKnownHosts = orig })
}

// A container with a read-only root is a common way to run homebutler, and
// with nowhere to stage a copy the file itself is read, twice.
func TestKnownHostsIsReadInPlaceWhenNoCopyCanBeStaged(t *testing.T) {
	known, other := newHostKey(t), newHostKey(t)
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte("# keyscan\n"+entry("192.168.0.4", known)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	noStaging(t, nil)

	cb, err := loadKnownHosts(path)
	if err != nil {
		t.Fatalf("known_hosts could not be read without a staged copy: %v", err)
	}
	remote := &net.TCPAddr{IP: net.ParseIP("192.168.0.4"), Port: 22}
	if err := cb(piAddr, remote, known); err != nil {
		t.Fatalf("the pinned key was refused: %v", err)
	}
	var keyErr *knownhosts.KeyError
	if err := cb(piAddr, remote, other); !errors.As(err, &keyErr) || len(keyErr.Want) != 1 || keyErr.Want[0].Filename != path {
		t.Fatalf("another key for a pinned host answered %v", err)
	}
}

func TestAConnectionWorksWhenNoCopyCanBeStaged(t *testing.T) {
	server := startTestSSHServer(t, func(string) (string, uint32) { return "ok", 0 })
	t.Cleanup(server.cleanup)
	writeKnownHostsForTest(t, server)
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	noStaging(t, nil)

	target := serverAt(t, server.addr)
	target.User, target.Password = "tester", "secret"
	client, err := connect(target)
	if err != nil {
		t.Fatalf("connecting without a staged copy failed: %v", err)
	}
	client.Close()
}

// A line that goes bad between the two reads is caught by the second check,
// against the line it is on.
func TestTheSecondReadIsCheckedToo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	good := entry("192.168.0.4", newHostKey(t)) + "\n"
	if err := os.WriteFile(path, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	noStaging(t, func() {
		if err := os.WriteFile(path, []byte(good+"192.168.0.9 ssh-ed25519 truncated\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	})

	_, err := loadKnownHosts(path)
	if err == nil || !strings.Contains(err.Error(), path+":2:") {
		t.Fatalf("a line that went bad between the reads was not named: %v", err)
	}
}

// Lines that still parse but are not the ones checked are not read either.
func TestAFileThatChangedBetweenTheReadsIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte(entry("192.168.0.4", newHostKey(t))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	noStaging(t, func() {
		if err := os.WriteFile(path, []byte(entry("192.168.0.4", newHostKey(t))+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	})

	_, err := loadKnownHosts(path)
	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "changed while it was being read") {
		t.Fatalf("a file that changed between the reads was not refused: %v", err)
	}
}

// Read in place, a DSA line is skipped, and the host it pins would be trusted
// on first use. Only that case is refused, saying what to do.
func TestADSALineIsRefusedWhenNoCopyCanBeStaged(t *testing.T) {
	home := isolatedHome(t)
	server := startRecordingSSHServer(t)
	content := entry("192.0.2.1", newHostKey(t)) + "\n" +
		knownhosts.Normalize(server.addr) + " ssh-dss " + dsaKey + "\n"
	path := writeKnownHosts(t, home, content)
	noStaging(t, nil)

	_, err := connect(keyAuthAt(t, server.addr))
	if err == nil {
		t.Fatal("connected to a DSA-pinned host with nowhere to stage the pin")
	}
	for _, want := range []string{path, "DSA", "$TMPDIR", "read-only file system"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal does not mention %q: %v", want, err)
		}
	}
	assertUnchanged(t, path, content)
}

// Read in place, knownhosts reads the file a third time, after both checked
// reads. A change made while it reads is caught by reading once more.
func TestAFileChangedWhileKnownhostsReadsItIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte(entry("192.168.0.4", newHostKey(t))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	noStaging(t, nil)
	orig := knownhostsNew
	knownhostsNew = func(files ...string) (ssh.HostKeyCallback, error) {
		// The victim's pin is gone by the time knownhosts reads the file.
		if err := os.WriteFile(path, []byte(entry("192.0.2.1", newHostKey(t))+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return orig(files...)
	}
	t.Cleanup(func() { knownhostsNew = orig })

	_, err := loadKnownHosts(path)
	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "changed while it was being read") {
		t.Fatalf("a file changed while knownhosts read it was not refused: %v", err)
	}
}

// A certificate signed by a DSA authority fails on that key alone in 0.59. It
// is read as a DSA line is: the file loads, and a host pinned only by it is
// reported as pinned by DSA rather than read as unknown.
func TestAHostPinnedOnlyByACertificateFromADSAAuthorityIsNotUnknown(t *testing.T) {
	cert := newTestCert(t, ssh.CertAlgoED25519v01, keyFields(t, newHostKey(t).Marshal(), 1), true)
	content := entry("192.0.2.1", newHostKey(t)) + "\n" +
		"nas.lan ssh-ed25519-cert-v01@openssh.com " + cert.String() + "\n"
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cb, err := loadKnownHosts(path)
	if err != nil {
		t.Fatalf("a certificate from a DSA authority refused the file: %v", err)
	}
	var keyErr *knownhosts.KeyError
	remote := &net.TCPAddr{IP: net.ParseIP("192.0.2.9"), Port: 22}
	if err := cb("nas.lan:22", remote, newHostKey(t)); !errors.As(err, &keyErr) || !pinnedOnlyByDSA(keyErr.Want) {
		t.Fatalf("a host pinned only by a certificate from a DSA authority answered %v", err)
	}
	if keyErr.Want[0].Filename != path || keyErr.Want[0].Line != 2 {
		t.Fatalf("the pin does not name %s line 2: %+v", path, keyErr.Want[0])
	}
}

// knownhosts reads a copy, so a revoked key would be reported against the
// copy's name, a file that is gone by then.
func TestARevokedKeyNamesTheRealFile(t *testing.T) {
	revoked := newHostKey(t)
	content := "# keyscan\n@revoked * " + entry("", revoked)[1:] + "\n"
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cb, err := loadKnownHosts(path)
	if err != nil {
		t.Fatal(err)
	}
	var revokedErr *knownhosts.RevokedError
	remote := &net.TCPAddr{IP: net.ParseIP("192.0.2.9"), Port: 22}
	if err := cb("nas.lan:22", remote, revoked); !errors.As(err, &revokedErr) {
		t.Fatalf("a revoked key answered %v", err)
	}
	if revokedErr.Revoked.Filename != path || revokedErr.Revoked.Line != 2 {
		t.Fatalf("the revocation names %s line %d, want %s line 2", revokedErr.Revoked.Filename, revokedErr.Revoked.Line, path)
	}
}
