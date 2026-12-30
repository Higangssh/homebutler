package doctor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/deliberate"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/inventory"
	"github.com/Higangssh/homebutler/internal/ports"
	"github.com/Higangssh/homebutler/internal/proxmox"
	"github.com/Higangssh/homebutler/internal/schema"
	"github.com/Higangssh/homebutler/internal/service"
	"github.com/Higangssh/homebutler/internal/style"
	"github.com/Higangssh/homebutler/internal/watch"
	"github.com/charmbracelet/lipgloss"
)

const (
	SeverityPass = "pass"
	SeverityWarn = "warn"
	SeverityFail = "fail"
	// SeverityInfo is something worth knowing that is not a fault and not a
	// clean bill either: a registry tag that names a different image than
	// the one running, or a container that check could not look at. It
	// never sets the overall status, so it never changes what --strict
	// exits with.
	SeverityInfo = "info"
)

// Runner says who can carry a finding's Command out.
//
// #157 is the reason this exists: doctor hands an agent a command in a field
// named command, and for two of them no MCP tool can run it — so the agent's
// only honest move was to ask the operator to open a terminal, which is the
// situation homebutler exists to remove. Naming the runner lets it branch
// without reading the prose, and lets the one case that genuinely needs a
// human say so.
const (
	// RunnerMCP: an MCP tool runs this, and Tool names it.
	RunnerMCP = "mcp"
	// RunnerCLI: homebutler can do it, and no tool exposes it.
	RunnerCLI = "cli"
	// RunnerShell: not a homebutler command at all.
	RunnerShell = "shell"
)

// commandTools maps each command doctor prints to the MCP tool that runs it.
// Keys are the fixed part of the command; anything the finding appends, such
// as a container or endpoint name, follows.
var commandTools = map[string]string{
	"homebutler backup":                    "backup_create",
	"homebutler backup drill":              "backup_drill",
	"homebutler backup list":               "backup_list",
	"homebutler config validate":           "config_validate",
	"homebutler doctor":                    "doctor",
	"homebutler docker inspect":            "docker_inspect",
	"homebutler docker logs":               "docker_logs",
	"homebutler inventory scan":            "inventory_scan",
	"homebutler proxmox status --endpoint": "proxmox_status",
	"homebutler ps --sort cpu":             "processes",
	"homebutler ps --sort mem":             "processes",
	"homebutler report":                    "report",
	"homebutler status":                    "system_status",
	"homebutler watch history":             "watch_history",
	"homebutler notify test":               "notify_test",
	"homebutler update":                    "install_update",
}

// cliOnly are homebutler commands that no tool runs, each with the reason.
// A command here is a decision; a command in neither map is an oversight, and
// TestEveryDoctorCommandIsClassified is what turns that into a failure.
var cliOnly = map[string]string{
	// The unit records the path of the binary that installed it, so installing
	// through an agent running homebutler via npx or a container writes a unit
	// pointing at a cache path that later disappears. The service then dies
	// quietly and doctor reports the same finding again, with nothing to show
	// that anything was installed (#157).
	"homebutler watch install": "installs a service whose unit would record the wrong binary path when run through anything but the installed binary",
	// Same unit, same reason, and one more: reinstalling opens a port. An
	// agent deciding on its own which address the dashboard should answer on
	// is the decision serve install exists to make a person take.
	// backup_restore takes an archive and a service, and neither the folders the
	// restore may write to nor --no-keep, so it is not the same restore. SKILL.md
	// tells an agent to leave a restore to the operator for that reason.
	"homebutler restore":       "replaces the data an app is running on, with flags that backup_restore does not take",
	"homebutler serve install": "installs a service whose unit would record the wrong binary path when run through anything but the installed binary, and chooses what address a dashboard answers on",
}

// classifyCommand reports who can run command, and the tool when one can.
// ClassifyCommand says who can run a command: an MCP tool (and which), the
// CLI only, or a shell. Exported because report suggests commands too, and a
// second opinion about which tool runs `homebutler docker logs` is how the two
// start disagreeing in front of an agent.
func ClassifyCommand(command string) (runner, tool string) {
	return classifyCommand(command)
}

func classifyCommand(command string) (runner, tool string) {
	if command == "" {
		return "", ""
	}
	// With sudo it is still homebutler that does it, and no tool does: a tool
	// runs as whoever started the server.
	if rest, ok := strings.CutPrefix(command, "sudo "); ok && strings.HasPrefix(rest, "homebutler ") {
		if runner, _ := classifyCommand(rest); runner != "" {
			return RunnerCLI, ""
		}
		return "", ""
	}
	if !strings.HasPrefix(command, "homebutler ") {
		return RunnerShell, ""
	}
	// Longest key first, so "homebutler backup list" is not answered by
	// "homebutler backup".
	best := ""
	for prefix := range commandTools {
		if commandMatches(command, prefix) && len(prefix) > len(best) {
			best = prefix
		}
	}
	if best != "" {
		return RunnerMCP, commandTools[best]
	}
	for prefix := range cliOnly {
		if commandMatches(command, prefix) {
			return RunnerCLI, ""
		}
	}
	return "", ""
}

// commandMatches reports whether command is prefix, or prefix followed by an
// argument. It is not a plain HasPrefix so that a future "homebutler reporting"
// is not answered by the entry for "homebutler report".
func commandMatches(command, prefix string) bool {
	return command == prefix || strings.HasPrefix(command, prefix+" ")
}

// Finding is one actionable doctor result.
type Finding struct {
	Severity string `json:"severity"`
	Category string `json:"category"`
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
	Action   string `json:"action,omitempty"`
	Command  string `json:"command,omitempty"`
	// Runner and Tool say how Command can be carried out. Runner is always set
	// when Command is, so a caller never has to read an empty Tool as either
	// "no tool" or "not classified" — the ambiguity #108 settled for exit
	// codes, in a different field.
	Runner string `json:"runner,omitempty"`
	Tool   string `json:"tool,omitempty"`
}

// Result is the structured output of a doctor run.
type Result struct {
	SchemaVersion schema.Version `json:"schema_version"`
	Timestamp     string         `json:"timestamp"`
	ServerName    string         `json:"server_name"`
	Status        string         `json:"status"`
	Summary       Summary        `json:"summary"`
	Findings      []Finding      `json:"findings"`
}

// Summary counts findings by severity.
type Summary struct {
	Pass int `json:"pass"`
	Warn int `json:"warn"`
	Fail int `json:"fail"`
	// Info counts findings that are neither fine nor a fault. They do not
	// count towards status.
	Info int `json:"info"`
}

// Options controls doctor behavior.
type Options struct {
	BackupMaxAge time.Duration

	// BackupMaxTotal is the size at which an unbounded backup directory is
	// worth mentioning. Zero takes the default.
	BackupMaxTotal int64

	Strict bool
	Now    time.Time

	// NoSave keeps doctor from writing anything. The one thing it writes is
	// the cache of registry answers the image update check keeps.
	NoSave bool

	// DrillRecordsFn reads the drill history. Empty takes the real one.
	DrillRecordsFn func(string) ([]backup.DrillRecord, error)

	// ArchiveAppsFn reads which apps an archive holds. Empty takes the real
	// one, which reads the archive's manifest.
	ArchiveAppsFn func(string) ([]string, error)
}

func (o Options) archiveApps(path string) ([]string, error) {
	if o.ArchiveAppsFn != nil {
		return o.ArchiveAppsFn(path)
	}
	return backup.ArchiveApps(path)
}

func (o Options) drillRecords(backupDir string) ([]backup.DrillRecord, error) {
	if o.DrillRecordsFn != nil {
		return o.DrillRecordsFn(backupDir)
	}
	return backup.ListDrillRecords(backupDir)
}

// CollectFuncs allows tests to inject data sources.
type CollectFuncs struct {
	InventoryFns  inventory.CollectFuncs
	BackupListFn  func(string) ([]backup.ListEntry, error)
	SnapshotDir   string
	ProxmoxOpenFn func(config.ProxmoxConfig) (*proxmox.Client, error)

	// WatchDir holds the watch list. Empty takes the real one.
	WatchDir string
	// InspectFn returns a container's details. Injected so the socket check
	// is testable without a docker daemon.
	InspectFn func(string) (*docker.InspectResult, error)
	// WatchServiceFn reports whether a supervisor unit for watch is installed
	// and where it is. Injected so the check is testable without a systemd or
	// launchd on the machine running the tests.
	WatchServiceFn func() (bool, string)
	// WatchRunningFn reports whether that unit runs, and whether the
	// supervisor could be asked.
	WatchRunningFn func() (running, known bool)
	// ServeServiceFn reports the installed dashboard, for the same reason.
	ServeServiceFn func() InstalledDashboard
	// CertProbeFn reads one endpoint's certificate. Injected so expiry and
	// name findings are testable without the network.
	CertProbeFn func(context.Context, CertTarget) CertProbe
	// UpdatesFn reads pending updates and reboot state. Injected so a test is
	// not answered by whatever machine runs it.
	UpdatesFn func() UpdateState
	// ImageUpdates asks registries whether a running image's tag has moved.
	// Nil skips the check rather than taking the real one, because the real
	// one opens connections to the internet: a test that builds CollectFuncs
	// by hand gets no network unless it asks for one.
	ImageUpdates *ImageUpdateSource
}

// InstalledDashboard is what a supervised `serve` says about itself, read out
// of the unit the supervisor runs rather than from a record kept beside it.
type InstalledDashboard struct {
	Installed bool
	Unit      string
	Host      string
	Port      int
	// Addressed is false for a unit that names no --host and --port. A unit
	// written by hand, or by a version that did not put them there, is one
	// this check cannot judge rather than one it should judge as loopback.
	Addressed bool
	// Running is nil when the supervisor could not be asked.
	Running *bool
}

// DefaultCollectFuncs returns real doctor data sources.
func DefaultCollectFuncs() CollectFuncs {
	return CollectFuncs{
		InventoryFns:  inventory.DefaultCollectFuncs(),
		BackupListFn:  backup.List,
		SnapshotDir:   defaultSnapshotDir(),
		ProxmoxOpenFn: openProxmoxEndpoint,
		CertProbeFn:   probeCertificate,
		UpdatesFn:     readUpdates,
		ImageUpdates:  DefaultImageUpdateSource(),
	}
}

// openProxmoxEndpoint resolves the token and builds a client the same way the
// proxmox commands do, so doctor and proxmox status never disagree about what
// a configured endpoint accepts.
func openProxmoxEndpoint(endpoint config.ProxmoxConfig) (*proxmox.Client, error) {
	token, err := endpoint.TokenValue()
	if err != nil {
		return nil, err
	}
	return proxmox.New(proxmox.Options{
		Host: endpoint.Host, Port: endpoint.APIPort(), TokenID: endpoint.TokenID, Token: token,
		Fingerprint: endpoint.Fingerprint, CAFile: endpoint.CAFile, Insecure: endpoint.Insecure, Timeout: endpoint.TimeoutDuration(),
	})
}

// Categories is every word a finding's Category can hold.
//
// A caller filtering on `category == "backup"` needs to know what else can
// arrive, and a vocabulary nobody wrote down is a set of strings that grows.
// docs/docs/changes/doctor.mdx documents these in the same shape as report's
// eight kinds, and TestCategoriesMatchTheDocs reads that table rather than a
// copy kept here.
func Categories() []string {
	return []string{
		"backup", "config", "docker", "exposure", "incomplete",
		"notifications", "overall", "proxmox", "report", "system", "watch",
	}
}

// Run performs a read-only health and readiness diagnosis.
func Run(cfg *config.Config, fns CollectFuncs, opts Options) (*Result, error) {
	if opts.BackupMaxAge == 0 {
		opts.BackupMaxAge = 7 * 24 * time.Hour
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	if fns.BackupListFn == nil {
		fns.BackupListFn = backup.List
	}
	if fns.SnapshotDir == "" {
		fns.SnapshotDir = defaultSnapshotDir()
	}
	if fns.InspectFn == nil {
		fns.InspectFn = docker.Inspect
	}
	if fns.ProxmoxOpenFn == nil {
		fns.ProxmoxOpenFn = openProxmoxEndpoint
	}
	if fns.CertProbeFn == nil {
		fns.CertProbeFn = probeCertificate
	}
	if fns.UpdatesFn == nil {
		fns.UpdatesFn = readUpdates
	}
	if fns.WatchServiceFn == nil {
		fns.WatchServiceFn = func() (bool, string) { return service.InstalledUnit(service.Watch) }
	}
	if fns.WatchRunningFn == nil {
		fns.WatchRunningFn = func() (bool, bool) { return service.RunningHere(service.Watch) }
	}

	inv, err := inventory.Collect(cfg, fns.InventoryFns)
	if err != nil {
		return nil, fmt.Errorf("collecting inventory: %w", err)
	}

	r := &Result{
		Timestamp:  opts.Now.UTC().Format(time.RFC3339),
		ServerName: inv.ServerName,
		Findings:   []Finding{},
	}

	checkCollectionWarnings(r, inv)
	checkSystem(r, cfg, inv)
	checkUpdates(r, fns.UpdatesFn())
	checkContainers(r, inv)
	checkCutOffPauses(r, inv)
	checkPublicPorts(r, cfg, inv.Ports)
	checkBackups(r, cfg, fns.BackupListFn, opts)
	inspect := inspectOnce(fns.InspectFn)
	checkDockerSocketMounts(r, inv, inspect)
	checkDataAtRisk(r, inv, inspect)
	checkImageUpdates(r, cfg, inv, fns.ImageUpdates, opts)
	checkCutOffUpdates(r, inv)
	checkProxmoxTrust(r, cfg)
	checkIncidentRetention(r, cfg, fns.WatchDir)
	checkBackupAlerts(r, cfg, fns.WatchDir, fns.WatchServiceFn, fns.WatchRunningFn)
	checkWatching(r, inv, fns.WatchDir, fns.WatchServiceFn, fns.WatchRunningFn)
	checkWatchNotifications(r, cfg, fns.WatchDir)
	checkConfigPermissions(r, cfg)
	checkApproval(r, cfg)
	checkDashboard(r, cfg, fns.ServeServiceFn)
	checkNotifications(r, cfg)
	checkUndelivered(r, cfg, opts.Now)
	checkReportBaseline(r, fns.SnapshotDir)
	unreachable := checkProxmox(r, cfg, fns.ProxmoxOpenFn)
	checkCertificates(r, probeCertificates(certTargets(cfg), fns.CertProbeFn), opts.Now, unreachable)

	// There is no all-clear finding any more: checkUpdates always reports,
	// so a run is never empty. "overall" stays in Categories, because a
	// caller may still receive it from an older server under --server.

	r.Summary = summarize(r.Findings)
	r.Status = overallStatus(r.Summary)
	return r, nil
}

func checkCollectionWarnings(r *Result, inv *inventory.Inventory) {
	for _, w := range inv.Warnings {
		// No command: running doctor again is what comes after the fix, and
		// printed as the next step it sent people in a circle.
		r.add(SeverityWarn, "incomplete", "Doctor could not check everything", w, "Fix this first, then run doctor again for a complete answer.", "")
	}
}

func checkSystem(r *Result, cfg *config.Config, inv *inventory.Inventory) {
	if inv.System == nil {
		r.add(SeverityWarn, "system", "Could not read system health", "Doctor could not inspect CPU, memory, or disks.", "Run status to see the underlying error before trusting this server.", "homebutler status")
		return
	}

	limits := config.AlertConfig{CPU: 90, Memory: 85, Disk: 90}
	if cfg != nil {
		limits = cfg.Alerts
	}
	if limits.CPU <= 0 {
		limits.CPU = 90
	}
	if limits.Memory <= 0 {
		limits.Memory = 85
	}
	if limits.Disk <= 0 {
		limits.Disk = 90
	}

	if inv.System.CPU.UsagePercent >= limits.CPU {
		r.add(SeverityWarn, "system", "CPU is unusually busy", fmt.Sprintf("CPU is %.0f%%, threshold is %.0f%%.", inv.System.CPU.UsagePercent, limits.CPU), "Check what is using CPU before restarting random services.", "homebutler ps --sort cpu")
	}
	if inv.System.Memory.Percent >= limits.Memory {
		r.add(SeverityFail, "system", "Memory is almost full", fmt.Sprintf("Memory is %.0f%%, threshold is %.0f%%.", inv.System.Memory.Percent, limits.Memory), "Find memory-heavy processes now; otherwise containers may be killed unexpectedly.", "homebutler ps --sort mem")
	}
	for _, d := range inv.System.Disks {
		if d.Percent >= limits.Disk {
			r.add(SeverityFail, "system", "Disk is almost full", fmt.Sprintf("Disk %s is %.0f%% full, threshold is %.0f%%.", d.Mount, d.Percent, limits.Disk), "Free space before apps, databases, or backups start failing.", "homebutler status")
		}
	}
}

func checkContainers(r *Result, inv *inventory.Inventory) {
	var stopped []string
	for _, c := range inv.Containers {
		if c.State != "running" && (c.State != "paused" || !inv.HeldStill[c.Name]) {
			stopped = append(stopped, c.Name)
		}
	}
	if len(stopped) == 0 {
		return
	}
	sort.Strings(stopped)
	command := "homebutler docker logs " + stopped[0]
	r.add(SeverityWarn, "docker", fmt.Sprintf("%d container(s) are stopped", len(stopped)), strings.Join(stopped, ", "), "Check the logs before restarting; some stopped containers may be intentional.", command)
}

// checkPublicPorts warns about what listens on every interface and is not in
// doctor.accepted_ports.
//
// An accepted port is still named, with what answers on it: the entry accepts a
// number, and which program is behind it can change later. report compares and does
// not read this list, but it cannot always say so: run as root it sees docker-proxy
// behind every published port, before and after, and has only the container lines.
func checkPublicPorts(r *Result, cfg *config.Config, pp []ports.PortInfo) {
	var settings config.DoctorConfig
	if cfg != nil {
		settings = cfg.Doctor
	}
	accepted, unread := settings.Accepted()

	var exposed, meant []string
	first := ""
	for port, listeners := range ports.Public(pp) {
		label := strings.TrimSpace(port + " " + answeredBy(listeners))
		if accepted[port] {
			meant = append(meant, label)
			continue
		}
		exposed = append(exposed, label)
		if first == "" || port < first {
			first = port
		}
	}
	sort.Strings(exposed)
	sort.Strings(meant)

	var detail []string
	if len(exposed) > 0 {
		detail = append(detail, strings.Join(exposed, ", ")+".")
	}
	if len(meant) > 0 {
		detail = append(detail, "Accepted in doctor.accepted_ports: "+strings.Join(meant, ", ")+".")
	}
	for _, err := range unread {
		detail = append(detail, "Not read in doctor.accepted_ports, so nothing is accepted by it: "+err.Error()+".")
	}

	if len(exposed) == 0 {
		if len(meant) > 0 {
			r.add(SeverityPass, "exposure", fmt.Sprintf("%d port(s) listen on all interfaces, all accepted", len(meant)), strings.Join(detail, " "), "", "")
		}
		return
	}
	// The whole value, because a key named without its form gets written in
	// another one, and a second accepted_ports: beside the first is a file that
	// does not load.
	var list []string
	for _, entry := range settings.AcceptedPorts {
		if port, err := config.AcceptedPort(entry); err == nil && !slices.Contains(list, port) {
			list = append(list, port)
		}
	}
	value := "[" + strings.Join(append(list, first), ", ") + "]"
	accept := fmt.Sprintf("write accepted_ports: %s under doctor: in %s", value, cfg.File())
	if len(settings.AcceptedPorts) > 0 {
		accept = fmt.Sprintf("change accepted_ports under doctor: in %s to %s", cfg.File(), value)
	}

	title := fmt.Sprintf("%d port(s) are listening on all interfaces", len(exposed))
	if len(meant) > 0 {
		title += fmt.Sprintf(", besides %d accepted", len(meant))
	}
	r.add(SeverityWarn, "exposure", title, strings.Join(detail, " "),
		"Make sure each one is intentional and protected by firewall, reverse proxy, or login where needed. "+
			fmt.Sprintf("If %s is meant to be open, %s, and doctor no longer warns about it.", first, accept),
		"homebutler inventory scan")
}

// answeredBy names everything behind one port. The process is named beside the
// container: for a published port it is Docker's own, but the container is
// matched by port number, and a program of its own could be there.
func answeredBy(listeners []ports.PortInfo) string {
	var names []string
	for _, p := range listeners {
		name := p.Process
		if p.Container != "" {
			name = p.Container
			if p.Process != "" {
				name += " through " + p.Process
			}
		}
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return strings.Join(names, " and ")
}

func checkBackups(r *Result, cfg *config.Config, listFn func(string) ([]backup.ListEntry, error), opts Options) {
	backupDir := ""
	if cfg != nil {
		backupDir = cfg.ResolveBackupDir()
	}
	if backupDir == "" {
		backupDir = defaultBackupDir()
	}

	checkCutOffRestores(r, backupDir)

	entries, err := listFn(backupDir)
	if err != nil {
		r.add(SeverityWarn, "backup", "Could not check backups", err.Error(), "Fix backup directory access, then run doctor again.", "homebutler backup list")
		return
	}
	if len(entries) == 0 {
		r.add(SeverityWarn, "backup", "No backups found", fmt.Sprintf("No .tar.gz backups found in %s.", backupDir), "Create your first backup, then verify at least one important app with a drill.", "homebutler backup")
		return
	}

	// Not a warning: backups are made here, and a message is something to ask
	// for.
	if after, err := cfg.BackupAlertAfter(); after == 0 && cfg != nil && len(cfg.Notify.EnabledChannels()) > 0 {
		detail := fmt.Sprintf("There are backups in %s and a notification channel, and watch does not look at the backups.", backupDir)
		action := fmt.Sprintf("Add alert_after: 26h under backup: in %s for a nightly backup, then restart watch.", cfg.File())
		if err != nil {
			detail = err.Error() + "."
			action = fmt.Sprintf("Change it to a number and a unit, like 26h or 8d, in %s, then restart watch.", cfg.File())
		}
		r.add(SeverityInfo, "backup", "A backup that fails or stops gets no message from homebutler", detail, action, "")
	}

	newest, latest, cut := backup.Newest(entries, time.Time{})
	if len(cut) > 0 {
		r.add(SeverityWarn, "backup", "Some backups were cut short",
			fmt.Sprintf("%d archive(s) in %s are incomplete and cannot be restored: %s.", len(cut), backupDir, strings.Join(cut, ", ")),
			"Delete them. A backup that is interrupted no longer leaves one.", "homebutler backup list")
	}
	if len(cut) == len(entries) {
		r.add(SeverityWarn, "backup", "No backup can be restored", fmt.Sprintf("Every archive in %s was cut short.", backupDir), "Run a fresh backup, then drill it.", "homebutler backup")
		return
	}

	if latest.IsZero() {
		r.add(SeverityWarn, "backup", "Could not read backup timestamps", "Backups exist, but none had a valid created_at timestamp.", "Run backup list to inspect the files, then create a fresh backup if needed.", "homebutler backup list")
		return
	}
	age := opts.Now.Sub(latest)
	if age > opts.BackupMaxAge {
		r.add(SeverityWarn, "backup", "Latest backup is older than expected", fmt.Sprintf("Latest backup is %s old; expected within %s.", roundDuration(age), roundDuration(opts.BackupMaxAge)), "Run a fresh backup. If this app matters, follow up with a backup drill.", "homebutler backup")
	}

	checkDrills(r, backupDir, latest, newestArchiveApps(newest, opts), opts)
	checkBackupSize(r, cfg, backupDir, len(entries), opts)
}

// checkBackupAlerts reports backup.alert_after on a machine where nothing reads
// it. With targets on the watch list checkWatching says that no watch runs.
func checkBackupAlerts(r *Result, cfg *config.Config, dir string, installedFn func() (bool, string), runningFn func() (running, known bool)) {
	if after, _ := cfg.BackupAlertAfter(); after == 0 {
		return
	}
	if dir == "" {
		dir, _ = watch.WatchDir()
	}
	if targets, _ := watch.LoadTargets(dir); len(targets) > 0 {
		return
	}
	installed, unit := installedFn()
	if unit == "" {
		return // no systemd or launchd to install it with, or to ask
	}
	command := "homebutler watch install"
	if installed {
		if running, known := runningFn(); running || !known {
			return
		}
		command = "homebutler watch install --force" // refused without it
	}
	r.add(SeverityWarn, "backup", "Backup alerts are on, and no watch service runs to send them",
		"A watch run any other way, such as by hand or in a container, is not seen here.",
		"Install the watch service, which also starts it.", command)
}

// checkCutOffRestores says which containers a restore that was killed left
// stopped. Nothing starts them by itself: an alert rule leaves them alone,
// because their data may be half replaced, and running the restore again is
// what puts both right.
func checkCutOffRestores(r *Result, backupDir string) {
	for _, c := range backup.CutOffRestores(backupDir) {
		when := ""
		if at, err := time.Parse(time.RFC3339, c.At); err == nil {
			when = " on " + at.Local().Format("2006-01-02 15:04")
		}
		r.add(SeverityFail, "backup", "A restore was cut off before it finished",
			fmt.Sprintf("The restore of %s that began%s was killed. It had stopped %s, which it did not start again, and the data they use may be half replaced.", c.Archive, when, strings.Join(c.Containers, ", ")),
			fmt.Sprintf("Run the same restore again: it finishes the job and starts them. If you have put this right yourself, delete %s.", c.Note),
			c.Command)
	}
}

// cutOffAt is what an update that ended at a state leaves the app in. The words
// are internal/update's.
var cutOffAt = map[string]string{
	"prepared":     "It was pulling the new image and had not touched the app.",
	"stopping":     "It was stopping the app, which may be down. Its data was not changed.",
	"snapshotting": "It had stopped the app to copy its data, and did not start it again. The data was not changed.",
	"switching":    "It was starting the new version, which may have changed the data. The copy from before is kept.",
	"checking":     "It had started the new version and not yet seen whether that works. The copy of the data from before is kept.",
	"reverting":    "Going back from it had been asked for, and nothing was put back yet. The app may be down until that is seen to.",
	"rolling_back": "The old version was being put back. The app may be down until that is finished.",
}

// checkCutOffUpdates says which apps an update left half way. Nothing goes on
// with one by itself, and install, uninstall, backup and restore stay off the app
// until it is finished or undone.
func checkCutOffUpdates(r *Result, inv *inventory.Inventory) {
	for _, app := range install.InstalledApps() {
		n, cut := install.UnfinishedUpdate(app)
		failed := n.State == "rollback_failed"
		if !cut && (!failed || mayRun(inv, app)) || install.AppBusy(app) != nil {
			continue // over, or still at it
		}
		when := ""
		if !n.At.IsZero() {
			when = " on " + n.At.Local().Format("2006-01-02 15:04")
		}
		command := "homebutler update " + app
		if failed {
			r.add(SeverityFail, "docker", fmt.Sprintf("An update of %s failed and was not undone", app),
				fmt.Sprintf("It ended%s, and the old version could not be brought back to where it works.", when),
				"Run the update again: it goes on with putting the old version back, and says what is in the way.", command)
			continue
		}
		what, known := cutOffAt[n.State]
		if !known { // which an update cannot go on from either
			r.add(SeverityFail, "docker", fmt.Sprintf("How the last update of %s went cannot be told", app),
				install.UpdateNotePath(app)+" cannot be read.",
				"See that the app and its data are as they should be, then move that file away. Until then install, uninstall, backup, restore and update leave the app alone.", "")
			continue
		}
		r.add(SeverityFail, "docker", fmt.Sprintf("An update of %s was cut off before it finished", app),
			fmt.Sprintf("It stopped%s. %s", when, what),
			"Run the update again: it finishes or undoes the one that was cut off, or says what you have to decide, and begins no new one. Until then install, uninstall, backup and restore leave the app alone.", command)
	}
}

// mayRun reports whether an app homebutler installed has its container running,
// or docker did not say.
func mayRun(inv *inventory.Inventory, app string) bool {
	if inv.CollectorFailed(inventory.CollectorDocker) {
		return true
	}
	for _, c := range inv.Containers {
		if c.Name == install.Registry[app].ContainerName() && c.State == "running" {
			return true
		}
	}
	return false
}

// checkCutOffPauses says which containers a backup that was killed left paused.
// Most are resumed on the spot, and the rest by the next backup or by watch, so
// this is for a machine where neither has run since.
func checkCutOffPauses(r *Result, inv *inventory.Inventory) {
	paused := map[string]bool{}
	for _, c := range inv.Containers {
		paused[c.Name] = c.State == "paused"
	}
	var names []string
	for _, p := range deliberate.Pauses() {
		if !p.Going && paused[p.Container] {
			names = append(names, p.Container)
		}
	}
	if len(names) == 0 {
		return
	}
	sort.Strings(names)
	r.add(SeverityFail, "backup", "A backup that was cut off left containers paused",
		fmt.Sprintf("%s stood still while its data was copied, and the backup was killed before it could resume it. A paused app does not answer.", strings.Join(names, ", ")),
		"Resume them. The next backup does so too, and so does watch while it runs.",
		"docker unpause "+strings.Join(names, " "))
}

// checkDrills asks the one backup question the rest of this file cannot: has
// any of this ever been restored. Three of the findings above end by telling
// the operator to run a drill, and until now nothing looked at whether the
// advice was taken — a backup nobody has ever drilled looked exactly like one
// that passed an hour ago.
//
// Both findings are warnings. Never having drilled is the state every install
// starts in, and `--strict` in a cron job should not go red on day one for it.
//
// inArchive is the apps the newest archive holds. Only their records are
// judged: an app taken out of the stack is never drilled again, and its last
// failure would otherwise stand until fifty newer records pushed it out. Nil
// means the archive could not be read, and every app's records count.
func checkDrills(r *Result, backupDir string, latestArchive time.Time, inArchive map[string]bool, opts Options) {
	records, err := opts.drillRecords(backupDir)
	if err != nil {
		r.add(SeverityWarn, "backup", "Could not check drill history", err.Error(),
			"Fix access to the backup directory, then run doctor again.", "homebutler backup list")
		return
	}

	if len(records) == 0 {
		r.add(SeverityWarn, "backup", "No backup has ever been drilled",
			"Backups exist and none has been restored to see whether it comes back.",
			"Drill one app to find out whether the archive is worth having.", "homebutler backup drill --all")
		return
	}

	// Each app's own latest record, not the newest record overall: a drill of
	// every app records one per app, and the newest is only whichever went
	// last. Judged by that one, a run where gitea failed and uptime-kuma
	// passed after it read as a pass.
	perApp := backup.LatestPerApp(records, opts.Now)
	if len(perApp) == 0 {
		r.add(SeverityWarn, "backup", "Could not read the drill history",
			"Drill records exist, but none had a valid timestamp.",
			"Run a drill to write a fresh record.", "homebutler backup drill --all")
		return
	}
	if inArchive != nil {
		kept := perApp[:0:0]
		for _, rec := range perApp {
			if inArchive[rec.App] {
				kept = append(kept, rec)
			}
		}
		if len(kept) == 0 {
			r.add(SeverityWarn, "backup", "The newest backup has never been drilled",
				"No app in the newest archive has a drill on record.",
				"Drill again so the verdict is about the archive you actually have.", "homebutler backup drill --all")
			return
		}
		perApp = kept
	}
	drilledAt, _ := backup.ParseDrillTime(perApp[0])

	// The sharper of the two: what passed is not what you would restore.
	if drilledAt.Before(latestArchive) {
		r.add(SeverityWarn, "backup", "The newest backup has never been drilled",
			fmt.Sprintf("The last drill was %s before the newest archive was taken, so what passed is not what you would restore from.",
				roundDuration(latestArchive.Sub(drilledAt))),
			"Drill again so the verdict is about the archive you actually have.", "homebutler backup drill --all")
	}

	// Said even when the drill is older than the newest archive: an app that
	// did not come back is still the thing to look at, and an all-clear is
	// the one answer this must never give by omission.
	var failed []string
	for _, rec := range perApp {
		if rec.Passed {
			continue
		}
		at, _ := backup.ParseDrillTime(rec)
		// A record a few minutes ahead of this clock is allowed for clock
		// disagreement; it is "0s ago", never a negative age.
		ago := max(opts.Now.Sub(at), 0)
		failed = append(failed, fmt.Sprintf("%s failed its drill %s ago", rec.App, roundDuration(ago)))
	}
	if len(failed) > 0 {
		r.add(SeverityWarn, "backup", "The last drill did not come back",
			strings.Join(failed, "; ")+".",
			"Take a fresh backup of that app and drill it again.", "homebutler backup")
	}
}

// checkBackupSize warns when the backup directory has no bound and has grown.
//
// Retention defaults to keeping everything, because a pruned backup can be the
// last copy of data that no longer exists. That default is only defensible if
// something says when the directory has outgrown what the operator expected,
// and nothing did: doctor checked that a backup was recent, which says nothing
// about a directory that has been growing since the day it was created.
//
// Nothing is reported while retention is configured, or while the directory is
// small. doctor's findings are things to look at, and a bounded directory is
// not one.
func checkBackupSize(r *Result, cfg *config.Config, backupDir string, count int, opts Options) {
	if cfg != nil && !cfg.ResolveBackupRetention().IsZero() {
		return
	}
	_, total, err := backup.DirUsage(backupDir)
	if err != nil {
		return
	}
	warnAt := opts.BackupMaxTotal
	if warnAt <= 0 {
		warnAt = defaultBackupWarnBytes
	}
	if total < warnAt {
		return
	}
	r.add(SeverityWarn, "backup", "Backups have no retention limit and the directory is large",
		fmt.Sprintf("%d archive(s) in %s, %s in total, and nothing will ever remove one.", count, backupDir, formatBytes(total)),
		"Set backup.retention.max_bytes or max_archives. homebutler keeps every backup by default, because one of them may be the last copy of something.",
		"homebutler backup list")
}

// defaultBackupWarnBytes is where an unbounded backup directory stops being
// something nobody needs to think about.
const defaultBackupWarnBytes = 20 << 30 // 20GB

func formatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit && exp < 3; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGT"[exp])
}

// dockerSocket is the path that turns a container into a host-root shell.
const dockerSocket = "/var/run/docker.sock"

// checkDockerSocketMounts reports a running container that can create
// containers on the host as root.
//
// homebutler installs one of these itself — the README says `install portainer`
// mounts the socket — and then never mentions it again. This costs one
// `docker inspect` per running container, which is why it stops at the first
// collector failure rather than retrying per container.
func checkDockerSocketMounts(r *Result, inv *inventory.Inventory, inspectFn func(string) (*docker.InspectResult, error)) {
	if inv == nil || inspectFn == nil {
		return
	}
	for _, c := range inv.Containers {
		if c.State != "running" {
			continue
		}
		details, err := inspectFn(c.Name)
		if err != nil {
			return
		}
		for _, m := range details.Mounts {
			if m.Source != dockerSocket {
				continue
			}
			r.add(SeverityWarn, "docker",
				fmt.Sprintf("%s mounts the Docker socket", c.Name),
				"A container with "+dockerSocket+" mounted can create containers on the host as root, "+
					"so it holds host root however unprivileged it looks. Some images need it; most do not.",
				"Confirm this container is one that needs it, and remove the mount if it is not.",
				"homebutler docker inspect "+c.Name)
			break
		}
	}
}

// inspectOnce keeps what fn answered, for the checks that ask about the same
// containers.
func inspectOnce(fn func(string) (*docker.InspectResult, error)) func(string) (*docker.InspectResult, error) {
	type answer struct {
		details *docker.InspectResult
		err     error
	}
	known := map[string]answer{}
	return func(name string) (*docker.InspectResult, error) {
		a, ok := known[name]
		if !ok {
			a.details, a.err = fn(name)
			known[name] = a
		}
		return a.details, a.err
	}
}

// checkDataAtRisk reports containers whose data an update by hand would leave
// behind. A stopped one counts: it is often the old one, kept until somebody
// tidies up. It is one finding however many there are. A container that is gone
// by now is passed over, so that it hides nothing about the others.
func checkDataAtRisk(r *Result, inv *inventory.Inventory, inspectFn func(string) (*docker.InspectResult, error)) {
	if inv == nil || inspectFn == nil {
		return
	}
	var found []string
	for _, c := range inv.Containers {
		details, err := inspectFn(c.Name)
		if err != nil {
			continue
		}
		if len(details.DataAtRisk) == 0 {
			continue
		}
		first := details.DataAtRisk[0]
		where := "is in the container itself"
		if first.Where == docker.InUnnamedVolume {
			where = "is in an unnamed volume"
		}
		more := ""
		if n := len(details.DataAtRisk) - 1; n > 0 {
			more = fmt.Sprintf(", and %d more", n)
		}
		found = append(found, fmt.Sprintf("%s: %s %s%s", c.Name, first.Path, where, more))
	}
	if len(found) == 0 {
		return
	}
	sort.Strings(found)
	name, _, _ := strings.Cut(found[0], ":")
	r.add(SeverityWarn, "docker",
		fmt.Sprintf("%d container(s) keep data outside a named volume or folder", len(found)),
		strings.Join(found, "; "),
		"Before you remove, recreate or update one by hand, copy that data into a folder or a named volume and mount it there.",
		"homebutler docker inspect "+name)
}

// checkProxmoxTrust reports an endpoint left on insecure: true.
//
// #62 settled that insecure should be "last and loud". It is last — the trust
// order is fingerprint, then CA file, then insecure — and it was loud nowhere:
// no runtime warning, no config validate finding, and until now no doctor
// check. A debugging session that was never undone is exactly what a periodic
// check is for.
func checkProxmoxTrust(r *Result, cfg *config.Config) {
	if cfg == nil {
		return
	}
	for _, p := range cfg.Proxmox {
		if !p.Insecure {
			continue
		}
		r.add(SeverityWarn, "proxmox",
			fmt.Sprintf("Proxmox endpoint %q accepts any certificate", p.Name),
			"insecure: true disables certificate verification entirely, so anything on the network path "+
				"can read the API token and answer for the endpoint.",
			"Pin the certificate with fingerprint, or trust its issuer with ca_file, and remove insecure.",
			"homebutler proxmox status --endpoint "+p.Name)
	}
}

// checkCertificates reports a certificate that has stopped, or is about to
// stop, being one a client accepts.
//
// An expired certificate takes everything behind the proxy down at once, and
// renewal fails without a sound: a rotated DNS token, port 80 closed, a
// container that stopped. Nothing is reported when nothing is listed and no
// Proxmox endpoint is configured — a list nobody wrote is not a pass.
//
// unreachable names the Proxmox endpoints checkProxmox already failed, so an
// endpoint that does not answer is one finding, not two.
func checkCertificates(r *Result, probes []CertProbe, now time.Time, unreachable map[string]bool) {
	var fine []string
	for _, p := range probes {
		label := p.Target.Label
		if p.Target.Invalid != nil {
			r.add(SeverityWarn, "exposure",
				fmt.Sprintf("Certificate endpoint %q cannot be checked", label),
				p.Target.Invalid.Error()+".",
				"Write it as host:port in certificates.", "homebutler config validate")
			continue
		}
		command := opensslCommand(p.Target)
		if p.Err != nil {
			if p.Target.Proxmox != "" && unreachable[p.Target.Proxmox] {
				continue
			}
			r.add(SeverityWarn, "exposure",
				"Could not read the certificate for "+label,
				dialDetail(p.Target),
				"Check that it is up and answers TLS on this port. When it expires cannot be told until it does.",
				command)
			continue
		}

		// A pinned endpoint is one homebutler trusts by fingerprint or not at
		// all, so its own client goes on working past the end date. Saying
		// every client refuses it would be wrong; other clients do.
		severity, refused := SeverityFail, "Every client that checks certificates refuses this endpoint."
		if p.Target.Pinned {
			severity, refused = SeverityWarn, "Its fingerprint is pinned or it is not verified at all, so homebutler keeps working here, but a browser or any other client that checks certificates refuses it."
		}
		issued := ""
		if p.Issuer != "" {
			issued = ", issued by " + p.Issuer
		}
		whose := func(who string) string {
			if who == "" {
				return "It"
			}
			return "Its " + who
		}

		left := p.NotAfter.Sub(now)
		problem := false
		switch {
		case p.NotBefore.After(now):
			problem = true
			r.add(severity, "exposure",
				fmt.Sprintf("Certificate for %s is not valid until %s", label, p.NotBefore.UTC().Format("2006-01-02")),
				whose(p.Starting)+" starts on "+p.NotBefore.UTC().Format("2006-01-02 15:04 MST")+issued+". "+refused+" A start date in the future usually means this machine's clock or the issuer's is wrong.",
				"Check the clock here and on the machine that issued it.",
				command)
		case left <= 0:
			problem = true
			r.add(severity, "exposure",
				fmt.Sprintf("Certificate for %s expired %s ago", label, certDays(-left)),
				whose(p.Expiring)+" expired on "+p.NotAfter.UTC().Format("2006-01-02")+issued+". "+refused,
				"Renew it, then find out why automatic renewal stopped: a DNS token, port 80, or a renewal container that is not running.",
				command)
		case left < certExpiryWarning:
			problem = true
			r.add(SeverityWarn, "exposure",
				fmt.Sprintf("Certificate for %s expires in %s", label, certDays(left)),
				whose(p.Expiring)+" expires on "+p.NotAfter.UTC().Format("2006-01-02")+issued+". ACME clients renew at around 30 days left, so one this close has usually missed a renewal already.",
				"Check the renewal log now, while the certificate still works.",
				command)
		}
		if p.NameErr != nil {
			problem = true
			detail := fmt.Sprintf("It covers %s, so a client connecting to %s refuses it.", strings.Join(p.Names, ", "), p.Target.Host)
			if len(p.Names) == 0 {
				detail = fmt.Sprintf("It has no subject alternative names, only the common name %q, and modern clients ignore the common name, so a client connecting to %s refuses it.", p.Subject, p.Target.Host)
			}
			r.add(SeverityFail, "exposure",
				fmt.Sprintf("Certificate for %s does not name %s", label, p.Target.Host),
				detail,
				"Serve a certificate that includes this name, or check that the proxy is answering with the one meant for it.",
				command)
		}
		if !problem {
			fine = append(fine, fmt.Sprintf("%s (%s left)", label, certDays(left)))
		}
	}
	if len(fine) > 0 {
		r.add(SeverityPass, "exposure",
			fmt.Sprintf("%d certificate(s) valid for at least %s", len(fine), certDays(certExpiryWarning)),
			strings.Join(fine, ", "), "", "")
	}
}

// certDays rounds down to whole days, because "expires in 13d 23h" reads as
// a precision nobody acts on.
func certDays(d time.Duration) string {
	days := int(d.Hours() / 24)
	switch {
	case days < 1:
		return "less than a day"
	case days == 1:
		return "1 day"
	}
	return fmt.Sprintf("%d days", days)
}

// checkUpdates reports what the package manager already knows: a reboot the
// last update asked for, and updates waiting to be installed.
//
// It reads only what needs neither root nor the network, so it never runs
// apt update, and it says when the list it counted from is old. `status`
// reports seven weeks of uptime as good news; this is the other half.
func checkUpdates(r *Result, s UpdateState) {
	// A pass, not a warn: nothing on such a machine could clear a warning, so
	// `doctor --strict` in a Mac cron job or the container image would exit 1
	// forever. The finding still says plainly that nothing was read.
	if s.NotRun != "" {
		reads := "doctor reads /var/run/reboot-required, needs-restarting and the apt or dnf package cache"
		if s.InContainer {
			r.add(SeverityPass, "system",
				"Pending updates are not read in the container image",
				reads+", and the ones in here belong to the image, not to the host. Check the host with --server.",
				"", "")
			return
		}
		r.add(SeverityPass, "system",
			"Pending updates are not read on "+s.NotRun,
			reads+", and "+s.NotRun+" has none of them.",
			"", "")
		return
	}

	if s.RebootRequired {
		detail := "The last update installed something that only takes effect after a reboot, so what is running is not what was patched."
		if !s.RebootSince.IsZero() {
			// The date the machine itself would show, not the UTC one.
			detail = "Pending since " + s.RebootSince.Format("2006-01-02") + ". " + detail
		}
		if len(s.RebootPackages) > 0 {
			detail += " Asked for by " + strings.Join(s.RebootPackages, ", ") + "."
		}
		r.add(SeverityWarn, "system", "A reboot is pending", detail,
			"Reboot when it suits you. Until then the updates that asked for it are installed and not running.",
			s.RebootCommand)
	}

	// Everything said about how far to trust the count goes in its detail.
	// A stale list or held packages are worth knowing and are not faults a
	// warning should turn --strict red for.
	var notes []string
	switch {
	case s.CacheAge > staleCacheAge:
		notes = append(notes, "Counted from the package list as it was refreshed "+listAge(s.CacheAge)+
			" ago, so it may be missing everything released since; doctor does not refresh it, because that needs root and the network.")
	case s.CacheAge > 0:
		notes = append(notes, "Counted from the package list as it was refreshed "+listAge(s.CacheAge)+" ago.")
	default:
		notes = append(notes, "When the package list was last refreshed is unknown.")
	}
	if len(s.Held) > 0 {
		notes = append(notes, fmt.Sprintf("%d more held back and not counted (held, phased, or needing a removal): %s.", len(s.Held), strings.Join(s.Held, ", ")))
	}
	if !s.RebootKnown {
		notes = append(notes, "needs-restarting is not installed, so whether a reboot is pending was not checked.")
	}
	asOf := strings.Join(notes, " ")

	switch {
	case s.NotCounted != "":
		detail := "Not counted: " + s.NotCounted + "."
		if !s.RebootKnown {
			detail += " needs-restarting is not installed, so whether a reboot is pending was not checked."
		}
		r.add(SeverityPass, "system", "Pending updates were not counted", detail, "", "")
	case s.UpgradableErr != nil:
		r.add(SeverityWarn, "system", "Could not count pending updates",
			upperFirst(s.UpgradableErr.Error())+". "+asOf,
			"Run the package manager's own listing to see why.", s.UpgradableCommand)
	case s.Security > 0:
		r.add(SeverityWarn, "system",
			fmt.Sprintf("%d security update(s) pending", s.Security),
			fmt.Sprintf("%d of %d upgradable package(s) come from a security repository. %s", s.Security, s.Upgradable, asOf),
			"Install them, or check that unattended upgrades is running if it is meant to be.",
			s.UpgradableCommand)
	case s.Upgradable > 0 && s.Security < 0:
		r.add(SeverityPass, "system",
			fmt.Sprintf("%d package update(s) available", s.Upgradable),
			s.Manager+" could not say which of them are security fixes. "+asOf, "", "")
	case s.Upgradable > 0:
		r.add(SeverityPass, "system",
			fmt.Sprintf("%d package update(s) available, none from a security repository", s.Upgradable),
			asOf, "", "")
	default:
		r.add(SeverityPass, "system", "No pending package updates", asOf, "", "")
	}
}

// incidentDirNearCap is the fraction of the retention limit at which the
// directory is worth mentioning. Pruning is not a failure — it is the setting
// working — but history disappearing is worth knowing about before it is the
// history someone wanted.
const incidentDirNearCap = 0.8

func checkIncidentRetention(r *Result, cfg *config.Config, dir string) {
	if cfg == nil {
		return
	}
	keep := cfg.Watch.Retention.MaxIncidents
	if keep <= 0 {
		return // unlimited by explicit request
	}
	if dir == "" {
		d, err := watch.WatchDir()
		if err != nil {
			return
		}
		dir = d
	}
	refs, err := watch.ListIncidentRefs(dir)
	if err != nil || len(refs) < int(float64(keep)*incidentDirNearCap) {
		return
	}
	r.add(SeverityWarn, "watch",
		fmt.Sprintf("%d of %d incidents kept", len(refs), keep),
		"The oldest incidents are discarded once the limit is reached, so history from before that point is gone.",
		"Raise the limit if you want to keep more, or leave it if the recent history is enough.",
		"homebutler watch history")
}

// checkWatching reports a watch list that nothing is installed to poll.
//
// A list with entries and no supervisor is the state that makes every other
// monitoring feature silent: no incidents recorded, no notifications sent,
// nothing to compare a report against. It is also the only place a user finds
// out that `watch install` exists.
//
// With a unit installed it asks the supervisor whether that runs. It used to
// answer about the file alone, and passed a service that had never started as
// one that watches. Asking is one read, as watch list does.
func checkWatching(r *Result, inv *inventory.Inventory, dir string, installedFn func() (bool, string), runningFn func() (running, known bool)) {
	if dir == "" {
		d, err := watch.WatchDir()
		if err != nil {
			return
		}
		dir = d
	}

	targets, err := watch.LoadTargets(dir)
	if err != nil || len(targets) == 0 {
		return
	}

	// Not a warning: a target may be named before its container is created. But
	// a typo is on the list for good and watched by nothing.
	if inv != nil && !inv.CollectorFailed(inventory.CollectorDocker) {
		missing, byID := watch.ByName(targets, inv.Containers)
		if len(missing) > 0 {
			remove := "<name>"
			if len(missing) == 1 {
				remove = missing[0].Target
			}
			names := make([]string, len(missing))
			for i, m := range missing {
				names[i] = m.String()
			}
			r.add(SeverityInfo, "watch",
				fmt.Sprintf("%d target(s) on the watch list have no container here", len(missing)),
				strings.Join(names, ", ")+". Nothing is watched for such a target until a container has the name.",
				"Check the spelling with homebutler docker list, and take a wrong one off with homebutler watch remove "+remove+".", "")
		}
		if len(byID) > 0 {
			ids := make([]string, len(byID))
			for i, u := range byID {
				ids[i] = u.String() + " is " + u.IDOf
			}
			r.add(SeverityInfo, "watch",
				fmt.Sprintf("%d target(s) on the watch list are container IDs, which watch start does not follow", len(byID)),
				strings.Join(ids, ", ")+". watch check reads an ID. watch start and the installed service follow names, and a container that is created again has a new ID.",
				fmt.Sprintf("Add the name instead: homebutler watch add --kind docker %s, then homebutler watch remove %s.", byID[0].IDOf, byID[0].Target), "")
		}
	}

	installed, where := installedFn()
	if installed {
		switch running, known := runningFn(); {
		case running:
			r.add(SeverityPass, "watch",
				fmt.Sprintf("%d target(s) watched by an installed service", len(targets)),
				"It is running. Unit: "+where, "", "")
		case known:
			r.add(SeverityWarn, "watch",
				fmt.Sprintf("%d target(s) on the watch list and the installed service is not running", len(targets)),
				"Unit: "+where+". A watch run any other way, such as by hand or under tmux, is not seen here.",
				"Install it again, which also starts it. If it stops again, its log says why.",
				"homebutler watch install --force")
		default:
			r.add(SeverityInfo, "watch",
				fmt.Sprintf("%d target(s) on the watch list, and it is not known whether the installed service runs", len(targets)),
				"Unit: "+where+". The supervisor could not be asked, as happens from cron or after su or sudo.",
				"Run doctor from a normal login of this user to find out.", "")
		}
		return
	}

	r.add(SeverityWarn, "watch",
		fmt.Sprintf("%d target(s) on the watch list and no service installed to check them", len(targets)),
		"This checks only for homebutler's own user service (a systemd user unit or a launchd agent). "+
			"A watch run any other way, by hand, under tmux, as a system unit or in a container, is not seen here, and may not come back after a reboot.",
		"Install the watch service so monitoring goes on without a terminal.",
		"homebutler watch install")
}

// checkWatchNotifications reports a watch list that will tell nobody.
//
// Three gates stand between an incident and a message and two are closed by
// default: watch.notify.enabled is false, and notify_on is "flapping", under
// which a single restart is not reported. checkNotifications covers the third
// — no channel configured at all — so this stays quiet in that case rather
// than making one gap into two findings.
//
// The person this fails is the one who did the work: configured a channel,
// tested it, installed the service, and is covered except for a flag they
// were never told about.
func checkWatchNotifications(r *Result, cfg *config.Config, dir string) {
	if cfg == nil || len(cfg.Notify.EnabledChannels()) == 0 {
		return
	}
	if dir == "" {
		d, err := watch.WatchDir()
		if err != nil {
			return
		}
		dir = d
	}
	targets, err := watch.LoadTargets(dir)
	if err != nil || len(targets) == 0 {
		return
	}

	notify := cfg.Watch.Notify
	if !notify.Enabled {
		r.add(SeverityWarn, "notifications",
			"Notifications are configured and switched off for watch",
			"A channel is set up, but watch.notify.enabled is false, so an incident is written "+
				"to disk and printed to the terminal and nothing is sent anywhere.",
			"Set enabled: true under watch: notify: in "+cfg.File()+" if you want to hear about incidents away from this machine. notify test shows whether the channel works.",
			"homebutler notify test")
		return
	}

	r.add(SeverityPass, "notifications",
		"Watch notifications are on",
		notifyOnMeans(notify.NotifyOn), "", "")
}

// notifyOnMeans says what the setting will and will not send, because the
// value alone does not tell an operator which incidents reach them.
func notifyOnMeans(mode string) string {
	switch mode {
	case "all":
		return "notify_on: all — every incident is sent, including a single restart."
	case "incident":
		return "notify_on: incident — every incident is sent; repeated restarts are not sent again as flapping."
	case "off":
		return "notify_on: off — nothing is sent, despite notifications being enabled."
	default:
		return "notify_on: " + mode + " — repeated restarts are sent as flapping. A single restart is recorded but not sent."
	}
}

// checkConfigPermissions surfaces the refusal Load would make, before the
// user meets it as homebutler appearing to be broken.
func checkConfigPermissions(r *Result, cfg *config.Config) {
	if cfg == nil || cfg.Path == "" {
		return
	}
	perm, tooOpen := config.PermissionProblem(cfg.Path, cfg)
	if !tooOpen {
		return
	}
	r.add(SeverityFail, "config",
		fmt.Sprintf("Config holds plaintext secrets and is readable by others (%04o)", perm),
		cfg.Path+" can be read by any user on this machine, and homebutler will refuse to load it.",
		"Restrict it to your account.",
		"chmod 600 "+cfg.Path)
}

// checkApproval says that homebutler mcp has nobody to ask. It refuses every
// change then and tells the agent why, and the owner may not hear of it.
func checkApproval(r *Result, cfg *config.Config) {
	problems := cfg.MCPProblems()
	if len(problems) == 0 {
		return
	}
	said := make([]string, 0, len(problems))
	for _, p := range problems {
		said = append(said, p.Field+": "+p.Message)
	}
	r.add(SeverityWarn, "config",
		"There is nobody to ask for approval, so homebutler mcp refuses every change",
		strings.Join(said, " "),
		"Correct that, then restart the client that runs homebutler mcp. Without an mcp key nobody is asked.",
		"homebutler config validate")
}

// checkDashboard answers the question `serve install` cannot.
//
// Installing refuses to bind past loopback with no token configured, and that
// is a decision made once. The config file outlives it: remove web.token
// afterwards — by editing it, or by restoring an older copy — and a dashboard
// installed on 0.0.0.0 with authentication goes on running without it. Nothing
// fails. The service is not restarted, the write routes stop being registered
// rather than start refusing, and from outside it is indistinguishable from a
// dashboard that was always read-only.
//
// Whether the service is up is the supervisor's word, as in checkWatching. It
// does not open a socket to the dashboard: doctor is the command people run
// when something is already wrong.
func checkDashboard(r *Result, cfg *config.Config, serveFn func() InstalledDashboard) {
	if serveFn == nil {
		serveFn = defaultInstalledDashboard
	}
	dashboard := serveFn()
	if !dashboard.Installed {
		return
	}

	// A unit that states no address is one this cannot judge. Guessing
	// loopback would be the reassuring guess, and reassuring is the wrong
	// direction to guess in.
	if !dashboard.Addressed {
		r.add(SeverityWarn, "exposure",
			"An installed dashboard does not say what it binds",
			dashboard.Unit+" names no --host and --port, so homebutler cannot tell whether it is reachable from the network.",
			"Reinstall it so the unit records its address.",
			"homebutler serve install --force")
		return
	}

	address := fmt.Sprintf("%s:%d", dashboard.Host, dashboard.Port)
	token := ""
	if cfg != nil {
		token = cfg.Web.Token
	}

	if token == "" && !loopbackHost(dashboard.Host) {
		r.add(SeverityFail, "exposure",
			"The installed dashboard answers the network with no token",
			fmt.Sprintf("It binds %s and %s has no web.token, so anyone who can reach this machine gets the dashboard. serve install refuses this, which means the token was removed after it was installed.", address, configPathFor(cfg)),
			"Set web.token, or reinstall it on 127.0.0.1 — which one is right depends on whether it is meant to be reachable.",
			"homebutler serve install --host 127.0.0.1 --force")
		return
	}

	if dashboard.Running != nil && !*dashboard.Running {
		// Info, not a warning: nothing depends on a dashboard being up, and
		// stopping one on purpose leaves it installed.
		r.add(SeverityInfo, "exposure",
			"Dashboard installed on "+address+" and not running",
			"Unit: "+dashboard.Unit, "Start it when you want it, or remove it with homebutler serve uninstall.", "")
		return
	}

	detail := "Reachable only from this machine."
	if !loopbackHost(dashboard.Host) {
		detail = "Reachable from the network, and web.token is set."
	}
	if dashboard.Running == nil {
		detail += " Whether it is running could not be asked."
	}
	r.add(SeverityPass, "exposure",
		"Dashboard installed on "+address, detail, "", "")
}

// loopbackHost reports whether binding host exposes the dashboard only to the
// machine it runs on. The same four spellings cmd/serve.go refuses on.
func loopbackHost(host string) bool {
	switch host {
	case "127.0.0.1", "localhost", "::1", "[::1]":
		return true
	}
	return false
}

func configPathFor(cfg *config.Config) string {
	if cfg == nil || cfg.Path == "" {
		return "the config file"
	}
	return cfg.Path
}

// defaultInstalledDashboard reads the unit the supervisor actually runs. The
// address comes out of its arguments rather than from anything written
// alongside, so this cannot report a port nothing is bound to.
func defaultInstalledDashboard() InstalledDashboard {
	unit := service.Serve("", 0)
	installed, path := service.InstalledUnit(unit)
	if !installed {
		return InstalledDashboard{}
	}
	kind, err := service.Detect()
	if err != nil {
		return InstalledDashboard{Installed: true, Unit: path}
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return InstalledDashboard{Installed: true, Unit: path}
	}
	host, port, ok := service.Address(service.UnitArgs(kind, string(content)))
	d := InstalledDashboard{Installed: true, Unit: path, Host: host, Port: port, Addressed: ok}
	if running, known := service.RunningHere(unit); known {
		d.Running = &running
	}
	return d
}

// checkNotifications has no command for a config without a channel. It used to
// be notify test, which then can only fail.
func checkNotifications(r *Result, cfg *config.Config) {
	const title, alone = "No notification channel configured", "If something crashes, homebutler can only report it locally."
	if cfg != nil && len(cfg.Notify.EnabledChannels()) > 0 {
		return
	}
	if cfg != nil && !cfg.Notify.IsEmpty() {
		r.add(SeverityWarn, "notifications", title,
			"notify in "+cfg.File()+" has a channel without all its required keys, so nothing is sent through it. "+alone,
			"Add the key that config validate names.", "homebutler config validate")
		return
	}
	r.add(SeverityWarn, "notifications", title, alone,
		"Add Telegram, Slack, Discord, ntfy, Gotify or a webhook under notify: in "+cfg.File()+
			", then try it with homebutler notify test. The keys for each: https://docs.homebutler.dev/monitoring/notifications", "")
}

func checkReportBaseline(r *Result, snapshotDir string) {
	entries, err := os.ReadDir(snapshotDir)
	if err != nil {
		if os.IsNotExist(err) {
			r.add(SeverityWarn, "report", "No report baseline yet", "Doctor did not find previous report snapshots.", "Run report once so homebutler can notice what changes later.", "homebutler report")
		}
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "snapshot_") && strings.HasSuffix(e.Name(), ".json") {
			return
		}
	}
	r.add(SeverityWarn, "report", "No report baseline yet", "Snapshot directory exists, but no report snapshots were found.", "Run report once so homebutler can notice what changes later.", "homebutler report")
}

// checkProxmox diagnoses each configured Proxmox endpoint with read-only
// requests. It reports one finding per endpoint and keeps configuration, TLS,
// authentication, authorization, response, and transport failures distinguishable rather than
// collapsing them into a single "unavailable" result, per #105 and #111.
//
// It returns the endpoints none of whose collectors answered, so the
// certificate check does not report the same silent endpoint a second time.
func checkProxmox(r *Result, cfg *config.Config, openFn func(config.ProxmoxConfig) (*proxmox.Client, error)) map[string]bool {
	unreachable := map[string]bool{}
	if cfg == nil || len(cfg.Proxmox) == 0 {
		return unreachable
	}
	for _, endpoint := range cfg.Proxmox {
		command := fmt.Sprintf("homebutler proxmox status --endpoint %q", endpoint.Name)
		client, err := openFn(endpoint)
		if err != nil {
			r.add(SeverityFail, "proxmox", fmt.Sprintf("Proxmox endpoint %q could not be configured", endpoint.Name), err.Error(), proxmoxFailureAction(err), command)
			continue
		}
		if !checkProxmoxEndpoint(r, endpoint.Name, client, command) {
			unreachable[endpoint.Name] = true
		}
	}
	return unreachable
}

// checkProxmoxEndpoint calls the same DefaultView the proxmox status command
// renders, so the two never disagree about what a token can reach: an empty
// resources collector is a failed collector here exactly as it is there,
// not a doctor-only pass.
func checkProxmoxEndpoint(r *Result, name string, client *proxmox.Client, command string) (answered bool) {
	view, _ := client.DefaultView(context.Background())

	allFailed := view.CollectorFailed(proxmox.CollectorVersion) &&
		view.CollectorFailed(proxmox.CollectorCluster) &&
		view.CollectorFailed(proxmox.CollectorResources)

	switch {
	case allFailed:
		r.add(SeverityFail, "proxmox", fmt.Sprintf("Proxmox endpoint %q has no readable collectors", name), strings.Join(view.Warnings, "; "), proxmoxFailureAction(view.FirstErr), command)
	case len(view.Failed) > 0:
		r.add(SeverityWarn, "proxmox", fmt.Sprintf("Proxmox endpoint %q is only partially readable", name), strings.Join(view.Warnings, "; "), proxmoxFailureAction(view.FirstErr), command)
	default:
		r.add(SeverityPass, "proxmox", fmt.Sprintf("Proxmox endpoint %q is fully readable", name), "Version, cluster status, and resources all responded.", "", "")
	}
	return !allFailed
}

// proxmoxFailureAction turns a classified Proxmox error into what the
// operator can safely inspect or correct. It must never suggest widening a
// token to Administrator just to make a check pass (#105).
func proxmoxFailureAction(err error) string {
	switch proxmox.Classify(err) {
	case proxmox.FailureConfiguration:
		return "Check the endpoint configuration fields: host, port, timeout, token ID and token, fingerprint, and CA file."
	case proxmox.FailureTLS:
		return "Check the configured certificate trust: the fingerprint or CA file against the endpoint's actual certificate."
	case proxmox.FailureAuthentication:
		return "Check the token ID, the token value, and the token file's ownership and permissions; the token may be missing, unreadable, or revoked."
	case proxmox.FailureAuthorization:
		return "Check that the read-only PVEAuditor role is applied to both the API user and the privilege-separated token. Do not grant Administrator to make this pass."
	case proxmox.FailureResponse:
		return "Check that the configured host and port serve the Proxmox API, not a reverse-proxy error page."
	case proxmox.FailureTransport:
		return "Check network reachability to the configured host and port, and any firewall rules in between."
	default:
		return "Run homebutler proxmox status for the full error."
	}
}

func (r *Result) add(severity, category, title, detail, action, command string) {
	runner, tool := classifyCommand(command)
	r.Findings = append(r.Findings, Finding{
		Severity: severity, Category: category, Title: title, Detail: detail,
		Action: action, Command: command, Runner: runner, Tool: tool,
	})
}

func summarize(findings []Finding) Summary {
	var s Summary
	for _, f := range findings {
		switch f.Severity {
		case SeverityFail:
			s.Fail++
		case SeverityWarn:
			s.Warn++
		case SeverityPass:
			s.Pass++
		case SeverityInfo:
			s.Info++
		}
	}
	return s
}

func overallStatus(s Summary) string {
	if s.Fail > 0 {
		return SeverityFail
	}
	if s.Warn > 0 {
		return SeverityWarn
	}
	return SeverityPass
}

// newestArchiveApps is the set of apps the newest archive holds, or nil when
// it cannot be read cheaply, in which case every app's records count as they
// did before this was asked.
func newestArchiveApps(newest backup.ListEntry, opts Options) map[string]bool {
	apps, err := opts.archiveApps(newest.Path)
	if err != nil {
		return nil
	}
	set := make(map[string]bool, len(apps))
	for _, a := range apps {
		set[a] = true
	}
	return set
}

func roundDuration(d time.Duration) string {
	if d < time.Hour {
		return d.Round(time.Minute).String()
	}
	d = d.Round(time.Hour)
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	if days > 0 && hours > 0 {
		return fmt.Sprintf("%dd %dh", days, hours)
	}
	if days > 0 {
		return fmt.Sprintf("%dd", days)
	}
	return d.String()
}

func defaultBackupDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".homebutler", "backups")
	}
	return filepath.Join(home, ".homebutler", "backups")
}

func defaultSnapshotDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".homebutler", "reports", "snapshots")
	}
	return filepath.Join(home, ".homebutler", "reports", "snapshots")
}

// FormatHuman renders the doctor result as a concise CLI report.
// severityStyle maps a severity onto the shared palette. Unknown values fall
// back to the plain label style rather than picking an arbitrary colour.
func severityStyle(severity string) lipgloss.Style {
	switch severity {
	case SeverityPass:
		return style.OK
	case SeverityWarn:
		return style.Warn
	case SeverityFail:
		return style.Fail
	case SeverityInfo:
		return style.Accent
	default:
		return style.Label
	}
}

func FormatHuman(r *Result) string {
	var b strings.Builder
	statusIcon := map[string]string{SeverityPass: "✅", SeverityWarn: "⚠️", SeverityFail: "❌"}[r.Status]
	if statusIcon == "" {
		statusIcon = "•"
	}

	fmt.Fprintf(&b, "🩺 %s\n", style.Title.Render("Homebutler Doctor — "+r.ServerName))
	fmt.Fprintf(&b, "   %s\n\n", style.Dim.Render(r.Timestamp))
	fmt.Fprintf(&b, "%s %s  %s\n\n",
		statusIcon,
		severityStyle(r.Status).Bold(true).Render("Status: "+strings.ToUpper(r.Status)),
		style.Dim.Render(fmt.Sprintf("· pass %d / warn %d / fail %d / info %d", r.Summary.Pass, r.Summary.Warn, r.Summary.Fail, r.Summary.Info)),
	)

	for _, f := range r.Findings {
		icon := map[string]string{SeverityPass: "✅", SeverityWarn: "⚠️", SeverityFail: "❌", SeverityInfo: "ℹ️"}[f.Severity]
		fmt.Fprintf(&b, "%s %s %s\n",
			icon,
			style.Accent.Render("["+f.Category+"]"),
			style.Title.Render(f.Title))
		if f.Detail != "" {
			fmt.Fprintf(&b, "   %s\n", style.Dim.Render(f.Detail))
		}
		if f.Action != "" {
			fmt.Fprintf(&b, "   %s %s\n", style.Accent.Render("→"), f.Action)
		}
		if f.Command != "" {
			fmt.Fprintf(&b, "   %s\n", style.Label.Render("$ "+f.Command))
		}
		fmt.Fprintln(&b)
	}

	return b.String()
}
