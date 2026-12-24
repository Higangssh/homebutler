package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/util"
)

// Mount represents a Docker volume or bind mount.
type Mount struct {
	Type        string `json:"type"`        // "volume", "bind", or "file" for a bind of one file
	Name        string `json:"name"`        // volume name or host path
	Source      string `json:"source"`      // host path
	Destination string `json:"destination"` // container path

	// Excluded marks a mount the archive deliberately does not contain. The
	// mount stays in the manifest: a restore months later has to be able to
	// tell "this service had a media directory and it is not in here" from
	// "this service had no media directory", and an omitted entry says the
	// second.
	Excluded bool `json:"excluded,omitempty"`

	// LeftOut is why the archive does not contain the mount when nobody asked
	// for that: a socket, or a folder a stopped service no longer has.
	LeftOut string `json:"left_out,omitempty"`

	// Live says that containers which can write to the mount ran while it was
	// copied, or that something else wrote to it, so that a database in it may be
	// damaged.
	Live bool `json:"live,omitempty"`

	// ReadOnly is that this service could not write to it.
	ReadOnly bool `json:"read_only,omitempty"`

	// Payload is the mount's file under volumes/, when it is not the one its
	// name gives. Two mounts can come down to the same file name, and then
	// neither uses it. Read it through mountArchivePath only.
	Payload string `json:"payload,omitempty"`

	writable bool // by the container it was read from
}

// ServiceInfo holds container and mount info for a compose service.
type ServiceInfo struct {
	Name      string `json:"name"`
	Container string `json:"container"`
	Image     string `json:"image"`
	// ImageDigest is the image as its registry knows it, name@sha256:…, and
	// ImageID as Docker on this machine does. Image alone is a name, and what
	// it means changes.
	ImageDigest string  `json:"image_digest,omitempty"`
	ImageID     string  `json:"image_id,omitempty"`
	Mounts      []Mount `json:"mounts"`
	// Stopped says the container was not running when it was backed up.
	Stopped bool `json:"stopped,omitempty"`
	// Project is the Compose project it is from. Two can have a service of the
	// same name. Archives of 1.18.0 and earlier do not say it.
	Project string `json:"project,omitempty"`
	// ConfigHash is what Compose makes of the service's settings, and
	// ComposeVersion which Compose did: another one can hash them differently.
	ConfigHash     string `json:"config_hash,omitempty"`
	ComposeVersion string `json:"compose_version,omitempty"`
}

// Options is what a backup can be asked for besides where to put it.
type Options struct {
	// Service backs up only the named service when set.
	Service string
	// Project backs up only the named Compose project when set. A restore of the
	// whole archive then leaves every app alone that shares no data with it, which
	// Service does not promise: two projects can each have a service called db.
	//
	// Nothing is pruned after it. It is mostly made to take back an update, and
	// must neither push out a backup of everything nor the way back of another app.
	Project string
	// Exclude lists host paths whose bind mounts are left out.
	Exclude   []string
	Retention RetentionConfig
	// NoPause copies the data while the apps go on writing to it.
	NoPause bool
	// MaxPause is how long the containers of an app may stand still, and 0 for as
	// long as it takes. Data that takes longer is copied while they run.
	MaxPause time.Duration
	// AppData lists the data folders a restore needs no leave for; see
	// RestoreOptions.AppData.
	AppData []string
}

// Manifest describes a backup archive.
type Manifest struct {
	Version   string        `json:"version"`
	CreatedAt string        `json:"created_at"`
	Services  []ServiceInfo `json:"services"`

	// OnlyService is the service the backup was asked for, when it was: what
	// else there was is not in Services.
	OnlyService string `json:"only_service,omitempty"`

	// Excluded is what the operator asked to leave out, written into the
	// archive rather than only reported at the time. The person reading this
	// is restoring, possibly months later, and what is missing is the thing
	// they most need told.
	Excluded []string `json:"excluded,omitempty"`

	// LeftOut is everything else that is missing, and why, for the same reader.
	LeftOut []LeftOut `json:"left_out,omitempty"`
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

	// LeftOut names what the archive does not hold that nobody excluded, and
	// why. Absent when it holds everything.
	LeftOut []LeftOut `json:"left_out,omitempty"`

	// LeftoverFolders are work folders in the backup folder that look like
	// ones an interrupted backup of an earlier version left. They can be as
	// large as an archive. homebutler does not remove them, because an archive
	// unpacked by hand has the same name.
	LeftoverFolders []string `json:"leftover_folders,omitempty"`

	// Paused names the containers that stood still while their data was copied,
	// and for how long. Absent when none did.
	Paused []PausedContainer `json:"paused,omitempty"`

	// NeedsAllowBind lists the host paths in the archive that a restore writes to
	// only when they are named with --allow-bind.
	NeedsAllowBind []string `json:"needs_allow_bind,omitempty"`

	// Warnings are sentences about the data itself: the archive holds what was
	// there, and what was there may not be sound.
	Warnings []string `json:"warnings,omitempty"`
}

// ListEntry represents a single backup in the list.
type ListEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Size      string `json:"size"`
	CreatedAt string `json:"created_at"`
	// Incomplete marks an archive that was cut short and cannot be restored.
	Incomplete bool `json:"incomplete,omitempty"`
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

// Run is RunContext for a caller that does not handle signals itself, or gives
// up waiting for what it started: one that asks this process to stop ends the
// backup, and WaitIdle waits until it has.
func Run(backupDir string, opts Options) (*BackupResult, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer catchSignals(nil, cancel)()
	return RunContext(ctx, backupDir, opts)
}

// RunContext performs a backup of all (or filtered) Docker services.
//
// It either leaves a whole archive under its final name or leaves nothing: on
// every way out, ctx being cancelled included, what it had written is removed.
// What a killed run could not remove, the next one does.
//
// While containers are paused it takes the signals that ask this process to stop
// as well, so that none ends it before they go on.
//
// Retention is applied after the archive is written and only if writing it
// succeeded. Pruning before, or on the way out of a failure, would delete
// history to make room for a backup that does not exist.
//
// A result can come with an error: the archive is written, and something after
// it failed. The error says both.
func RunContext(ctx context.Context, backupDir string, opts Options) (*BackupResult, error) {
	// docker takes a relative path after -v for the name of a volume.
	backupDir, err := filepath.Abs(backupDir)
	if err != nil {
		return nil, fmt.Errorf("resolve backup folder: %w", err)
	}
	release, held, err := holdFolder(backupDir, "a backup")
	if err != nil {
		return nil, err
	}
	defer release()
	j := newJob(ctx, "backup", backupDir)
	defer j.cancel(nil)
	var oldFolders []string
	if held {
		oldFolders = sweepLeftovers(j, backupDir)
	}
	resumed := ResumeCutOff()

	result, stuck, err := writeBackup(j, backupDir, opts, held)
	if err != nil {
		if ctx.Err() != nil || errors.Is(context.Cause(j.ctx), ErrInterrupted) {
			err = errors.New("the backup was interrupted, and what it had written was removed")
		}
		if also := append(resumed, stuck...); len(also) > 0 {
			err = &followedError{cause: err, also: also}
		}
		return nil, err
	}
	result.LeftoverFolders = oldFolders
	result.Warnings = append(resumed, result.Warnings...)
	if len(stuck) > 0 {
		return result, fmt.Errorf("backup written to %s, but %s", result.Archive, strings.Join(stuck, "; "))
	}

	if !opts.Retention.IsZero() && opts.Project == "" {
		pruned, err := Prune(backupDir, opts.Retention)
		if err != nil {
			// The backup itself is on disk and valid. Failing the command now
			// would report a backup that succeeded as a failure, so the
			// retention problem is surfaced without discarding the result.
			return result, fmt.Errorf("backup written to %s, but retention failed: %w", result.Archive, err)
		}
		result.Pruned = pruned
	}
	return result, nil
}

// writeBackup makes one archive in backupDir, or nothing. stuck names containers
// that it paused and could not resume, whether it made one or not.
func writeBackup(j *job, backupDir string, opts Options, held bool) (result *BackupResult, stuck []string, err error) {
	ctx, service, exclude := j.ctx, opts.Service, opts.Exclude
	j.service = service
	projects, err := listComposeProjects(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to list compose projects: %w", err)
	}

	if len(projects) == 0 {
		return nil, nil, fmt.Errorf("no docker compose projects found")
	}
	if opts.Project != "" {
		projects = slices.DeleteFunc(projects, func(p ComposeProject) bool { return p.Name != opts.Project })
		if len(projects) == 0 {
			return nil, nil, fmt.Errorf("no docker compose project is called %q", opts.Project)
		}
	}

	// Create timestamped backup directory.
	name := "backup_" + time.Now().Format(archiveStampLayout)
	archivePath := filepath.Join(backupDir, name+archiveSuffix)
	workDir := filepath.Join(backupDir, name+workSuffix)

	// Checked before any work, so a refusal leaves nothing behind. Overwriting
	// an existing backup is the one outcome that must not happen quietly, and
	// the stamp makes it unlikely rather than impossible.
	if _, err := os.Stat(archivePath); err == nil {
		return nil, nil, fmt.Errorf("a backup already exists at %s; refusing to overwrite it", archivePath)
	}
	volDir := filepath.Join(workDir, "volumes")
	composeDir := filepath.Join(workDir, "compose")

	// The name can be guessed. A folder or a link that is there already is
	// somebody else's, and is neither written to nor removed.
	err = os.MkdirAll(backupDir, 0o755)
	if err == nil {
		err = os.Mkdir(workDir, 0o700) // the copies in it are readable by everybody
	}
	if err == nil {
		defer func() {
			if rmErr := os.RemoveAll(workDir); rmErr != nil {
				fmt.Fprintf(os.Stderr, "warning: failed to clean up temp dir %s: %v\n", workDir, rmErr)
			}
		}()
		err = os.Mkdir(volDir, 0o755)
	}
	if err != nil {
		if util.IsPermissionError(err) {
			return nil, nil, util.NewHintError("cannot create backup dir "+backupDir, err, backupHint(backupDir, service))
		}
		return nil, nil, fmt.Errorf("failed to create backup dir: %w", err)
	}
	if err := os.MkdirAll(composeDir, 0o755); err != nil {
		if util.IsPermissionError(err) {
			return nil, nil, util.NewHintError("cannot create compose dir "+composeDir, err, backupHint(backupDir, service))
		}
		return nil, nil, fmt.Errorf("failed to create compose dir: %w", err)
	}

	var containers []container
	var leftOut []LeftOut

	for _, proj := range projects {
		found, err := inspectProject(ctx, proj, service)
		if err != nil {
			return nil, nil, err
		}
		containers = append(containers, found.wanted...)

		// With --service, the compose files of the other running projects are
		// kept as they always were. A stopped one that has nothing to do with
		// the service is not added to them.
		if len(found.wanted) == 0 && !found.running {
			continue
		}
		missing, err := copyComposeFiles(proj.ConfigFile, filepath.Join(composeDir, sanitizeName(proj.Name)))
		if err != nil {
			return nil, nil, fmt.Errorf("backup compose files: %w", err)
		}
		if len(found.wanted) > 0 {
			for i := range missing {
				missing[i].Project = proj.Name
			}
			leftOut = append(leftOut, missing...)
		}
	}

	if len(containers) == 0 {
		if service != "" {
			if opts.Project != "" {
				return nil, nil, fmt.Errorf("project %q has no service %q", opts.Project, service)
			}
			return nil, nil, fmt.Errorf("service %q not found in any compose project", service)
		}
		return nil, nil, fmt.Errorf("no services found to back up")
	}
	// Whoever looks a service up by name takes the first of that name, and an
	// old stopped project can have one called the same as a running one's.
	sort.SliceStable(containers, func(i, j int) bool { return containers[i].running && !containers[j].running })

	release, err := lockApps(containers)
	if err != nil {
		return nil, nil, err
	}
	defer release()

	// Only under the lock: without it, such a restore may be running.
	var warnings []string
	if held {
		warnings = cutOffWarnings(backupDir, containers)
	}

	copies := planCopies(containers)
	if opts.Project != "" {
		if err := leaveToOthers(ctx, projects[0], containers, copies); err != nil {
			return nil, nil, err
		}
	}
	var skipped []string
	matched := make(map[string]bool, len(exclude))
	for _, c := range containers {
		for _, m := range c.Mounts {
			if pattern, ok := excludedBy(m, exclude); ok {
				// Recorded on the mount, not dropped from it: the manifest is
				// what a restore reads, and a service that had a media
				// directory needs to look different from one that never did.
				copies[mountKey(m)].mount.Excluded = true
				matched[pattern] = true
				if entry := c.Name + ":" + m.Source; !slices.Contains(skipped, entry) {
					skipped = append(skipped, entry)
				}
			}
		}
	}

	// Whatever takes time and can be done while the apps run is done by now, or
	// here: the copy is what they wait for.
	order := copyOrder(containers, copies)
	recordImages(ctx, containers)
	var paused []PausedContainer
	if err = j.beforePausing(order); err != nil {
		return nil, nil, err
	}
	if opts.NoPause {
		markLive(order)
		err = copyMounts(j, order, volDir)
	} else {
		var still *stillCopy
		still, err = j.copyStill(order, volDir, opts.MaxPause)
		paused, stuck = still.paused, still.stuck
		warnings = append(warnings, still.warnings...)
	}
	if err != nil {
		return nil, stuck, err
	}
	warnings = append(warnings, halfReplaced(copies)...)
	warnings = append(warnings, changedMeanwhile(copies)...)
	warnings = append(warnings, warnDevices(j, order, volDir)...)

	services, volumeCount, missing := describeServices(containers, copies)
	leftOut = append(leftOut, missing...)
	if len(services) == 0 {
		return nil, stuck, fmt.Errorf("nothing left to back up: %s of service %s: %s", missing[0].Target, missing[0].Service, missing[0].Reason)
	}

	var unmatched []string
	for _, pattern := range exclude {
		if !matched[cleanExclude(pattern)] {
			unmatched = append(unmatched, pattern)
		}
	}

	// Write manifest
	manifest := Manifest{
		Version:     "1",
		CreatedAt:   time.Now().Format(time.RFC3339),
		Services:    services,
		OnlyService: service,
		Excluded:    exclude,
		LeftOut:     leftOut,
	}
	manifestData, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, stuck, fmt.Errorf("failed to marshal manifest: %w", err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "manifest.json"), manifestData, 0o644); err != nil {
		return nil, stuck, fmt.Errorf("failed to write manifest: %w", err)
	}

	if err := writeArchive(ctx, workDir, name, archivePath); err != nil {
		return nil, stuck, fmt.Errorf("failed to create archive: %w", err)
	}

	// Get archive size
	size := "unknown"
	if info, statErr := os.Stat(archivePath); statErr == nil {
		size = FormatSize(info.Size())
	}

	svcNames := make([]string, len(services))
	for i, s := range services {
		svcNames[i] = s.Name
	}

	return &BackupResult{
		Archive:           archivePath,
		Services:          svcNames,
		Volumes:           volumeCount,
		Size:              size,
		Skipped:           skipped,
		UnmatchedExcludes: unmatched,
		LeftOut:           leftOut,
		Paused:            paused,
		NeedsAllowBind:    needAllowing(containers, copies, opts.AppData),
		Warnings:          warnings,
	}, stuck, nil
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
		if e.IsDir() || !strings.HasSuffix(e.Name(), archiveSuffix) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		path := filepath.Join(backupDir, e.Name())
		backups = append(backups, ListEntry{
			Name:       e.Name(),
			Path:       path,
			Size:       FormatSize(info.Size()),
			CreatedAt:  info.ModTime().Format(time.RFC3339),
			Incomplete: archiveStateOf(path) == archiveCut,
		})
	}
	return backups, nil
}

// listComposeProjects discovers compose projects, stopped ones included.
func listComposeProjects(ctx context.Context) ([]ComposeProject, error) {
	out, err := execDocker(ctx, nil, "compose", "ls", "--all", "--format", "json")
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

// projectContainers is what one project has to offer a backup.
type projectContainers struct {
	wanted []container
	// running is whether anything in the project runs, wanted or not.
	running bool
}

// inspectProject discovers services and mounts for a compose project, running
// or not.
//
// A container can go between being listed and being inspected, as it does
// while its project is being updated, and what replaces it is only in a new
// list. So the project is read again before a failure counts. Passing over the
// container is what this used to do, and the archive said nothing about it.
// The pause is for whatever is replacing it to get further along.
func inspectProject(ctx context.Context, proj ComposeProject, filterService string) (projectContainers, error) {
	var all []container
	var err error
	for try := range 3 {
		if try > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(inspectRetryPause):
			}
		}
		if all, err = readContainers(ctx, proj); err == nil {
			break
		}
	}
	if err != nil {
		return projectContainers{}, fmt.Errorf("failed to read the containers of project %s: %w", proj.Name, err)
	}

	var found projectContainers
	for _, c := range all {
		found.running = found.running || c.running
		if filterService == "" || c.Name == filterService {
			found.wanted = append(found.wanted, c)
		}
	}
	return found, nil
}

const inspectRetryPause = 500 * time.Millisecond

// readContainers inspects a project's containers, in the order of their names.
//
// What `docker compose run` makes is a copy of a service for one command, with
// that service's own mounts, and is not among them. It has to be told apart in
// the list and not by inspecting it: with --rm it is gone in a moment, and a
// project that runs one after another would fail its backup over containers
// the backup does not want. `docker compose ps` does not say which they are,
// and fails by itself when one goes while it is listing.
func readContainers(ctx context.Context, proj ComposeProject) ([]container, error) {
	out, err := execDocker(ctx, nil, "ps", "--all", "--no-trunc",
		"--filter", "label=com.docker.compose.project="+proj.Name,
		"--format", `{{.Names}}|{{.ID}}|{{.Label "com.docker.compose.oneoff"}}`)
	if err != nil {
		return nil, err
	}
	type row struct{ name, id string }
	var listed []row
	for _, line := range strings.Split(out, "\n") {
		// A container that is being removed can have no name left.
		col := strings.Split(line, "|")
		if len(col) == 3 && !strings.EqualFold(col[2], "true") {
			listed = append(listed, row{col[0], col[1]})
		}
	}
	slices.SortFunc(listed, func(a, b row) int { return strings.Compare(a.name, b.name) })
	var all []container
	for _, r := range listed {
		c, err := inspectContainer(ctx, r.id)
		if err != nil {
			return nil, err
		}
		c.project = proj.Name
		all = append(all, *c)
	}
	return all, nil
}

// dockerInspectResult is the subset of docker inspect JSON we need.
type dockerInspectResult struct {
	Name   string `json:"Name"`
	Image  string `json:"Image"` // its ID
	Config struct {
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	State struct {
		// True for a paused container and for one between two restarts, too.
		Running bool `json:"Running"`
	} `json:"State"`
	Mounts []struct {
		Type        string `json:"Type"`
		Name        string `json:"Name"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
		RW          bool   `json:"RW"`
	} `json:"Mounts"`
}

// inspectContainer returns service info from docker inspect.
func inspectContainer(ctx context.Context, containerID string) (*container, error) {
	out, err := execDocker(ctx, nil, "inspect", containerID)
	if err != nil {
		return nil, fmt.Errorf("docker inspect failed for %.12s: %w", containerID, err)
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
			writable:    m.RW,
		}
		if m.Type == "volume" {
			mt.Name = m.Name
		} else {
			mt.Name = m.Source
		}
		mounts = append(mounts, mt)
	}

	return &container{
		ServiceInfo: ServiceInfo{
			Name:      name,
			Container: containerID,
			Image:     r.Config.Image,
			ImageID:   r.Image,
			Mounts:    mounts,
			Stopped:   !r.State.Running,

			ConfigHash:     r.Config.Labels["com.docker.compose.config-hash"],
			ComposeVersion: r.Config.Labels["com.docker.compose.version"],
		},
		running: r.State.Running,
	}, nil
}

// describeServices is what the manifest and the result say about the
// containers once their mounts have been copied: the services, how many
// mounts the archive holds for them, and what is missing.
func describeServices(containers []container, copies map[string]*mountCopy) (services []ServiceInfo, volumes int, missing []LeftOut) {
	listed := make(map[string]bool)   // service
	recorded := make(map[string]bool) // mount of a service, at a path in it
	reported := make(map[string]bool) // mount of a service
	for _, c := range containers {
		id := c.project + "\x00" + c.Name
		svc := c.ServiceInfo
		svc.Mounts, svc.Project = nil, c.project
		held, excluded, lost, adds := 0, 0, 0, false
		for _, m := range c.Mounts {
			mc := copies[mountKey(m)]
			entry := mc.mount
			entry.Destination = m.Destination
			entry.LeftOut = mc.leftOut
			entry.ReadOnly = !m.writable
			svc.Mounts = append(svc.Mounts, entry)
			switch {
			case mc.mount.Excluded:
				excluded++
			case mc.lost:
				lost++
			case mc.leftOut == "":
				held++
			}

			of := id + "\x00" + mountKey(m)
			if at := of + "\x00" + m.Destination; !recorded[at] {
				recorded[at] = true
				adds = true
			}
			if mc.leftOut != "" && !reported[of] {
				reported[of] = true
				missing = append(missing, LeftOut{Project: c.project, Service: c.Name, Type: m.Type, Target: mountTarget(m), Reason: mc.leftOut})
			}
			if len(mc.ours) > 0 && !reported[of] {
				reported[of] = true
				for _, name := range mc.ours {
					missing = append(missing, LeftOut{Project: c.project, Service: c.Name, Type: m.Type, Target: path.Join(mountTarget(m), name), Reason: whyOurs(name)})
				}
			}
		}
		// A replica whose mounts are all in this service's entry already would
		// only repeat it. One with a volume of its own, as an anonymous volume
		// is, keeps its entry.
		if listed[id] && !adds {
			continue
		}
		// A stopped service that has lost everything it had is not in the
		// archive, whatever a list of services would suggest.
		if lost > 0 && held == 0 && excluded == 0 {
			continue
		}
		listed[id] = true
		services = append(services, svc)
		volumes += held
	}
	return services, volumes, missing
}

// copyComposeFiles copies a project's compose files, and the .env beside each,
// into the project's own folder in the archive. It returns the ones it could
// not read, and an error if one that was read cannot be written.
//
// Not finding a compose file is reported and not an error, for a running
// project too: Portainer and tools like it keep the files inside their own
// container, so the path Docker gives is not one on this host.
func copyComposeFiles(configFiles, destDir string) (missing []LeftOut, err error) {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return nil, err
	}
	written := make(map[string]string) // name in the archive -> where it is from
	envTried := make(map[string]bool)
	for _, f := range strings.Split(configFiles, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		data, err := readRegular(f)
		if err != nil {
			missing = append(missing, LeftOut{Type: "compose", Target: f, Reason: composeReason(err)})
			continue
		}
		if err := writeComposeFile(written, destDir, f, data); err != nil {
			return nil, fmt.Errorf("failed to write compose file %s: %w", filepath.Base(f), err)
		}

		// Also try to copy .env from same directory
		envFile := filepath.Join(filepath.Dir(f), ".env")
		if envTried[envFile] {
			continue
		}
		envTried[envFile] = true
		envData, err := readRegular(envFile)
		if err != nil {
			// Most projects have none, and that is nothing to report.
			if !errors.Is(err, fs.ErrNotExist) {
				missing = append(missing, LeftOut{Type: "compose", Target: envFile, Reason: composeReason(err)})
			}
			continue
		}
		if err := writeComposeFile(written, destDir, envFile, envData); err != nil {
			return nil, fmt.Errorf("failed to write .env file: %w", err)
		}
	}
	return missing, nil
}

// readRegular reads a file that is one. A project started from standard input
// or a pipe has that for its compose file, and opening it here would wait.
func readRegular(name string) ([]byte, error) {
	info, err := os.Stat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	return os.ReadFile(name)
}

func composeReason(err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "the file is not on this host"
	}
	return "the file could not be read: " + err.Error()
}

// writeComposeFile writes data under source's own name, numbered when a
// project has two files of that name in different folders.
func writeComposeFile(written map[string]string, destDir, source string, data []byte) error {
	name := filepath.Base(source)
	for n := 2; written[name] != "" && written[name] != source; n++ {
		name = fmt.Sprintf("%s.%d", filepath.Base(source), n)
	}
	written[name] = source
	return os.WriteFile(filepath.Join(destDir, name), data, 0o600)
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
