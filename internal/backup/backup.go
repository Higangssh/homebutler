package backup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/util"
)

// Mount represents a Docker volume or bind mount.
type Mount struct {
	Type        string `json:"type"`        // "volume" or "bind"
	Name        string `json:"name"`        // volume name or host path
	Source      string `json:"source"`      // host path
	Destination string `json:"destination"` // container path

	// Excluded marks a mount the archive deliberately does not contain. The
	// mount stays in the manifest: a restore months later has to be able to
	// tell "this service had a media directory and it is not in here" from
	// "this service had no media directory", and an omitted entry says the
	// second.
	Excluded bool `json:"excluded,omitempty"`
}

// ServiceInfo holds container and mount info for a compose service.
type ServiceInfo struct {
	Name      string  `json:"name"`
	Container string  `json:"container"`
	Image     string  `json:"image"`
	Mounts    []Mount `json:"mounts"`
}

// Manifest describes a backup archive.
type Manifest struct {
	Version   string        `json:"version"`
	CreatedAt string        `json:"created_at"`
	Services  []ServiceInfo `json:"services"`

	// Excluded is what the operator asked to leave out, written into the
	// archive rather than only reported at the time. The person reading this
	// is restoring, possibly months later, and what is missing is the thing
	// they most need told.
	Excluded []string `json:"excluded,omitempty"`
}

// BackupResult is returned after a successful backup.
type BackupResult struct {
	Archive  string   `json:"archive"`
	Services []string `json:"services"`
	Volumes  int      `json:"volumes"`
	Size     string   `json:"size"`

	// Pruned is what retention removed after this backup was written, and is
	// absent when retention is not configured — which is the default.
	Pruned *PruneResult `json:"pruned,omitempty"`

	// Skipped names the bind mounts left out, as service:path. Absent when
	// nothing was excluded.
	Skipped []string `json:"skipped,omitempty"`

	// UnmatchedExcludes are paths that were asked for and matched no mount.
	// A misspelled path silently backs up the terabytes it was meant to
	// avoid, and the archive size is the only other place that shows up.
	UnmatchedExcludes []string `json:"unmatched_excludes,omitempty"`
}

// ListEntry represents a single backup in the list.
type ListEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Size      string `json:"size"`
	CreatedAt string `json:"created_at"`
}

// ComposeProject represents a docker compose project from `docker compose ls`.
type ComposeProject struct {
	Name       string `json:"Name"`
	Status     string `json:"Status"`
	ConfigFile string `json:"ConfigFiles"`
}

// archiveStampLayout names an archive down to the millisecond.
//
// It used to stop at the minute, so two backups started inside the same minute
// resolved to the same path and the second silently replaced the first, both
// reporting success. Seconds are not enough either: a small project backs up
// fast enough that consecutive runs land in the same second. watch already
// writes incidents at this resolution for the same reason.
const archiveStampLayout = "2006-01-02_150405.000"

// Run performs a backup of all (or filtered) Docker services.
//
// Retention is applied after the archive is written and only if writing it
// succeeded. Pruning before, or on the way out of a failure, would delete
// history to make room for a backup that does not exist.
func Run(backupDir, service string, retention RetentionConfig, exclude []string) (*BackupResult, error) {
	release, err := lockFolder(backupDir, "a backup")
	if err != nil {
		return nil, err
	}
	defer release()

	projects, err := listComposeProjects()
	if err != nil {
		return nil, fmt.Errorf("failed to list compose projects: %w", err)
	}

	if len(projects) == 0 {
		return nil, fmt.Errorf("no docker compose projects found")
	}

	// Create timestamped backup directory.
	stamp := time.Now().Format(archiveStampLayout)
	workDir := filepath.Join(backupDir, fmt.Sprintf("backup_%s", stamp))

	// Checked before any work, so a refusal leaves nothing behind. Overwriting
	// an existing backup is the one outcome that must not happen quietly, and
	// the stamp makes it unlikely rather than impossible.
	if _, err := os.Stat(workDir + ".tar.gz"); err == nil {
		return nil, fmt.Errorf("a backup already exists at %s; refusing to overwrite it", workDir+".tar.gz")
	}
	volDir := filepath.Join(workDir, "volumes")
	composeDir := filepath.Join(workDir, "compose")

	if err := os.MkdirAll(volDir, 0o755); err != nil {
		if util.IsPermissionError(err) {
			return nil, util.NewHintError("cannot create backup dir "+backupDir, err, backupHint(backupDir, service))
		}
		return nil, fmt.Errorf("failed to create backup dir: %w", err)
	}
	if err := os.MkdirAll(composeDir, 0o755); err != nil {
		if util.IsPermissionError(err) {
			return nil, util.NewHintError("cannot create compose dir "+composeDir, err, backupHint(backupDir, service))
		}
		return nil, fmt.Errorf("failed to create compose dir: %w", err)
	}

	var allServices []ServiceInfo

	for _, proj := range projects {
		services, err := inspectProject(proj, service)
		if err != nil {
			return nil, err
		}
		allServices = append(allServices, services...)

		// Copy compose files
		if err := copyComposeFiles(proj.ConfigFile, composeDir); err != nil {
			return nil, fmt.Errorf("backup compose files: %w", err)
		}
	}

	if len(allServices) == 0 {
		// Clean up empty dirs
		os.RemoveAll(workDir)
		if service != "" {
			return nil, fmt.Errorf("service %q not found in any compose project", service)
		}
		return nil, fmt.Errorf("no services found to back up")
	}

	// Backup volumes
	volumeCount := 0
	var skipped []string
	matched := make(map[string]bool, len(exclude))
	for i := range allServices {
		svc := &allServices[i]
		for j := range svc.Mounts {
			m := &svc.Mounts[j]
			if pattern, ok := excludedBy(*m, exclude); ok {
				// Recorded on the mount, not dropped from it: the manifest is
				// what a restore reads, and a service that had a media
				// directory needs to look different from one that never did.
				m.Excluded = true
				matched[pattern] = true
				skipped = append(skipped, svc.Name+":"+m.Source)
				continue
			}
			if err := backupMount(*m, volDir); err != nil {
				return nil, fmt.Errorf("failed to backup mount %s: %w", m.Name, err)
			}
			volumeCount++
		}
	}

	var unmatched []string
	for _, pattern := range exclude {
		if !matched[cleanExclude(pattern)] {
			unmatched = append(unmatched, pattern)
		}
	}

	// Write manifest
	manifest := Manifest{
		Version:   "1",
		CreatedAt: time.Now().Format(time.RFC3339),
		Services:  allServices,
		Excluded:  exclude,
	}
	manifestData, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("failed to marshal manifest: %w", err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "manifest.json"), manifestData, 0o644); err != nil {
		return nil, fmt.Errorf("failed to write manifest: %w", err)
	}

	// Create final tar.gz archive
	archivePath := workDir + ".tar.gz"
	_, err = runCmd("tar", "czf", archivePath, "-C", backupDir, filepath.Base(workDir))
	if err != nil {
		return nil, fmt.Errorf("failed to create archive: %w", err)
	}

	// Remove work directory, keep only the archive
	if err := os.RemoveAll(workDir); err != nil {
		fmt.Fprintf(os.Stderr, "warning: failed to clean up temp dir %s: %v\n", workDir, err)
	}

	// Get archive size
	info, err := os.Stat(archivePath)
	size := "unknown"
	if err == nil {
		size = FormatSize(info.Size())
	}

	svcNames := make([]string, len(allServices))
	for i, s := range allServices {
		svcNames[i] = s.Name
	}

	result := &BackupResult{
		Archive:           archivePath,
		Services:          svcNames,
		Volumes:           volumeCount,
		Size:              size,
		Skipped:           skipped,
		UnmatchedExcludes: unmatched,
	}

	if !retention.IsZero() {
		pruned, err := Prune(backupDir, retention)
		if err != nil {
			// The backup itself is on disk and valid. Failing the command now
			// would report a backup that succeeded as a failure, so the
			// retention problem is surfaced without discarding the result.
			return result, fmt.Errorf("backup written to %s, but retention failed: %w", archivePath, err)
		}
		result.Pruned = pruned
	}
	return result, nil
}

func backupHint(backupDir, service string) string {
	hint := "sudo homebutler backup --to " + util.ShellQuote(backupDir)
	if service != "" {
		hint += " --service " + util.ShellQuote(service)
	}
	return hint
}

// List returns all backups in the backup directory.
func List(backupDir string) ([]ListEntry, error) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []ListEntry{}, nil
		}
		return nil, fmt.Errorf("failed to read backup directory: %w", err)
	}

	var backups []ListEntry
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".tar.gz") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		backups = append(backups, ListEntry{
			Name:      e.Name(),
			Path:      filepath.Join(backupDir, e.Name()),
			Size:      FormatSize(info.Size()),
			CreatedAt: info.ModTime().Format(time.RFC3339),
		})
	}
	return backups, nil
}

// listComposeProjects discovers running compose projects.
func listComposeProjects() ([]ComposeProject, error) {
	out, err := runCmd("docker", "compose", "ls", "--format", "json")
	if err != nil {
		return nil, fmt.Errorf("docker compose ls failed: %w", err)
	}
	if out == "" {
		return nil, nil
	}

	var projects []ComposeProject
	if err := json.Unmarshal([]byte(out), &projects); err != nil {
		return nil, fmt.Errorf("failed to parse compose ls output: %w", err)
	}
	return projects, nil
}

// inspectProject discovers services and mounts for a compose project.
func inspectProject(proj ComposeProject, filterService string) ([]ServiceInfo, error) {
	// Get container IDs for this project
	out, err := runCmd("docker", "compose", "-p", proj.Name, "ps", "-q")
	if err != nil {
		return nil, fmt.Errorf("failed to list containers for project %s: %w", proj.Name, err)
	}
	if out == "" {
		return nil, nil
	}

	containerIDs := strings.Split(strings.TrimSpace(out), "\n")

	var services []ServiceInfo
	for _, cid := range containerIDs {
		cid = strings.TrimSpace(cid)
		if cid == "" {
			continue
		}

		svc, err := inspectContainer(cid)
		if err != nil {
			continue // skip containers we can't inspect
		}

		if filterService != "" && svc.Name != filterService {
			continue
		}

		services = append(services, *svc)
	}
	return services, nil
}

// dockerInspectResult is the subset of docker inspect JSON we need.
type dockerInspectResult struct {
	Name   string `json:"Name"`
	Config struct {
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	Mounts []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
	} `json:"Mounts"`
}

// inspectContainer returns service info from docker inspect.
func inspectContainer(containerID string) (*ServiceInfo, error) {
	out, err := runCmd("docker", "inspect", containerID)
	if err != nil {
		return nil, fmt.Errorf("docker inspect failed for %s: %w", containerID, err)
	}

	var results []dockerInspectResult
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		return nil, fmt.Errorf("failed to parse docker inspect: %w", err)
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("no inspect data for %s", containerID)
	}

	r := results[0]

	// Use compose service label for the name
	name := r.Config.Labels["com.docker.compose.service"]
	if name == "" {
		name = strings.TrimPrefix(r.Name, "/")
	}

	var mounts []Mount
	for _, m := range r.Mounts {
		mt := Mount{
			Type:        m.Type,
			Source:      m.Source,
			Destination: m.Destination,
		}
		if m.Type == "volume" {
			mt.Name = m.Name
		} else {
			mt.Name = m.Source
		}
		mounts = append(mounts, mt)
	}

	return &ServiceInfo{
		Name:      name,
		Container: containerID,
		Image:     r.Config.Image,
		Mounts:    mounts,
	}, nil
}

// backupMount backs up a single mount (volume or bind) to the destination directory.
func backupMount(m Mount, destDir string) error {
	// Sanitize the archive name
	safeName := sanitizeName(m.Name)
	archiveName := safeName + ".tar.gz"

	switch m.Type {
	case "volume":
		// Named volume: use docker run alpine tar pattern
		_, err := runCmd("docker", "run", "--rm",
			"-v", m.Name+":/source:ro",
			"-v", destDir+":/backup",
			"alpine",
			"tar", "czf", "/backup/"+archiveName, "-C", "/source", ".")
		if err != nil {
			return fmt.Errorf("failed to backup volume %s: %w", m.Name, err)
		}
	case "bind":
		// Bind mount: tar directly from host path
		if _, err := os.Stat(m.Source); err != nil {
			return fmt.Errorf("bind mount source %s not accessible: %w", m.Source, err)
		}
		_, err := runCmd("tar", "czf", filepath.Join(destDir, archiveName), "-C", m.Source, ".")
		if err != nil {
			return fmt.Errorf("failed to backup bind mount %s: %w", m.Source, err)
		}
	default:
		// Skip unknown mount types (tmpfs, etc.)
		return nil
	}
	return nil
}

// copyComposeFiles copies compose config files to the backup.
// Returns an error if any file that was successfully read cannot be written.
func copyComposeFiles(configFiles, destDir string) error {
	for _, f := range strings.Split(configFiles, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if err := os.WriteFile(filepath.Join(destDir, filepath.Base(f)), data, 0o600); err != nil {
			return fmt.Errorf("failed to write compose file %s: %w", filepath.Base(f), err)
		}

		// Also try to copy .env from same directory
		envFile := filepath.Join(filepath.Dir(f), ".env")
		if envData, err := os.ReadFile(envFile); err == nil {
			if err := os.WriteFile(filepath.Join(destDir, ".env"), envData, 0o600); err != nil {
				return fmt.Errorf("failed to write .env file: %w", err)
			}
		}
	}
	return nil
}

// sanitizeName replaces path separators and special chars with underscores.
func sanitizeName(name string) string {
	r := strings.NewReplacer("/", "_", "\\", "_", ":", "_", " ", "_")
	s := r.Replace(name)
	// Remove leading underscores
	s = strings.TrimLeft(s, "_")
	if s == "" {
		s = "unnamed"
	}
	return s
}

// FormatSize renders a byte count the way homebutler shows sizes.
func FormatSize(bytes int64) string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
	)
	switch {
	case bytes >= GB:
		return fmt.Sprintf("%.1f GB", float64(bytes)/float64(GB))
	case bytes >= MB:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(MB))
	case bytes >= KB:
		return fmt.Sprintf("%.1f KB", float64(bytes)/float64(KB))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

// cleanExclude normalises a path the way the mount sources are compared, so
// `/mnt/media/` and `/mnt/media` are the same exclusion.
func cleanExclude(path string) string {
	return filepath.Clean(strings.TrimSpace(path))
}

// excludedBy reports which exclusion, if any, covers a mount.
//
// Only bind mounts have a host path to match. A named volume is Docker's own
// directory and excluding it would be a different feature with a different
// argument — matching a volume's name against a path would mostly be a way to
// exclude nothing while looking like it worked.
//
// A directory under an excluded one is excluded too: somebody who says
// /mnt/media means the media, and a compose file that mounts
// /mnt/media/movies separately has not changed their mind. The comparison is
// on path boundaries, so /mnt/media-backup is not covered by /mnt/media.
func excludedBy(m Mount, exclude []string) (string, bool) {
	if m.Type != "bind" || m.Source == "" {
		return "", false
	}
	source := filepath.Clean(m.Source)
	for _, raw := range exclude {
		// Cleaning is what stops an empty --exclude from matching everything:
		// filepath.Clean("") is ".", which neither equals nor prefixes an
		// absolute mount source. Used raw it would be "", and "" + "/" is the
		// prefix of every absolute path there is.
		pattern := cleanExclude(raw)
		if source == pattern || strings.HasPrefix(source, pattern+string(filepath.Separator)) {
			return pattern, true
		}
	}
	return "", false
}
