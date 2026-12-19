package doctor

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// The certificates list can be written from the dashboard and doctor's answer
// goes back to it, so a failure reads the same whether the port was closed,
// answered without TLS, or never answered.
func TestAFailedCertificateReadSaysNothingAboutThePort(t *testing.T) {
	target := CertTarget{Label: "127.0.0.1:6379", Host: "127.0.0.1", Port: "6379"}
	var details []string
	for _, err := range []error{errNoAnswer, errors.New("connection refused"), errors.New("tls: first record does not look like a TLS handshake")} {
		r := &Result{}
		checkCertificates(r, []CertProbe{{Target: target, Err: err}}, time.Now(), nil)
		if len(r.Findings) != 1 {
			t.Fatalf("findings: %+v", r.Findings)
		}
		details = append(details, r.Findings[0].Detail)
	}
	for _, d := range details {
		if d != "No certificate could be read from 127.0.0.1:6379." {
			t.Fatalf("details told the failures apart: %q", details)
		}
	}
}

// A name that resolves to a metadata address is refused after resolving,
// where the config check, which sees only the name, cannot.
func TestCertificateDialRefusesMetadataAddresses(t *testing.T) {
	for _, addr := range []string{"169.254.169.254:80", "[fe80::1]:443", "[fd00:ec2::254]:80"} {
		if err := refuseMetadata("tcp", addr, nil); !errors.Is(err, errMetadata) {
			t.Errorf("%s: got %v", addr, err)
		}
	}
	for _, addr := range []string{"127.0.0.1:443", "192.168.1.10:443", "[::1]:443"} {
		if err := refuseMetadata("tcp", addr, nil); err != nil {
			t.Errorf("%s: got %v", addr, err)
		}
	}

	// Through the real dialler: a listener on loopback is reached, so the
	// guard is what stops a metadata address rather than the network.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := certDial(ctx, ln.Addr().String())
	if err != nil {
		t.Fatalf("loopback: %v", err)
	}
	_ = conn.Close()
	if _, err := certDial(ctx, "169.254.169.254:80"); !errors.Is(err, errMetadata) {
		t.Fatalf("metadata: got %v", err)
	}
}
