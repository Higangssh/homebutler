package watch

import (
	"slices"
	"strings"

	"github.com/Higangssh/homebutler/internal/docker"
)

// Missing are the Docker targets no container here has the name of, running or
// not. They stay on the list, because a container may be created later, and
// until then the monitor has nothing to report about them. Names only: the
// monitor reads names from docker events, so a target given as an ID is not
// seen there either.
func Missing(targets []Target, containers []docker.Container) []string {
	there := map[string]bool{}
	for _, c := range containers {
		for _, name := range strings.Split(c.Name, ",") {
			there[name] = true
		}
	}
	var missing []string
	for _, t := range targets {
		if unit := t.EffectiveUnit(); t.EffectiveKind() == KindDocker && !there[unit] && !slices.Contains(missing, unit) {
			missing = append(missing, unit)
		}
	}
	return missing
}
