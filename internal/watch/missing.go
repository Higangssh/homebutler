package watch

import (
	"fmt"
	"strings"

	"github.com/Higangssh/homebutler/internal/docker"
)

// Unnamed is a Docker target that is not the name of a container here, running
// or not.
type Unnamed struct {
	// Target is what watch list shows and watch remove takes.
	Target string
	// Unit is the container name it stands for, the same as Target for most.
	Unit string
	// IDOf is the container's name when Unit is the ID of one that is here.
	// watch check looks that up as docker does, and watch start does not see
	// it: docker events are matched by name.
	IDOf string
}

// String is the target as watch remove takes it, and the container it stands
// for where that is called something else.
func (u Unnamed) String() string {
	if u.Unit == u.Target {
		return u.Target
	}
	return fmt.Sprintf("%s (container %s)", u.Target, u.Unit)
}

// ByName splits the Docker targets that are not the name of a container here
// into those that match none and those that are a container's ID. All stay on
// the list: a container may be created later, and watch check reads an ID.
func ByName(targets []Target, containers []docker.Container) (missing, byID []Unnamed) {
	there := map[string]bool{}
	for _, c := range containers {
		for _, name := range strings.Split(c.Name, ",") {
			there[name] = true
		}
	}
	for _, t := range targets {
		if t.EffectiveKind() != KindDocker || there[t.EffectiveUnit()] {
			continue
		}
		u := Unnamed{Target: t.Container, Unit: t.EffectiveUnit()}
		if u.IDOf = nameOfID(u.Unit, containers); u.IDOf != "" {
			byID = append(byID, u)
			continue
		}
		missing = append(missing, u)
	}
	return missing, byID
}

// nameOfID is the name of the one container whose ID id is, or begins. Docker
// takes any beginning that fits a single container. List has the short IDs, so
// a longer one is compared as far as those go.
func nameOfID(id string, containers []docker.Container) string {
	if id == "" || len(id) > 64 || strings.Trim(id, "0123456789abcdef") != "" {
		return ""
	}
	found := ""
	for _, c := range containers {
		if c.ID == "" || !strings.HasPrefix(c.ID, id) && !strings.HasPrefix(id, c.ID) {
			continue
		}
		if found != "" {
			return ""
		}
		found, _, _ = strings.Cut(c.Name, ",")
	}
	return found
}
