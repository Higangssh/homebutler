package remote

import (
	"net"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/ledger"
)

// The origin reaches the remote homebutler through a shell, whatever is in a
// client's name, and a command without one is sent as it always was.
func TestTheOriginReachesTheRemoteCommand(t *testing.T) {
	var ran string
	server := startTestSSHServer(t, func(cmd string) (string, uint32) {
		if strings.Contains(cmd, "docker restart web") {
			ran = cmd
		}
		return "{}\n", 0
	})
	defer server.cleanup()
	writeKnownHostsForTest(t, server)
	host, portStr, err := net.SplitHostPort(server.addr)
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(portStr)
	srv := &config.ServerConfig{Name: "pi", Host: host, Port: port, User: "tester", AuthMode: "password", Password: "secret"}

	if _, err := Run(srv, "docker", "restart", "web"); err != nil {
		t.Fatal(err)
	}
	if ran == "" || strings.Contains(ran, ledger.OriginEnv) {
		t.Errorf("without an origin the command was %q", ran)
	}

	want := ledger.Origin{Via: ledger.ViaMCP, Client: `it's; $(touch /tmp/x) "agent"`}.Encode()
	if _, err := Run(srv.WithOrigin(want), "docker", "restart", "web"); err != nil {
		t.Fatal(err)
	}
	i := strings.LastIndex(ran, "; ")
	out, err := exec.Command("sh", "-c", ran[:i]+`; printf %s "$`+ledger.OriginEnv+`"`).Output()
	if err != nil || string(out) != want {
		t.Errorf("the shell there reads %q (%v), want %q\n%s", out, err, want, ran)
	}
}
