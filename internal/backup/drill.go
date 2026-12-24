package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/util"
)

// DrillOptions configures a drill run.
type DrillOptions struct {
	BackupDir string // directory containing backup archives
	Archive   string // explicit archive path (overrides BackupDir lookup)
}

// DrillResult holds the outcome of drilling a single app.
type DrillResult struct {
	App          string `json:"app"`
	Archive      string `json:"archive"`
	Size         string `json:"size"`
	FileCount    int    `json:"file_count"`
	Integrity    bool   `json:"integrity"`
	Booted       bool   `json:"booted"`
	BootSeconds  int    `json:"boot_seconds"`
	HealthStatus int    `json:"health_status"`
	HealthPort   string `json:"health_port"`
	Passed       bool   `json:"passed"`
	Error        string `json:"error,omitempty"`
	Logs         string `json:"logs,omitempty"`
	TotalSeconds int    `json:"total_seconds"`
	// Image is the image the app was started from. It is the one the backup was
	// taken from unless Warnings says otherwise.
	Image string `json:"image,omitempty"`
	// Warnings say what this drill did not test, or not as it should be.
	Warnings []string `json:"warnings,omitempty"`
	// DrilledAt is when this drill ran, RFC3339 in UTC. It is the same value
	// the record on disk carries, so an agent can answer "how long since this
	// was verified" from the result it already has.
	DrilledAt string `json:"drilled_at"`
}

// DrillReport holds the aggregated results of drilling multiple apps.
type DrillReport struct {
	Results []DrillResult `json:"results"`
	Total   int           `json:"total"`
	Passed  int           `json:"passed"`
	Failed  int           `json:"failed"`
	// NotDrilled are the services in the archive that no drill was run for.
	NotDrilled []NotDrilled `json:"not_drilled,omitempty"`
}

// NotDrilled is a service that --all passed over.
type NotDrilled struct {
	Service string `json:"service"`
	Reason  string `json:"reason"`
}

// CheckDrillable is the refusal RunDrill answers with for an app it does not
// know how to test, for a caller that has to know before it starts one.
func CheckDrillable(appName string) error {
	if _, ok := HealthChecks[appName]; !ok {
		return fmt.Errorf("no health check defined for %q. A drill takes the name of a service in its Compose file, and homebutler knows how to check these: %s",
			appName, strings.Join(slices.Sorted(maps.Keys(HealthChecks)), ", "))
	}
	return nil
}

// RunDrill executes a backup drill for a single app.
// Returns (nil, error) if the drill cannot start at all.
// Returns (*DrillResult, nil) once the drill runs — check result.Passed.
func RunDrill(appName string, opts DrillOptions) (*DrillResult, error) {
	release, err := lockFolder(drillFolder(opts), "a drill")
	if err != nil {
		return nil, err
	}
	defer release()
	j := startDrills(drillFolder(opts))
	defer j.end()
	result, err := runDrill(j, appName, opts)
	if j.interrupted() {
		return nil, errDrillInterrupted
	}
	return result, err
}

// errDrillInterrupted is ErrInterrupted for a drill, which says nothing about the
// archive then and leaves no record.
var errDrillInterrupted = fmt.Errorf("the drill was %w, and what it had started was removed", ErrInterrupted)

// drillFolder is the folder a drill locks: the backup folder, or the
// archive's own when one was named without it.
func drillFolder(opts DrillOptions) string {
	if opts.BackupDir != "" {
		return opts.BackupDir
	}
	if opts.Archive != "" {
		return filepath.Dir(opts.Archive)
	}
	return ""
}

// runDrill is RunDrill without the lock, for RunDrillAll, which holds it for
// the whole run.
func runDrill(j *job, appName string, opts DrillOptions) (result *DrillResult, err error) {
	start := time.Now()

	if err := CheckDrillable(appName); err != nil {
		return nil, err
	}
	hc := HealthChecks[appName]

	archivePath, err := locateBackup(opts)
	if err != nil {
		return nil, err
	}

	result = &DrillResult{
		App:     appName,
		Archive: archivePath,
	}
	notInArchive := false

	defer func() {
		result.TotalSeconds = int(time.Since(start).Seconds())
		if r := recover(); r != nil {
			result.Passed = false
			result.Error = fmt.Sprintf("panic: %v", r)
		}
		result.DrilledAt = start.UTC().Format(time.RFC3339)

		// Recorded whatever the verdict, and after the recover above, so a
		// drill that panicked still counts as having been attempted. A failed
		// drill is the one worth remembering: it is the archive you would have
		// restored from.
		if dir := opts.BackupDir; dir != "" && !notInArchive && !j.interrupted() {
			rec := DrillRecord{
				App:     result.App,
				Archive: result.Archive,
				Passed:  result.Passed,
				At:      result.DrilledAt,
			}
			if err := SaveDrillRecord(dir, rec, DefaultDrillKeep); err != nil {
				fmt.Fprintf(os.Stderr, "warning: record drill: %v\n", err)
			}
		}
	}()

	if info, statErr := os.Stat(archivePath); statErr == nil {
		result.Size = FormatSize(info.Size())
	}

	// Stage 1 & 2: Verify archive integrity
	fileCount, err := verifyArchive(archivePath)
	if err != nil {
		result.Error = fmt.Sprintf("integrity check failed: %v", err)
		return result, nil
	}
	result.FileCount = fileCount
	result.Integrity = true

	// Extract and read manifest
	tmpDir, remove, err := j.temp("archive")
	if err != nil {
		result.Error = fmt.Sprintf("failed to create temp dir: %v", err)
		return result, nil
	}
	defer remove()

	manifest, extractedDir, err := extractAndReadManifest(archivePath, tmpDir)
	if err != nil {
		result.Error = err.Error()
		return result, nil
	}

	// The hint on a failed drill passes App to backup --service, which
	// knows the compose service name, found or not.
	svc := findServiceInManifest(manifest, appName)
	if svc == nil {
		result.App = composeService(appName)
		result.Error = fmt.Sprintf("service %q not found in backup", appName)
		// Answered, and not recorded. A record says how this app's backup
		// fared; there was no backup of it to fare, and a failure written for
		// an app that is not in the stack any more would stand until fifty
		// newer records pushed it out, since nothing drills that app again.
		notInArchive = true
		return result, nil
	}
	result.App = svc.Name

	// Stage 3: Isolate — temp network + random port
	iso, err := createIsolation(j, appName)
	if err != nil {
		result.Error = fmt.Sprintf("isolation failed: %v", err)
		return result, nil
	}
	defer func() { result.Warnings = append(result.Warnings, append(iso.warnings, iso.cleanup()...)...) }()

	result.HealthPort = iso.hostPort

	run := *svc
	var note string
	run.Image, result.Image, note, err = drillImage(j.ctx, svc)
	if note != "" {
		result.Warnings = append(result.Warnings, note)
	}
	if err != nil {
		result.Error = err.Error()
		return result, nil
	}

	// Stage 4: Boot — run container with backup data
	bootStart := time.Now()
	if err := bootContainer(&run, hc, iso, extractedDir); err != nil {
		result.Error = fmt.Sprintf("boot failed: %v", err)
		if errors.Is(err, errDamaged) {
			result.Error = err.Error()
			return result, nil
		}
		result.Logs = containerLogs(iso.container)
		return result, nil
	}

	if _, err := unlessInterrupted(j, func() (int, error) { return 0, waitForContainer(iso.container, hc.BootTimeout) }); err != nil {
		result.Error = fmt.Sprintf("container did not start: %v", err)
		result.Logs = containerLogs(iso.container)
		return result, nil
	}
	result.Booted = true
	result.BootSeconds = int(time.Since(bootStart).Seconds())

	// Stage 5: Prove — HTTP health check
	statusCode, err := unlessInterrupted(j, func() (int, error) {
		return proveHealth(hc, iso.hostPort, func() bool { return containerExited(iso.container) })
	})
	result.HealthStatus = statusCode
	if err != nil {
		result.Error = err.Error()
		result.Logs = containerLogs(iso.container)
		return result, nil
	}

	result.Passed = true
	return result, nil
}

// RunDrillAll executes a backup drill for every app found in the backup
// that has a defined health check.
func RunDrillAll(opts DrillOptions) (*DrillReport, error) {
	release, err := lockFolder(drillFolder(opts), "a drill")
	if err != nil {
		return nil, err
	}
	defer release()
	j := startDrills(drillFolder(opts))
	defer j.end()

	archivePath, err := locateBackup(opts)
	if err != nil {
		return nil, err
	}

	tmpDir, remove, err := j.temp("manifest")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp dir: %w", err)
	}
	defer remove()

	manifest, _, err := extractAndReadManifest(archivePath, tmpDir)
	if err != nil {
		return nil, err
	}

	var apps []string
	var not []NotDrilled
	for _, svc := range manifest.Services {
		if _, ok := HealthChecks[svc.Name]; !ok {
			not = append(not, NotDrilled{Service: svc.Name, Reason: "there is no health check for it"})
		} else if slices.Contains(apps, svc.Name) {
			not = append(not, NotDrilled{Service: svc.Name, Reason: "the archive has another service of this name, and that one was drilled"})
		} else {
			apps = append(apps, svc.Name)
		}
	}
	sort.Strings(apps)

	if len(apps) == 0 {
		var names []string
		for _, n := range not {
			names = append(names, n.Service)
		}
		return nil, fmt.Errorf("no drillable apps found in backup: there is no health check for %s", strings.Join(names, ", "))
	}

	report := &DrillReport{Total: len(apps), NotDrilled: not}

	for _, app := range apps {
		// BackupDir is carried so each app leaves the record a single-app
		// drill leaves. Without it a drill of every app recorded nothing, and
		// doctor, whose own advice is `backup drill --all`, went on saying no
		// backup had ever been drilled after the advice was taken.
		appOpts := DrillOptions{BackupDir: opts.BackupDir, Archive: archivePath}
		result, runErr := runDrill(j, app, appOpts)
		if j.interrupted() {
			return nil, errDrillInterrupted
		}
		if runErr != nil {
			// Fatal error — couldn't even start the drill
			report.Results = append(report.Results, DrillResult{
				App:   app,
				Error: runErr.Error(),
			})
			report.Failed++
			continue
		}
		report.Results = append(report.Results, *result)
		if result.Passed {
			report.Passed++
		} else {
			report.Failed++
		}
	}

	return report, nil
}

// --- Pipeline helpers ---

func locateBackup(opts DrillOptions) (string, error) {
	if opts.Archive != "" {
		if _, err := os.Stat(opts.Archive); err != nil {
			return "", fmt.Errorf("archive not found: %s", opts.Archive)
		}
		return opts.Archive, nil
	}
	return findLatestBackup(opts.BackupDir)
}

func findLatestBackup(backupDir string) (string, error) {
	if backupDir == "" {
		return "", fmt.Errorf("no backup directory configured")
	}

	entries, err := os.ReadDir(backupDir)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("backup directory does not exist: %s\n\n  💡 Run: homebutler backup", backupDir)
		}
		return "", fmt.Errorf("failed to read backup dir: %w", err)
	}

	var archives []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), archiveSuffix) {
			archives = append(archives, e.Name())
		}
	}

	if len(archives) == 0 {
		return "", fmt.Errorf("no backup archives found in %s\n\n  💡 Run: homebutler backup", backupDir)
	}

	// Timestamped names (backup_2026-04-04_1630.tar.gz) sort lexically
	sort.Strings(archives)
	for i := len(archives) - 1; i >= 0; i-- {
		latest := filepath.Join(backupDir, archives[i])
		if archiveStateOf(latest) != archiveCut {
			return latest, nil
		}
		fmt.Fprintf(os.Stderr, "warning: skipping %s: it was cut short and cannot be restored\n", latest)
	}
	// None of them is whole. The newest is the one whose failure to read says
	// so best.
	return filepath.Join(backupDir, archives[len(archives)-1]), nil
}

func verifyArchive(archivePath string) (int, error) {
	out, err := runCmd("tar", "tzf", archivePath)
	if err != nil {
		return 0, fmt.Errorf("tar integrity check failed: %w", err)
	}
	count := 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line != "" {
			count++
		}
	}
	return count, nil
}

func extractAndReadManifest(archivePath, tmpDir string) (*Manifest, string, error) {
	if err := extractTarGz(archivePath, tmpDir); err != nil {
		return nil, "", fmt.Errorf("failed to extract archive: %w", err)
	}

	extractedDir, err := findExtractedDir(tmpDir)
	if err != nil {
		return nil, "", err
	}

	data, err := os.ReadFile(filepath.Join(extractedDir, "manifest.json"))
	if err != nil {
		return nil, "", fmt.Errorf("manifest.json not found in archive: %w", err)
	}

	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, "", fmt.Errorf("failed to parse manifest: %w", err)
	}

	return &manifest, extractedDir, nil
}

func findServiceInManifest(m *Manifest, appName string) *ServiceInfo {
	for i, svc := range m.Services {
		if svc.Name == appName {
			return &m.Services[i]
		}
	}
	if service := composeService(appName); service != appName {
		return findServiceInManifest(m, service)
	}
	return nil
}

// composeService is the compose service an app is backed up under: its own
// name, except pi-hole's, which is pihole.
func composeService(appName string) string {
	if appName == "pi-hole" {
		return "pihole"
	}
	return appName
}

// --- Isolation ---

type drillIsolation struct {
	*job
	// warnings are what bootContainer has to say about a drill that goes on.
	warnings []string

	network   string
	container string
	hostPort  string
	mountDir  string
	// removeMountDir removes mountDir.
	removeMountDir func() error
}

func createIsolation(j *job, appName string) (*drillIsolation, error) {
	suffix := randomSuffix()
	networkName := "drill-net-" + suffix
	containerName := "drill-" + appName + "-" + suffix

	if _, err := dockerCmdContext(j.ctx, append(append([]string{"network", "create"}, j.labels()...), networkName)...); err != nil {
		return nil, fmt.Errorf("failed to create drill network: %w", err)
	}

	port, err := findFreePort()
	if err != nil {
		dockerCmd("network", "rm", networkName)
		return nil, fmt.Errorf("failed to find free port: %w", err)
	}

	mountDir, remove, err := j.temp("mounts")
	if err != nil {
		dockerCmd("network", "rm", networkName)
		return nil, fmt.Errorf("failed to create mount dir: %w", err)
	}

	return &drillIsolation{
		job:       j,
		network:   networkName,
		container: containerName,
		hostPort:  fmt.Sprintf("%d", port),
		mountDir:  mountDir,

		removeMountDir: remove,
	}, nil
}

// cleanup removes everything the drill made, and says what it could not.
func (iso *drillIsolation) cleanup() (left []string) {
	if err := removeContainer(iso.container); err != nil {
		left = append(left, fmt.Sprintf("the drill's container %s could not be removed: %v", iso.container, err))
	}
	dockerCmd("network", "rm", iso.network)
	if err := iso.removeMountDir(); err != nil {
		left = append(left, err.Error())
	}
	return left
}

// --- Boot ---

func bootContainer(svc *ServiceInfo, hc HealthCheck, iso *drillIsolation, extractedDir string) error {
	volDir := filepath.Join(extractedDir, "volumes")

	var volumeArgs []string
	for _, m := range svc.Mounts {
		// A socket or a device is not in the archive because it is not data. A
		// folder in its place would be a second thing for the app to trip on.
		if m.LeftOut != "" {
			continue
		}
		archivePath := mountArchivePath(m, volDir)
		mountPoint := filepath.Join(iso.mountDir, payloadStem(archivePath))
		if m.Type == typeFile {
			if err := unpackFile(context.Background(), archivePath, mountPoint, nil, nil, nil); err != nil {
				return fmt.Errorf("failed to extract file %s: %w", m.Name, err)
			}
			volumeArgs = append(volumeArgs, "-v", mountPoint+":"+m.Destination)
			continue
		}
		if err := os.MkdirAll(mountPoint, 0o755); err != nil {
			return fmt.Errorf("failed to create mount point: %w", err)
		}

		if _, err := os.Stat(archivePath); err == nil {
			var noPipes []string
			if _, err := extractTree(context.Background(), archivePath, mountPoint, extractOptions{
				noPipe: func(rel string) { noPipes = append(noPipes, rel) },
			}); err != nil {
				return fmt.Errorf("failed to extract volume %s: %w", m.Name, err)
			}
			if len(noPipes) > 0 {
				iso.warn("%s: the temporary folder cannot hold a named pipe, so the drill ran without %s", mountTarget(m), strings.Join(noPipes, ", "))
			}
		}

		volumeArgs = append(volumeArgs, "-v", mountPoint+":"+m.Destination)
	}

	iso.warnLive(svc.Mounts)
	if err := iso.checkDatabases(); err != nil {
		return err
	}

	args := append([]string{"run", "-d"}, iso.labels()...)
	args = append(args,
		"--name", iso.container,
		"--network", iso.network,
		"-p", "127.0.0.1:"+iso.hostPort+":"+hc.ContainerPort,
	)
	for _, c := range hc.CapAdd {
		args = append(args, "--cap-add", c)
	}
	settings, err := drillSettings(svc, hc, iso.mountDir, extractedDir)
	if err != nil {
		return err
	}
	args = append(args, settings...)
	args = append(args, volumeArgs...)
	args = append(args, svc.Image)

	if _, err := dockerCmdContext(iso.ctx, args...); err != nil {
		return fmt.Errorf("docker run failed: %w", err)
	}
	return nil
}

// warnLive names what the backup did not copy from one moment. A pass says little
// about a database in that.
func (iso *drillIsolation) warnLive(mounts []Mount) {
	var names []string
	for _, m := range mounts {
		if m.Live && m.LeftOut == "" && !m.Excluded {
			names = append(names, mountTarget(m))
		}
	}
	if len(names) > 0 {
		iso.warn("%s: copied while it could be written to, so a file in there that changed meanwhile may be damaged in this archive. A drill finds that in an SQLite database, and not in others", strings.Join(names, ", "))
	}
}

func waitForContainer(containerName string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		out, err := dockerCmd("inspect", "--format", "{{.State.Running}}", containerName)
		if err == nil && strings.TrimSpace(out) == "true" {
			return nil
		}

		if containerExited(containerName) {
			return fmt.Errorf("container exited prematurely")
		}

		time.Sleep(1 * time.Second)
	}
	return fmt.Errorf("container did not start within %s", timeout)
}

func containerExited(containerName string) bool {
	out, err := dockerCmd("inspect", "--format", "{{.State.Status}}", containerName)
	return err == nil && strings.TrimSpace(out) == "exited"
}

// --- Prove ---

// proveHealth asks until the app answers as it should, hc.HealthTimeout is
// over, or exited says that nothing is left to answer.
func proveHealth(hc HealthCheck, hostPort string, exited func() bool) (int, error) {
	deadline := time.Now().Add(hc.HealthTimeout)
	var lastErr, lastAnswer error
	var lastStatus int

	for time.Now().Before(deadline) {
		status, err := hc.Ask(hostPort)
		if err == nil {
			return status, nil
		}
		lastErr = err
		if status > 0 {
			lastStatus, lastAnswer = status, err
		} else if exited() {
			return lastStatus, fmt.Errorf("the container exited before the app answered")
		}
		time.Sleep(2 * time.Second)
	}

	if lastStatus > 0 {
		return lastStatus, lastAnswer
	}
	return 0, fmt.Errorf("health check timed out: %v", lastErr)
}

func containerLogs(containerName string) string {
	out, err := dockerCmd("logs", "--tail", "20", containerName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// --- Shared helpers ---

func findFreePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func randomSuffix() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano()&0xffffffff)
	}
	return hex.EncodeToString(b)
}

// --- Formatting ---

// String returns human-readable output for a single drill result.
func (r *DrillResult) String() string {
	var b strings.Builder

	fmt.Fprintf(&b, "🔍 Backup Drill — %s\n\n", r.App)
	fmt.Fprintf(&b, "  📦 Backup: %s\n", r.Archive)
	fmt.Fprintf(&b, "  📏 Size: %s\n", r.Size)
	if r.Image != "" {
		fmt.Fprintf(&b, "  🐳 Image: %s\n", util.OneLine(r.Image))
	}

	if r.Integrity {
		fmt.Fprintf(&b, "  🔐 Integrity: ✅ tar valid (%s files)\n", formatCount(r.FileCount))
	} else {
		b.WriteString("  🔐 Integrity: ❌ tar invalid\n")
	}

	b.WriteString("\n")

	if r.Booted {
		fmt.Fprintf(&b, "  🚀 Boot: ✅ container started in %ds\n", r.BootSeconds)
	} else if strings.HasPrefix(r.Error, errDamaged.Error()) {
		b.WriteString("  🚀 Boot: not tried\n")
	} else if r.Integrity {
		b.WriteString("  🚀 Boot: ❌ container failed to start\n")
	}

	if r.HealthStatus > 0 {
		if r.Passed {
			fmt.Fprintf(&b, "  🌐 Health: ✅ HTTP %d on port %s\n", r.HealthStatus, r.HealthPort)
		} else {
			fmt.Fprintf(&b, "  🌐 Health: ❌ HTTP %d on port %s\n", r.HealthStatus, r.HealthPort)
		}
	} else if r.Booted {
		b.WriteString("  🌐 Health: ❌ no response\n")
	}

	if r.Logs != "" {
		lines := strings.SplitN(r.Logs, "\n", 2)
		fmt.Fprintf(&b, "  📋 Logs: %q\n", strings.TrimSpace(lines[0]))
	}

	fmt.Fprintf(&b, "  ⏱️  Total: %ds\n\n", r.TotalSeconds)
	for _, w := range r.Warnings {
		fmt.Fprintf(&b, "  ⚠️  %s\n\n", util.OneLine(w))
	}

	if r.Passed {
		b.WriteString("  ✅ DRILL PASSED\n")
	} else {
		b.WriteString("  ❌ DRILL FAILED\n")
		if r.Error != "" {
			fmt.Fprintf(&b, "  %s\n", util.Lines(r.Error))
			fmt.Fprintf(&b, "  💡 %s\n", drillHint(r.App, r.Error))
		}
	}

	return b.String()
}

// String returns human-readable output for a drill report.
func (r *DrillReport) String() string {
	var b strings.Builder

	b.WriteString("🔍 Backup Drill — all apps\n\n")

	maxLen := 0
	for _, res := range r.Results {
		if len(res.App) > maxLen {
			maxLen = len(res.App)
		}
	}

	for _, res := range r.Results {
		if res.Passed {
			fmt.Fprintf(&b, "  %-*s  ✅ PASSED  (%ds)\n", maxLen, res.App, res.TotalSeconds)
		} else {
			hint := ""
			if res.Error != "" {
				hint = fmt.Sprintf("  (%s)", truncate(res.Error, 40))
			}
			fmt.Fprintf(&b, "  %-*s  ❌ FAILED%s\n", maxLen, res.App, hint)
		}
	}

	fmt.Fprintf(&b, "\n  📊 Result: %d/%d passed", r.Passed, r.Total)
	if n := len(r.NotDrilled); n > 0 {
		fmt.Fprintf(&b, ", %d not drilled", n)
	}
	b.WriteString("\n")

	for _, res := range r.Results {
		if !res.Passed {
			fmt.Fprintf(&b, "  ❌ Failed: %s", res.App)
			if res.Error != "" {
				fmt.Fprintf(&b, " — %q", truncate(res.Error, 60))
			}
			b.WriteString("\n")
			fmt.Fprintf(&b, "  💡 Run: homebutler backup --service %s\n", res.App)
		}
	}
	for _, res := range r.Results {
		for _, w := range res.Warnings {
			fmt.Fprintf(&b, "  ⚠️  %s: %s\n", res.App, util.OneLine(w))
		}
	}
	if len(r.NotDrilled) > 0 {
		b.WriteString("\n  Not drilled:\n")
		for _, n := range r.NotDrilled {
			fmt.Fprintf(&b, "    %s — %s\n", util.OneLine(n.Service), util.OneLine(n.Reason))
		}
	}

	return b.String()
}

func formatCount(n int) string {
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	}
	if n < 1000000 {
		return fmt.Sprintf("%d,%03d", n/1000, n%1000)
	}
	return fmt.Sprintf("%d,%03d,%03d", n/1000000, (n/1000)%1000, n%1000)
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max-3] + "..."
}

func drillHint(app, errMsg string) string {
	lower := strings.ToLower(errMsg)
	if strings.Contains(lower, "database") || strings.Contains(lower, "db") {
		return "DB file may be corrupted. Try: homebutler backup --service " + app
	}
	return "Run: homebutler backup --service " + app
}
