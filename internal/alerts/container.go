package alerts

import (
	"fmt"
	"strings"

	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/watch"
)

// ContainerStatus represents the state of a watched container.
type ContainerStatus struct {
	Name    string `json:"name"`
	Running bool   `json:"running"`
	State   string `json:"state"`
	// Transitional is a systemd unit or pm2 app between states: starting,
	// stopping, or waiting out a restart delay. Its supervisor is acting on
	// it, so it is not restarted. Never set for a container.
	Transitional bool `json:"-"`
	// Unread is why this target's state could not be read. It is neither
	// running nor down.
	Unread string `json:"-"`
	// Note says what is likely wrong when State alone would mislead, as a
	// pm2 that lists no apps at all.
	Note string `json:"-"`
}

// statusRunner runs systemctl and pm2, for CheckTargets and for restarting
// a systemd or pm2 target. Nil is the real runner; tests replace it.
var statusRunner watch.CommandRunner

// CheckTargets checks whether each named target of the given kind is running:
// docker containers from the container list, systemd units and pm2 apps from
// systemctl show and pm2 jlist, the commands the watch monitors poll. An
// empty kind is docker.
//
// An error means no state could be read, not that the targets are down. A
// systemd or pm2 target that alone could not be read has Unread set.
func CheckTargets(kind string, names []string) ([]ContainerStatus, error) {
	if kind == "" || kind == watch.KindDocker {
		return CheckContainers(names)
	}
	statuses, err := watch.Status(kind, names, statusRunner)
	if err != nil {
		return nil, err
	}
	results := make([]ContainerStatus, 0, len(statuses))
	for _, s := range statuses {
		cs := ContainerStatus{Name: s.Name, Running: s.Running, State: s.State, Note: s.Note}
		if s.Err != nil {
			cs.Unread = s.Err.Error()
		} else if !s.Running && !s.Down {
			cs.Transitional = true
		}
		results = append(results, cs)
	}
	return results, nil
}

// CheckContainers checks whether the specified containers are running.
// Returns a list of statuses for each watched container.
func CheckContainers(names []string) ([]ContainerStatus, error) {
	containers, err := docker.List()
	if err != nil {
		return nil, fmt.Errorf("failed to list containers: %w", err)
	}

	lookup := make(map[string]docker.Container, len(containers))
	for _, c := range containers {
		lookup[c.Name] = c
	}

	results := make([]ContainerStatus, 0, len(names))
	for _, name := range names {
		c, found := lookup[name]
		if !found {
			results = append(results, ContainerStatus{
				Name:    name,
				Running: false,
				State:   "not found",
			})
			continue
		}
		state := strings.ToLower(c.State)
		results = append(results, ContainerStatus{
			Name:    name,
			Running: state == "running",
			State:   state,
		})
	}
	return results, nil
}
