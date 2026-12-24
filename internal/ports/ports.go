package ports

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/Higangssh/homebutler/internal/util"
)

type PortInfo struct {
	Protocol string `json:"protocol"`
	Address  string `json:"address"`
	Port     string `json:"port"`
	PID      string `json:"pid,omitempty"`
	Process  string `json:"process,omitempty"`
	// Container is the container publishing this port, when one does.
	//
	// It is separate from Process rather than filled into it because they are
	// different facts: Process is what the operating system said is holding
	// the socket, and on Linux a published port is held by root's
	// docker-proxy — so an ordinary user is told nothing. The container that
	// published it is known anyway, from the same collection run.
	Container string `json:"container,omitempty"`
}

// IsPublicBind reports whether a listener's bind address covers every
// interface rather than loopback or one specific address.
//
// The address comes straight from the platform tool, which spells the wildcard
// several ways: ss prints 0.0.0.0 for IPv4, [::] for an IPv6-only socket and *
// for a dual-stack one, lsof prints * for all of them, and netstat prints ::.
// An empty address means the parser could not read the column — treated as
// public so an unreadable listener is flagged rather than quietly cleared.
//
// This is the single predicate behind exposure reporting in both `inventory
// scan` and `doctor`. Keep it that way: two copies would let those commands
// disagree about what "public" means.
func IsPublicBind(addr string) bool {
	switch strings.Trim(addr, "[]") {
	case "*", "0.0.0.0", "::", "":
		return true
	default:
		return false
	}
}

// Public groups the listeners that cover every interface by port and protocol,
// such as "8080/tcp". Listening on 0.0.0.0 and on [::] is two sockets and one
// port to a reader, and report counting the first while doctor counted the
// second sent people looking for a port that was not there.
func Public(all []PortInfo) map[string][]PortInfo {
	out := map[string][]PortInfo{}
	for _, p := range all {
		if IsPublicBind(p.Address) {
			key := p.Port + "/" + p.Protocol
			out[key] = append(out[key], p)
		}
	}
	return out
}

// Result holds the port list and metadata about the scan.
type Result struct {
	Ports          []PortInfo `json:"ports"`
	MissingProcess bool       `json:"missing_process,omitempty"`
}

func List() (*Result, error) {
	var ports []PortInfo
	var err error

	switch runtime.GOOS {
	case "darwin":
		ports, err = listDarwin()
	case "linux":
		ports, err = listLinux()
	default:
		return nil, fmt.Errorf("unsupported OS: %s", runtime.GOOS)
	}
	if err != nil {
		return nil, err
	}

	missing := false
	for _, p := range ports {
		if p.Process == "" {
			missing = true
			break
		}
	}

	return &Result{Ports: ports, MissingProcess: missing}, nil
}

func listDarwin() ([]PortInfo, error) {
	out, err := util.RunCmd("/usr/sbin/lsof", "-iTCP", "-sTCP:LISTEN", "-nP")
	if err != nil {
		return nil, fmt.Errorf("failed to list ports: %w", err)
	}
	return parseDarwinOutput(out), nil
}

// parseDarwinOutput parses lsof -iTCP -sTCP:LISTEN -nP output into PortInfo slices.
func parseDarwinOutput(out string) []PortInfo {
	var ports []PortInfo
	seen := make(map[string]bool)

	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 9 || fields[0] == "COMMAND" {
			continue
		}
		process := fields[0]
		pid := fields[1]
		addrPort := fields[8]

		// Deduplicate
		key := fmt.Sprintf("%s-%s", addrPort, pid)
		if seen[key] {
			continue
		}
		seen[key] = true

		addr, port := splitAddrPort(addrPort)
		ports = append(ports, PortInfo{
			Protocol: "tcp",
			Address:  addr,
			Port:     port,
			PID:      pid,
			Process:  process,
		})
	}
	return ports
}

func listLinux() ([]PortInfo, error) {
	out, err := util.RunCmd("ss", "-tlnp")
	if err != nil {
		return nil, fmt.Errorf("failed to list ports: %w", err)
	}
	return parseLinuxOutput(out), nil
}

// parseLinuxOutput parses ss -tlnp output into PortInfo slices.
func parseLinuxOutput(out string) []PortInfo {
	var ports []PortInfo
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[0] == "State" {
			continue
		}
		local := fields[3]
		addr, port := splitAddrPort(local)

		var process, pid string
		if len(fields) >= 6 {
			// Extract process name from users:(("name",pid=123,fd=4))
			p := fields[5]
			if idx := strings.Index(p, "((\""); idx >= 0 {
				end := strings.Index(p[idx+3:], "\"")
				if end >= 0 {
					process = p[idx+3 : idx+3+end]
				}
			}
			if i := strings.Index(p, "pid="); i >= 0 {
				start := i + len("pid=")
				j := start
				for j < len(p) && p[j] >= '0' && p[j] <= '9' {
					j++
				}
				if j > start {
					pid = p[start:j]
				}
			}
		}

		ports = append(ports, PortInfo{
			Protocol: "tcp",
			Address:  addr,
			Port:     port,
			PID:      pid,
			Process:  process,
		})
	}
	return ports
}

func splitAddrPort(s string) (string, string) {
	// Handle IPv6 [::1]:8080 or *:8080 or 127.0.0.1:8080
	lastColon := strings.LastIndex(s, ":")
	if lastColon < 0 {
		return s, ""
	}
	return s[:lastColon], s[lastColon+1:]
}
