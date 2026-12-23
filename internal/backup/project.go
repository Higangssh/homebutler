package backup

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// ProjectFolder is where a backup of one project goes when nobody says where: a
// folder of its own in the backup folder. Whoever looks for the newest backup of
// everything, as doctor and the drills do, and retention, which counts them,
// look at the backup folder alone.
func ProjectFolder(backupDir, project string) (string, error) {
	if !projectName.MatchString(project) {
		return "", fmt.Errorf("%q is not the name of a compose project", project)
	}
	return filepath.Join(backupDir, "projects", project), nil
}

// leaveToOthers leaves out what the project only reads and something else writes
// to: a dashboard that shows another app's files, or an exporter on its database.
// A restore would put an old copy of it over that app's live data. What nobody
// else writes to stays in, such as a configuration that is mounted read-only.
func leaveToOthers(ctx context.Context, own []container, copies map[string]*mountCopy) error {
	var read []*mountCopy
	for _, mc := range copies {
		if !slices.ContainsFunc(own, func(c container) bool {
			return slices.ContainsFunc(c.Mounts, func(m Mount) bool { return m.writable && mountKey(m) == mountKey(mc.mount) })
		}) {
			read = append(read, mc)
		}
	}
	if len(read) == 0 {
		return nil
	}
	ids, err := execDocker(ctx, nil, "ps", "--all", "--no-trunc", "--format", "{{.ID}}")
	if err != nil {
		return fmt.Errorf("find what else uses the data: %w", err)
	}
	for _, id := range strings.Fields(ids) {
		if slices.ContainsFunc(own, func(c container) bool { return c.Container == id }) {
			continue
		}
		other, err := inspectContainer(ctx, id)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "no such") {
				continue // gone since the list was made
			}
			return fmt.Errorf("find what else uses the data: %w", err)
		}
		for _, mc := range read {
			if slices.ContainsFunc(other.Mounts, func(m Mount) bool { return m.writable && holds(m, mc.mount) }) {
				mc.leftOut = fmt.Sprintf("this project only reads it, and %s writes to it", other.Name)
			}
		}
	}
	return nil
}

// holds reports whether m is the same data as in, or a folder around it.
func holds(m, in Mount) bool {
	if m.Type != in.Type {
		return false
	}
	if m.Type != "bind" {
		return m.Name == in.Name
	}
	rel, err := filepath.Rel(m.Source, in.Source)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}
