package remote

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// The setup wizard asks this before it says that a server is ready. It used to
// open a TCP connection and call that connected.
func TestCheckLoginSignsIn(t *testing.T) {
	// Named, because the machine the test runs on may have a homebutler.
	s := newBinServer(t, "homebutler-not-here")
	if version, err := CheckLogin(s.cfg); err != nil || version != "" {
		t.Errorf("without a homebutler there: %q, %v", version, err)
	}
	if names := s.names(t, "."); names != "" {
		t.Errorf("the check left something on the server: %s", names)
	}
	s.cfg.BinPath = ""
	// Where a command finds it, which is not on the PATH of the session.
	s.write(t, ".local/bin/homebutler", printsVersion("1.2.3"))
	if version, err := CheckLogin(s.cfg); err != nil || version != "1.2.3" {
		t.Errorf("with one: %q, %v", version, err)
	}

	s.cfg.Password = "wrong"
	if _, err := CheckLogin(s.cfg); Classify(err) != ClassAuthentication {
		t.Errorf("a wrong password: classed %q, %v", Classify(err), err)
	}

	// The wizard's check must not be a way around the rule for passwords.
	tempHome(t)
	if _, err := CheckLogin(s.cfg); Classify(err) != ClassHostKey || !strings.Contains(err.Error(), "homebutler trust pi") {
		t.Errorf("a host that is not trusted: classed %q, %v", Classify(err), err)
	}
}

// A key the server does not accept, on the first connection, was reported as a
// host key problem and sent people to `homebutler trust`, which had nothing
// left to do.
func TestARefusedKeyOnANewHostIsNotAHostKeyProblem(t *testing.T) {
	s := newBinServer(t, "")
	home := tempHome(t)
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := gossh.MarshalPrivateKey(private, "")
	if err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(home, "id_ed25519")
	if err := os.WriteFile(key, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	s.cfg.AuthMode, s.cfg.Password, s.cfg.KeyFile = "key", "", key

	_, err = CheckLogin(s.cfg)
	if Classify(err) != ClassAuthentication || strings.Contains(err.Error(), "homebutler trust") {
		t.Errorf("classed %q: %v", Classify(err), err)
	}
}

// Only a host nothing is recorded for is one to trust as the next step.
func TestAChangedHostKeyIsToldFromANewHost(t *testing.T) {
	server := startRecordingSSHServer(t)
	addr := knownhosts.Normalize(server.addr)
	nas := keyAuthAt(t, server.addr)
	nas.AuthMode, nas.Password, nas.KeyFile = "password", "secret", ""
	for _, c := range []struct {
		name, known string
		mismatch    bool
	}{
		{"changed", entry(addr, newHostKey(t)) + "\n", true},
		{"pinned by DSA", addr + " ssh-dss " + dsaKey + "\n", true},
		{"new", entry("192.0.2.1", newHostKey(t)) + "\n", false},
	} {
		writeKnownHosts(t, isolatedHome(t), c.known)
		_, err := CheckLogin(nas)
		if Classify(err) != ClassHostKey || IsHostKeyMismatch(err) != c.mismatch {
			t.Errorf("%s: classed %q, mismatch %v: %v", c.name, Classify(err), IsHostKeyMismatch(err), err)
		}
	}
}
