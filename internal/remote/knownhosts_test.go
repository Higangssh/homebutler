package remote

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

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

// A host whose own line in known_hosts is corrupt is not a host homebutler
// has never seen. From x/crypto 0.59 knownhosts skips such a line, so the host
// read as unknown and a key-auth connection trusted whatever key answered and
// appended it below the line it could not read. The connection has to stop
// and name the line instead, as it did before.
func TestACorruptLineForAHostIsNotTrustedOnFirstUse(t *testing.T) {
	home := isolatedHome(t)
	server := startRecordingSSHServer(t)

	path := filepath.Join(home, ".ssh", "known_hosts")
	content := entry("192.0.2.1", newHostKey(t)) + "\n" +
		knownhosts.Normalize(server.addr) + " ssh-ed25519 AAAAC3NzaC1lZDI1NTE5-truncated\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	target := serverAt(t, server.addr)
	target.AuthMode = "key"
	target.Password = ""
	target.KeyFile = clientKeyFile(t)

	_, err := connect(target)
	if err == nil {
		t.Fatal("connected to a host whose known_hosts line could not be read")
	}
	if !strings.Contains(err.Error(), path+":2:") {
		t.Fatalf("the error does not name %s line 2: %v", path, err)
	}
	data, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != content {
		t.Fatalf("known_hosts was written to:\n%s", data)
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
		"\t" + entry("[192.168.0.5]:2222", ported) + "\n" +
		entry("*.lan,!evil.lan", plain) + "\n" +
		"@cert-authority " + entry("*.example.com", ca) + "\n" +
		"@revoked " + entry("*", revoked) + "\n"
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

// The check decides only what knownhosts would skip, so each line has to be
// refused by both or by neither. knownhosts still refuses a file whose only
// line is bad, which is what each line is compared against, so an upgrade
// that changes what it can parse fails here rather than drifting quietly.
func TestKnownHostsCheckAgreesWithKnownhostsOnEachLine(t *testing.T) {
	key := newHostKey(t)
	blob := strings.TrimPrefix(knownhosts.Line([]string{"h"}, key), "h ssh-ed25519 ")
	rsaBlob := strings.Fields(knownhosts.Line([]string{"h"}, rsaHostKey(t)))[2]

	parses := []string{
		entry("192.168.0.4", key),
		entry("192.168.0.4", key) + " a trailing comment",
		entry(knownhosts.HashHostname("192.168.0.4"), key),
		entry("[192.168.0.4]:2222,192.168.0.4", key),
		entry("!bad,*.lan", key),
		entry(",,host", key),
		"@cert-authority " + entry("*", key),
		"@revoked " + entry("*", key),
		"@revoked " + entry("[unclosed", key), // a revoked key's host field is never read
	}
	fails := []string{
		"192.168.0.4",
		"192.168.0.4 ssh-ed25519",
		"192.168.0.4 ssh-ed25519 not*base64",
		"192.168.0.4 ssh-ed25519 " + blob[:20],
		"192.168.0.4 ssh-rsa " + blob,
		"192.168.0.4 ssh-ed25519 " + rsaBlob,
		"@revoked",
		"@cert-authority @revoked " + entry("*", key),
		"@unknown " + entry("*", key),
		entry("|1|c2FsdA==", key),
		entry("|1|not*base64|aGFzaA==", key),
		entry("|1|c2FsdA==|not*base64", key),
		entry("|2|c2FsdA==|aGFzaA==", key),
		entry("host,!", key),
		entry("[192.168.0.4", key),
		entry("[192.168.0.4]:22:22", key),
	}

	dir := t.TempDir()
	for i, line := range append(parses, fails...) {
		wantErr := i >= len(parses)
		path := filepath.Join(dir, "known_hosts")
		if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, theirs := knownhosts.New(path)
		ours := checkKnownHosts(path)
		if (theirs != nil) != wantErr || (ours != nil) != wantErr {
			t.Errorf("line %d %q: want an error %v; knownhosts says %v, the check says %v", i, line, wantErr, theirs, ours)
		}
		if ours != nil && !strings.Contains(ours.Error(), path+":1:") {
			t.Errorf("line %d: the error does not name %s line 1: %v", i, path, ours)
		}
	}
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
