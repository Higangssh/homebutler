package backup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const projectsFolder = "projects"

var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// ProjectFolder is where a backup of one project goes when nobody says where: a
// folder of its own in the backup folder. Whoever looks for the newest backup of
// everything, as doctor and the drills do, and retention, which counts them,
// look at the backup folder alone.
func ProjectFolder(backupDir, project string) (string, error) {
	if !projectName.MatchString(project) {
		return "", fmt.Errorf("%q is not the name of a compose project", project)
	}
	return filepath.Join(backupDir, projectsFolder, project), nil
}

// ProjectBackups is the folder the backups of single projects are in, and how
// many are there. List does not have them.
func ProjectBackups(backupDir string) (folder string, archives int) {
	folder = filepath.Join(backupDir, projectsFolder)
	projects, _ := os.ReadDir(folder)
	for _, p := range projects {
		found, _ := List(filepath.Join(folder, p.Name()))
		archives += len(found)
	}
	return folder, archives
}

// leaveToOthers leaves out what the project only reads and something else writes
// to: a dashboard that shows another app's files, or an exporter on its database.
// A restore would put an old copy of it over that app's live data. What nobody
// else writes to stays in, such as a configuration that is mounted read-only, and
// so does what is in the project's own folder: a tool that manages the Compose
// files, or a file browser, can write to all of those.
func leaveToOthers(ctx context.Context, project ComposeProject, own []container, copies map[string]*mountCopy) error {
	var folders []string
	for f := range strings.SplitSeq(project.ConfigFile, ",") {
		if f = strings.TrimSpace(f); f != "" {
			folders = append(folders, filepath.Dir(f))
		}
	}
	var read []*mountCopy
	for _, mc := range copies {
		if _, data := mc.dataPlace(); !data {
			continue // a socket, or the host's own
		}
		if mc.mount.Type == "bind" && slices.ContainsFunc(folders, func(dir string) bool { return inFolder(mc.mount.Source, dir) }) {
			continue
		}
		if !slices.ContainsFunc(own, func(c container) bool {
			return slices.ContainsFunc(c.Mounts, func(m Mount) bool { return m.writable && mountKey(m) == mountKey(mc.mount) })
		}) {
			read = append(read, mc)
		}
	}
	if len(read) == 0 {
		return nil
	}
	listed, err := execDocker(ctx, nil, "ps", "--all", "--no-trunc", "--format", `{{.ID}}|{{.Label "com.docker.compose.project"}}`)
	if err != nil {
		return fmt.Errorf("find what else uses the data: %w", err)
	}
	for line := range strings.Lines(listed) {
		id, of, _ := strings.Cut(strings.TrimSpace(line), "|")
		if id == "" || of == project.Name {
			continue // with --service, or from docker compose run, it is the project's own
		}
		other, err := inspectContainer(ctx, id)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "no such") {
				continue // gone since the list was made
			}
			return fmt.Errorf("find what else uses the data: %w", err)
		}
		for _, mc := range read {
			if slices.ContainsFunc(other.Mounts, func(m Mount) bool { return m.writable && overlap(m, mc.mount) }) {
				who := other.Name
				if of != "" {
					who += " of project " + of
				}
				mc.leftOut = fmt.Sprintf("this project only reads it, and %s writes to it", who)
			}
		}
	}
	return nil
}

// overlap reports whether two mounts have data in common.
func overlap(a, b Mount) bool {
	if a.Type != b.Type {
		return false
	}
	if a.Type != "bind" {
		return a.Name == b.Name
	}
	return inFolder(a.Source, b.Source) || inFolder(b.Source, a.Source)
}

// inFolder reports whether path is folder or in it.
func inFolder(path, folder string) bool {
	rel, err := filepath.Rel(folder, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}
