package watch

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Higangssh/homebutler/internal/util"
)

// TargetStatus is the state of a systemd unit or pm2 app right now.
//
// A target is one of three things: Running; Down, which is stopped with
// nothing bringing it back; or neither, which is between states, starting,
// stopping, or waiting out a restart delay, with its supervisor acting on it.
type TargetStatus struct {
	Name    string
	Running bool
	// Down is systemd's failed or inactive, pm2's stopped or errored, or a
	// unit or app that neither knows.
	Down bool
	// State is what systemd or pm2 calls it, or "not found".
	State string
	// Err is why the state could not be read. Running and Down are false.
	// A target whose state nobody could read is not a target that is down.
	Err error
}

// Status reads, once, the state of each named systemd unit or pm2 app, with
// the same commands the monitors poll: systemctl show and pm2 jlist. It reads
// system units, not --user ones.
//
// Each target is judged on its own, so one that cannot be read leaves the
// others readable. The error is only for a kind Status cannot read; docker's
// status comes from the container list. A nil run uses the real runner.
func Status(kind string, names []string, run CommandRunner) ([]TargetStatus, error) {
	if run == nil {
		run = util.RunCmd
	}
	switch kind {
	case KindSystemd:
		return systemdStatus(names, run), nil
	case KindPM2:
		return pm2Status(names, run), nil
	default:
		return nil, fmt.Errorf("cannot read the status of %q targets", kind)
	}
}

// checkableName refuses names systemctl would read as an option or a
// pattern, which would report on something other than the one target named.
// It is not ValidName: unit names hold @, as in getty@tty1.
func checkableName(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return errors.New("empty name")
	case strings.HasPrefix(name, "-"):
		return errors.New("a name cannot start with -")
	case strings.ContainsAny(name, "*?["):
		return errors.New("a name cannot hold *, ? or [")
	}
	return nil
}

func systemdStatus(units []string, run CommandRunner) []TargetStatus {
	var sm SystemdMonitor
	results := make([]TargetStatus, 0, len(units))
	for _, unit := range units {
		st := TargetStatus{Name: unit}
		if err := checkableName(unit); err != nil {
			st.Err = err
			results = append(results, st)
			continue
		}
		out, err := systemdShow(run, unit)
		s := sm.parseState(out)
		switch {
		case err != nil:
			st.Err = fmt.Errorf("systemctl show: %w", err)
		case s.ActiveState == "":
			st.Err = errors.New("systemctl show reported no ActiveState")
		case s.LoadState == "not-found":
			// systemctl show answers for a unit it does not know, as
			// inactive, which would read as a unit that stopped.
			st.State, st.Down = "not found", true
		default:
			st.State = s.ActiveState
			// active and reloading are the states with the main process
			// running, as in startedRunDied.
			st.Running = s.ActiveState == "active" || s.ActiveState == "reloading"
			st.Down = s.ActiveState == "failed" || s.ActiveState == "inactive"
		}
		results = append(results, st)
	}
	return results
}

func pm2Status(apps []string, run CommandRunner) []TargetStatus {
	results := make([]TargetStatus, 0, len(apps))
	out, err := run("pm2", "jlist")
	var procs []pm2Process
	var spawned bool
	if err == nil {
		procs, spawned, err = parsePM2List(out)
	}
	if err != nil {
		err = fmt.Errorf("pm2 jlist: %w", err)
	}
	// An app in cluster mode is listed once per instance. It is running if
	// any instance is online.
	status := make(map[string]string, len(procs))
	for _, p := range procs {
		if prev, seen := status[p.Name]; !seen || prev != "online" {
			status[p.Name] = p.PM2Env.Status
		}
	}
	for _, app := range apps {
		st := TargetStatus{Name: app}
		if nameErr := checkableName(app); nameErr != nil {
			st.Err = nameErr
		} else if err != nil {
			st.Err = err
		} else if state, found := status[app]; !found && spawned {
			// The daemon that runs the apps did not answer, as for another
			// user or PM2_HOME, and jlist started a new one. An app missing
			// from a daemon started a moment ago is not an app that is gone.
			st.Err = errors.New("pm2 jlist: no pm2 daemon was running, so it started a new one that knows no apps")
		} else if !found {
			st.State, st.Down = "not found", true
		} else {
			st.State = state
			st.Running = state == "online"
			st.Down = state == "stopped" || state == "errored"
		}
		results = append(results, st)
	}
	return results
}

// parsePM2List finds the process list in pm2 jlist's output. pm2 can print
// banner lines such as "[PM2] Spawning PM2 daemon" before it, and the output
// is read with stderr mixed in.
//
// The list is a line starting with [ from which the rest of the output is one
// JSON array and nothing else. Any [ that decodes would accept an empty array
// inside a truncated list, or a [] in a banner, and read every app as not
// found, which a restart rule would act on.
//
// spawned is whether a banner before the list says pm2 had to start its
// daemon to answer.
func parsePM2List(out string) (procs []pm2Process, spawned bool, err error) {
	for start := 0; start < len(out); {
		line := strings.TrimLeft(out[start:], " \t\r")
		if strings.HasPrefix(line, "[") {
			if json.Unmarshal([]byte(line), &procs) == nil {
				return procs, spawned, nil
			}
			procs = nil
		}
		if strings.HasPrefix(line, "[PM2] Spawning PM2 daemon") {
			spawned = true
		}
		nl := strings.IndexByte(out[start:], '\n')
		if nl < 0 {
			break
		}
		start += nl + 1
	}
	return nil, false, errors.New("no process list in its output")
}
