package docker

import (
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/util"
)

// RunTimes is when a container was created, and when its latest run started
// and ended, by the docker daemon's clock. Finished is the end of the run
// before for one that is running. A time docker did not give is zero.
type RunTimes struct {
	Created, Started, Finished time.Time
}

// ContainerRunTimes answers for the containers named, keyed by the short ID
// List reports. One docker cannot answer for is left out.
func ContainerRunTimes(containerIDs []string) map[string]RunTimes {
	if len(containerIDs) == 0 {
		return nil
	}
	args := append([]string{"inspect", "--type", "container", "--format",
		"{{.Id}}|{{json .Created}}|{{json .State.StartedAt}}|{{json .State.FinishedAt}}"}, containerIDs...)
	// The error is for a container that is gone; docker still prints the rest.
	raw, _ := util.DockerCmd(args...)
	return parseRunTimes(raw)
}

func parseRunTimes(raw string) map[string]RunTimes {
	out := map[string]RunTimes{}
	for _, line := range splitLines(raw) {
		fields := strings.Split(strings.TrimSpace(line), "|")
		if len(fields) != 4 {
			continue
		}
		at := func(s string) time.Time {
			t, err := time.Parse(time.RFC3339Nano, strings.Trim(s, `"`))
			if err != nil || t.Year() <= 1 {
				return time.Time{}
			}
			return t
		}
		out[shortContainerID(fields[0])] = RunTimes{Created: at(fields[1]), Started: at(fields[2]), Finished: at(fields[3])}
	}
	return out
}
