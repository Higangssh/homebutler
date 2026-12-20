package watch

import (
	"encoding/json"
	"fmt"

	"github.com/Higangssh/homebutler/internal/util"
)

// TargetStatus is whether a systemd unit or pm2 app is running right now.
type TargetStatus struct {
	Name    string
	Running bool
	// State is what systemd or pm2 calls it: "failed", "inactive",
	// "stopped", "errored", or "not found" for an app pm2 does not list.
	State string
}

// Status reads, once, whether each named systemd unit or pm2 app is running.
// It asks the same commands the monitors poll, systemctl show and pm2 jlist.
//
// An error means the state could not be read, because the command is missing
// or answered with something that is not a state. That is not a target that
// is down, and callers must not report it as one.
//
// Docker is not a kind here: its status comes from the container list. A nil
// run uses the real command runner.
func Status(kind string, names []string, run CommandRunner) ([]TargetStatus, error) {
	if run == nil {
		run = util.RunCmd
	}
	switch kind {
	case KindSystemd:
		return systemdStatus(names, run)
	case KindPM2:
		return pm2Status(names, run)
	default:
		return nil, fmt.Errorf("cannot read the status of %q targets", kind)
	}
}

func systemdStatus(units []string, run CommandRunner) ([]TargetStatus, error) {
	var sm SystemdMonitor
	results := make([]TargetStatus, 0, len(units))
	for _, unit := range units {
		out, err := systemdShow(run, unit)
		if err != nil {
			return nil, fmt.Errorf("systemctl show %s: %w", unit, err)
		}
		s := sm.parseState(out)
		if s.ActiveState == "" {
			return nil, fmt.Errorf("systemctl show %s reported no ActiveState", unit)
		}
		// active and reloading are the states with the main process running,
		// as in startedRunDied. activating is a unit on its way up, or
		// waiting out RestartSec after a crash, and is not running yet.
		results = append(results, TargetStatus{
			Name:    unit,
			Running: s.ActiveState == "active" || s.ActiveState == "reloading",
			State:   s.ActiveState,
		})
	}
	return results, nil
}

func pm2Status(apps []string, run CommandRunner) ([]TargetStatus, error) {
	out, err := run("pm2", "jlist")
	if err != nil {
		return nil, fmt.Errorf("pm2 jlist: %w", err)
	}
	// Not parseProcesses: it reads unparseable output as no processes, which
	// here would report every app as not found.
	var procs []pm2Process
	if err := json.Unmarshal([]byte(out), &procs); err != nil {
		return nil, fmt.Errorf("pm2 jlist: %w", err)
	}
	// An app in cluster mode is listed once per instance. It is running if
	// any instance is online.
	status := make(map[string]string, len(procs))
	for _, p := range procs {
		if prev, seen := status[p.Name]; !seen || prev != "online" {
			status[p.Name] = p.PM2Env.Status
		}
	}
	results := make([]TargetStatus, 0, len(apps))
	for _, app := range apps {
		state, found := status[app]
		if !found {
			state = "not found"
		}
		results = append(results, TargetStatus{Name: app, Running: state == "online", State: state})
	}
	return results, nil
}
