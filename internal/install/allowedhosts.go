package install

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/Higangssh/homebutler/internal/composefile"
	"github.com/Higangssh/homebutler/internal/util"
)

// allowedHostsVar is the variable homepage reads the Host headers it answers
// from, compared letter by letter, port included. Every other one but its own
// localhost:3000 gets HTTP 400, which is what keeps a web page from reading it
// under a name of its own (DNS rebinding).
const allowedHostsVar = "HOMEPAGE_ALLOWED_HOSTS"

// allowedHosts is what to write there: the names and addresses of this server
// with the port the app is published on, and every entry its compose file here
// has already. Nothing tells one that somebody added from an old address of
// this server, so none is dropped; one with the port the app had before gets the
// new one. A file that has a list this cannot read is an error, and is left
// alone.
func allowedHosts(app App, composeFile, port string) (string, error) {
	old, err := composefile.Env(composeFile, app.ContainerName(), allowedHostsVar)
	if util.IsPermissionError(err) {
		return "", util.NewHintError("cannot read "+composeFile+", which holds "+app.Name+"'s "+allowedHostsVar, err, "sudo homebutler install "+app.Name)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("could not read %s from the compose file of the %s that is installed, and names you added to it would be lost: %w. "+
			"Write the names themselves into %s, or move that file away to start with a new list", allowedHostsVar, app.Name, err, composeFile)
	}
	if strings.TrimSpace(old) == "*" {
		return "*", nil // means any name only when it stands alone
	}

	var hosts []string
	add := func(host string) {
		if host != "" && !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	for _, name := range serverNames() {
		add(hostHeader(name, port))
	}
	was := hostHeader("", loadInstalled()[app.Name].Port)
	for _, host := range strings.Split(old, ",") {
		host = strings.TrimSpace(host)
		if name, ok := strings.CutSuffix(host, was); ok && len(was) > 1 {
			host = hostHeader(name, port)
		}
		add(host)
	}
	return strings.Join(hosts, ","), nil
}

// hostHeader is what a browser sends for a name and a port. It leaves out 80.
func hostHeader(name, port string) string {
	if port == "80" {
		return name
	}
	return name + ":" + port
}

var hostName = regexp.MustCompile(`^[a-z0-9_][a-z0-9_.-]*$`)

// serverNames is what this server can be reached by, as far as it knows itself.
// A test replaces it.
var serverNames = func() []string {
	names := []string{"localhost", "127.0.0.1"}
	if host, err := os.Hostname(); err == nil {
		names = append(names, namesOfHost(host)...)
	}
	interfaces, err := net.Interfaces()
	if err != nil {
		return names
	}
	for _, i := range interfaces {
		addrs, err := i.Addrs()
		if err != nil || i.Flags&net.FlagUp == 0 {
			continue
		}
		for _, addr := range addrs {
			if n, ok := addr.(*net.IPNet); ok && reachableAt(i.Name, n.IP) {
				names = append(names, n.IP.String())
			}
		}
	}
	return names
}

// namesOfHost is the host name in lower case, which is how a browser sends it,
// its first part, and that with .local, which mDNS answers to.
func namesOfHost(host string) []string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if !hostName.MatchString(host) || host == "localhost" {
		return nil
	}
	short, _, _ := strings.Cut(host, ".")
	return []string{host, short, short + ".local"}
}

// containerNetwork is an interface that a container engine or a hypervisor made
// for its own network. br-<id> is Docker's; br0 is mostly the LAN.
var containerNetwork = regexp.MustCompile(`^(docker|br-[0-9a-f]{12}$|veth|podman|cni|virbr|lxcbr|lxdbr|vmnet|vboxnet)`)

// reachableAt reports whether an address of an interface is one that other
// machines reach this one by. An IPv6 address is left out: a server has several,
// they change, and nobody types them.
func reachableAt(iface string, ip net.IP) bool {
	return ip.To4() != nil && ip.IsGlobalUnicast() && !containerNetwork.MatchString(iface)
}
