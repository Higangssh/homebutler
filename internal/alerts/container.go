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
}

// statusRunner runs systemctl and pm2 for CheckTargets. Nil is the real
// runner; tests replace it.
var statusRunner watch.CommandRunner

// CheckTargets checks whether each named target of the given kind is running:
// docker containers from the container list, systemd units and pm2 apps from
// systemctl and pm2, as the watch monitors read them. An empty kind is docker.
//
// An error means the states could not be read, not that the targets are
// down.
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
		results = append(results, ContainerStatus{Name: s.Name, Running: s.Running, State: s.State})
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
