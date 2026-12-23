package mcp

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Higangssh/homebutler/internal/notify"

	"github.com/Higangssh/homebutler/internal/alerts"
	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/inventory"
	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/Higangssh/homebutler/internal/network"
	"github.com/Higangssh/homebutler/internal/ports"
	"github.com/Higangssh/homebutler/internal/proxmox"
	"github.com/Higangssh/homebutler/internal/report"
	"github.com/Higangssh/homebutler/internal/schema"
	"github.com/Higangssh/homebutler/internal/system"
	"github.com/Higangssh/homebutler/internal/update"
	"github.com/Higangssh/homebutler/internal/wake"
	"github.com/Higangssh/homebutler/internal/watch"
)

func (s *Server) executeDemoTool(name string, args map[string]any) (any, error) {
	server := stringArg(args, "server")

	switch name {
	case "proxmox_status":
		return proxmox.DefaultView{
			Version:   proxmox.Version{Version: "9.1.4", Release: "9.1"},
			Cluster:   []proxmox.ClusterStatus{{Type: "cluster", Name: "demo-cluster", Nodes: 1, Quorate: demoBool(true)}},
			Resources: proxmox.Resources{Nodes: []proxmox.Node{{Name: "pve1", Status: "online", Local: true}}, Guests: []proxmox.Guest{{VMID: 100, Name: "demo-service", Type: "lxc", Node: "pve1", Status: "running"}}},
		}, nil
	case "proxmox_guests":
		guests := []proxmox.Guest{{VMID: 100, Name: "demo-service", Type: "lxc", Node: "pve1", Status: "running"}, {VMID: 101, Name: "demo-vm", Type: "qemu", Node: "pve1", Status: "stopped"}}
		return filterProxmoxGuests(guests, stringArg(args, "node"), stringArg(args, "status"), stringArg(args, "type")), nil
	case "proxmox_node":
		node, ok := requireString(args, "node")
		if !ok {
			return nil, fmt.Errorf("missing required parameter: node")
		}
		_ = node
		return proxmox.NodeStatus{PVEVersion: "pve-manager/9.1.4"}, nil
	case "proxmox_tasks":
		node, ok := requireString(args, "node")
		if !ok {
			return nil, fmt.Errorf("missing required parameter: node")
		}
		return []proxmox.Task{{UPID: "UPID:" + node + ":demo", Node: node, Type: "vzdump", Status: "OK"}}, nil
	case "proxmox_guest_start", "proxmox_guest_reboot", "proxmox_guest_shutdown":
		request, _, err := proxmoxGuestActionArgs(name, args)
		if err != nil {
			return nil, err
		}
		return proxmox.GuestActionResult{
			Endpoint: request.Endpoint, Node: request.Node, Type: request.Type, VMID: request.VMID,
			Action: request.Action, Status: proxmox.ActionAccepted, UPID: "UPID:" + request.Node + ":demo",
		}, nil
	case "proxmox_task_status":
		endpoint, err := strictProxmoxStringArg(args, "endpoint")
		if err != nil {
			return nil, err
		}
		node, err := strictProxmoxStringArg(args, "node")
		if err != nil {
			return nil, err
		}
		upid, err := strictProxmoxStringArg(args, "upid")
		if err != nil {
			return nil, err
		}
		_ = endpoint
		return proxmox.TaskStatus{UPID: upid, Node: node, Type: "qmstart", ID: "100", User: "demo@pve", Status: "stopped", ExitStatus: "OK", Result: proxmox.TaskResult("stopped", "OK")}, nil
	case "system_status":
		status := demoStatus(server)
		status["schema_version"] = schema.Current
		return status, nil
	case "docker_list":
		// docker.List returns the containers themselves. The envelope with
		// `available` belongs to the dashboard's /api/docker route, and the
		// demo had borrowed it for the tool.
		return demoContainers(server), nil
	case "docker_stats":
		return demoDockerStats(server), nil
	case "docker_restart":
		cname, ok := requireString(args, "name")
		if !ok {
			return nil, fmt.Errorf("missing required parameter: name")
		}
		return map[string]any{"action": "restart", "container": cname, "status": "restarted"}, nil
	case "docker_stop":
		cname, ok := requireString(args, "name")
		if !ok {
			return nil, fmt.Errorf("missing required parameter: name")
		}
		return map[string]any{"action": "stop", "container": cname, "status": "stopped"}, nil
	case "docker_logs":
		cname, ok := requireString(args, "name")
		if !ok {
			return nil, fmt.Errorf("missing required parameter: name")
		}
		return demoLogs(cname, demoLines(args)), nil
	case "docker_top":
		cname, ok := requireString(args, "name")
		if !ok {
			return nil, fmt.Errorf("missing required parameter: name")
		}
		return demoDockerTop(cname), nil
	case "docker_inspect":
		cname, ok := requireString(args, "name")
		if !ok {
			return nil, fmt.Errorf("missing required parameter: name")
		}
		return demoDockerInspect(cname), nil
	case "wake":
		target, ok := requireString(args, "target")
		if !ok {
			return nil, fmt.Errorf("missing required parameter: target")
		}
		// WakeResult names the field mac, not target: the demo used to answer
		// with a key the product does not have.
		return wake.WakeResult{Action: "wake", MAC: target, Broadcast: "255.255.255.255", Status: wake.StatusSent}, nil
	case "open_ports":
		return ports.Result{Ports: demoPortInfos(server)}, nil
	case "network_scan":
		return demoNetworkScan(), nil
	case "alerts":
		return demoAlerts(server), nil
	case "inventory_scan":
		return inventory.Inventory{
			ServerName: serverOrDefault(server),
			Host:       serverOrDefault(server) + ".local",
			System:     demoStatusInfo(server),
			Containers: demoContainers(server),
			Ports:      demoPortInfos(server),
		}, nil
	case "inventory_export":
		format := stringArg(args, "format")
		if format == "" {
			format = "mermaid"
		}
		if format == "json" {
			return map[string]any{"server_name": serverOrDefault(server), "ports": demoPorts(server)}, nil
		}
		return InventoryExportResult{Format: "mermaid", Content: "graph TD\n  home[\"🏠 Home Network\"] --> server[\"🖥 " + serverOrDefault(server) + "\"]\n"}, nil
	case "report":
		return demoReport(server, !boolArg(args, "no_save")), nil
	case "doctor":
		return map[string]any{
			"schema_version": schema.Current,
			"server_name":    serverOrDefault(server),
			"timestamp":      time.Now().UTC().Format(time.RFC3339),
			"status":         "warn",
			"summary":        map[string]any{"pass": 0, "warn": 2, "fail": 0, "info": 0},
			"findings": []map[string]any{
				{"severity": "warn", "category": "exposure", "title": "4 port(s) are listening on all interfaces", "action": "Make sure each one is intentional and protected.", "command": "homebutler inventory scan"},
				{"severity": "warn", "category": "backup", "title": "Latest backup is older than expected", "action": "Run a fresh backup. If this app matters, follow up with a backup drill.", "command": "homebutler backup"},
			},
		}, nil
	case "watch_check":
		// Carries a skipped target on purpose: a demo that only ever returned
		// incidents would teach a caller that an empty incident list means the
		// whole watch list is healthy, which is the misreading the real
		// command's Skipped field exists to prevent.
		return map[string]any{
			"checked": 2,
			"incidents": []map[string]any{
				{
					"id":              "demo-nextcloud-20260430T120000Z",
					"container":       "nextcloud",
					"detected_at":     "2026-04-30T12:00:00Z",
					"restart_count":   3,
					"prev_started_at": "2026-04-30T09:14:02Z",
					"curr_started_at": "2026-04-30T11:58:41Z",
					"post_logs":       "MySQL server has gone away\nRetrying connection (1/5)",
				},
			},
			"skipped": []map[string]any{
				{"name": "caddy.service", "kind": "systemd"},
			},
		}, nil

	case "processes":
		return demoProcesses(args), nil

	case "config_validate":
		// Reports a warning rather than a clean bill of health. A demo that
		// only ever passed would teach a caller that this tool has nothing to
		// say, when catching the silently-ignored key is the reason it exists.
		strict := boolArg(args, "strict")
		return demoConfigValidate(strict), nil

	case "watch_history":
		return demoWatchHistory(args), nil

	case "incident_context":
		return demoIncidentContext(args)

	case "watch_add":
		// Demo mode writes nothing, so it answers as the state after the call:
		// the target is on the list. Reporting added=false would be the shape
		// of "already there", which is a different outcome and not this one.
		return watch.WatchAddResult{
			Container: stringArg(args, "container"),
			Kind:      demoKind(args),
			Added:     true,
		}, nil
	case "watch_remove":
		return watch.WatchRemoveResult{Container: stringArg(args, "container"), Removed: true}, nil
	case "notify_test":
		// One channel that worked and one that did not, so a caller meets the
		// shape it has to handle rather than an all-green answer that teaches
		// it nothing.
		return []notify.TestResult{
			{Channel: notify.ChannelTelegram, Sent: true},
			{Channel: notify.ChannelNtfy, Sent: true},
			{Channel: notify.ChannelGotify, Sent: false, Error: "request to https://gotify.example.com failed: connection refused"},
		}, nil
	case "alerts_history":
		// alerts.HistoryEntry names these timestamp/metric/details/
		// action_taken/action_result. The demo used time/server/detail/
		// action/outcome — five keys the type does not have, and one
		// (`server`) it has no field for at all.
		return demoAs[[]alerts.HistoryEntry]([]map[string]any{
			{"timestamp": "2026-04-30T03:14:22Z", "rule": "disk", "metric": "disk", "details": "Disk / at 91%", "action_taken": "docker prune", "action_result": "resolved"},
			{"timestamp": "2026-04-29T22:08:10Z", "rule": "memory", "metric": "memory", "details": "Memory at 93%", "action_taken": "none", "action_result": "recovered on its own"},
			{"timestamp": "2026-04-28T06:41:55Z", "rule": "container", "metric": "container", "details": "plex exited (137)", "action_taken": "restart", "action_result": "resolved"},
		}), nil
	case "actions_history":
		return demoActions(intArg(args, "limit", ledger.DefaultLimit)), nil
	case "watch_list":
		// Mirrors demoWatchHistory's targets, and carries a systemd entry with
		// no last_checked: watch check cannot inspect those, so a caller that
		// only ever saw polled docker targets would not learn that some of the
		// list is only covered while watch start is running.
		return []map[string]any{
			{"container": "nextcloud", "kind": "docker", "added_at": "2026-04-12 09:31:00", "restart_count": 3, "last_checked": "2026-04-30 12:00:00"},
			{"container": "postgres", "kind": "docker", "added_at": "2026-04-12 09:31:12", "restart_count": 0, "last_checked": "2026-04-30 12:00:00"},
			{"container": "caddy.service", "kind": "systemd", "added_at": "2026-04-18 22:04:00", "restart_count": 0},
		}, nil

	case "backup_create":
		service := stringArg(args, "service")
		if service == "" {
			service = "all"
		}
		return map[string]any{"archive": "~/.homebutler/backups/demo.tar.gz", "services": []string{service}, "volumes": 2, "size": "12.3 MB"}, nil
	case "backup_list":
		return []map[string]any{{"name": "demo.tar.gz", "path": "~/.homebutler/backups/demo.tar.gz", "size": "12.3 MB", "created_at": "2026-04-30T12:00:00Z"}}, nil
	case "backup_drill":
		if boolArg(args, "all") {
			one := demoDrill("uptime-kuma")
			return backup.DrillReport{Results: []backup.DrillResult{one}, Total: 1, Passed: 1}, nil
		}
		app, ok := requireString(args, "app")
		if !ok {
			return nil, fmt.Errorf("missing required parameter: app (or set all=true)")
		}
		return demoDrill(app), nil
	case "backup_restore":
		archive, ok := requireString(args, "archive")
		if !ok {
			return nil, fmt.Errorf("missing required parameter: archive")
		}
		return backup.RestoreResult{
			Archive: archive, Services: []string{"demo"}, Volumes: 1, Status: backup.RestoreComplete,
			Restored: []backup.RestoredMount{{Service: "demo", Type: "volume", Target: "demo_data"}},
		}, nil
	case "proxmox_script_list":
		// Static catalog compiled into the binary; demo mode answers it
		// truthfully rather than inventing scripts that would drift from it.
		return proxmox.Scripts(), nil

	case "proxmox_script_command":
		slug, ok := requireString(args, "slug")
		if !ok {
			return nil, fmt.Errorf("missing required parameter: slug")
		}
		command, err := proxmox.ScriptCommand(slug)
		if err != nil {
			return nil, err
		}
		return ProxmoxScriptCommandResult{Slug: slug, Command: command, Warning: proxmox.ScriptWarning}, nil

	case "install_list":
		// The catalogue is a static map compiled into the binary, so demo mode
		// can answer this truthfully instead of inventing apps that would drift
		// away from the real list.
		return install.List(), nil

	case "install_status":
		app := stringArg(args, "app")
		if _, ok := install.Registry[app]; !ok {
			return nil, fmt.Errorf("unknown app %q, use install_list to see available apps", app)
		}
		return InstallStatusResult{App: app, State: "running"}, nil

	case "install_app":
		app := stringArg(args, "app")
		a, ok := install.Registry[app]
		if !ok {
			return nil, fmt.Errorf("unknown app %q, use install_list to see available apps", app)
		}
		port := a.DefaultPort
		if p := stringArg(args, "port"); p != "" {
			port = p
		}
		return InstallResult{
			Status: install.OutcomeInstalled,
			App:    a.Name,
			Port:   port,
			Path:   "/home/demo/.homebutler/apps/" + a.Name,
			State:  "running",
		}, nil

	case "install_uninstall":
		app := stringArg(args, "app")
		if _, ok := install.Registry[app]; !ok {
			return nil, fmt.Errorf("unknown app %q, use install_list to see available apps", app)
		}
		return InstallResult{Status: install.OutcomeUninstalled, App: app, DataPreserved: demoBool(true)}, nil

	case "install_update":
		app := stringArg(args, "app")
		if _, ok := install.Registry[app]; !ok {
			return nil, fmt.Errorf("unknown app %q, use install_list to see available apps", app)
		}
		return demoUpdate(app, boolArg(args, "dry_run")), nil

	case "update_check":
		if boolArg(args, "since_backup") {
			return demoSince(stringArg(args, "project"))
		}
		return demoOutlook(stringArg(args, "project"))

	case "install_purge":
		app := stringArg(args, "app")
		if _, ok := install.Registry[app]; !ok {
			return nil, fmt.Errorf("unknown app %q, use install_list to see available apps", app)
		}
		return InstallResult{Status: install.OutcomePurged, App: app, DataPreserved: demoBool(false)}, nil

	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

func demoBool(value bool) *bool { return &value }

func demoUpdate(app string, dryRun bool) update.Result {
	r := update.Result{
		App: app, Status: update.Updated, Running: update.New, Answers: demoBool(true), DownSeconds: 6,
		Services: []update.Image{{
			Service: app, Image: app + ":latest",
			Before: "sha256:" + strings.Repeat("1a", 32), BeforeVersion: "1.4.0",
			After: "sha256:" + strings.Repeat("2b", 32), AfterVersion: "1.5.0",
		}},
		Snapshot: "/home/demo/.homebutler/apps/" + app + "/.update/20260101-090000.000/snapshot", SnapshotBytes: 48 << 20,
	}
	if dryRun {
		r.Status, r.Running, r.DownSeconds, r.Snapshot, r.SnapshotBytes = update.Available, update.Old, 0, "", 0
		r.Services[0].AfterVersion = "" // only the digest is known before a pull
	}
	return r
}

// demoSince is an update after which nothing was found.
func demoSince(project string) (any, error) {
	switch project {
	case "":
		return nil, errSinceWhat
	case "monitoring":
	default:
		return nil, fmt.Errorf("%w: the demo has a backup of monitoring only", update.ErrNoProject)
	}
	digest := func(two string) string { return "@sha256:" + strings.Repeat(two, 32) }
	return update.Outlooks{Projects: []update.Outlook{}, SinceBackup: &update.SinceBackup{
		Project: project, Result: update.NothingFound,
		Archive:  "/home/demo/.homebutler/backups/projects/monitoring/backup_2026-01-01_090000.000.tar.gz",
		BackupAt: "2026-01-01T09:00:00Z",
		Mounted:  []string{"volume monitoring_grafana", "volume monitoring_prometheus"},
		Services: []update.SinceService{
			{Name: "grafana", Container: "grafana", Image: "grafana/grafana:latest", Change: update.ChangedImage, OldImage: "grafana/grafana" + digest("3c"), RunsSince: "2026-01-01T09:05:00Z", Health: "healthy"},
			{Name: "prometheus", Container: "prometheus", Image: "prom/prometheus:latest", Change: update.KeptImage, OldImage: "prom/prometheus" + digest("4d"), RunsSince: "2026-01-01T09:05:00Z"},
		},
		Findings: []update.SinceFinding{},
	}}, nil
}

// demoOutlook is one project that can go back and one that cannot, of the
// containers demoDocker lists.
func demoOutlook(project string) (any, error) {
	digest := func(two string) string { return "@sha256:" + strings.Repeat(two, 32) }
	all := []update.Outlook{{
		Project: "monitoring", Folder: "/srv/monitoring", Files: []string{"/srv/monitoring/compose.yaml"}, WayBack: update.WithBackup,
		Services: []update.OutlookService{
			{Name: "grafana", Container: "grafana", Image: "grafana/grafana:latest", NewImage: update.AnotherImage, OldImage: "grafana/grafana" + digest("3c")},
			{Name: "prometheus", Container: "prometheus", Image: "prom/prometheus:latest", NewImage: update.SameImage, OldImage: "prom/prometheus" + digest("4d")},
		},
		Data: []update.OutlookData{
			{Type: "volume", Source: "monitoring_grafana", Services: []string{"grafana"}},
			{Type: "volume", Source: "monitoring_prometheus", Services: []string{"prometheus"}},
		},
		Findings: []update.OutlookFinding{{Kind: update.FindNoHealth, Next: "Open the app after the update and see for yourself",
			Text: "none of its containers has a health check, so docker will call the new version running whether it works or not"}},
	}, {
		Project: "web", Folder: "/srv/web", Files: []string{"/srv/web/compose.yaml"}, WayBack: update.Gaps,
		Services: []update.OutlookService{
			{Name: "postgres", Container: "postgres", Image: "postgres:16", NewImage: update.AnotherImage, OldImage: "postgres" + digest("5e")},
		},
		Data: []update.OutlookData{},
		Findings: []update.OutlookFinding{
			{Kind: update.FindDataLeft, Gap: true, Service: "postgres", Next: "Move it into a named volume or a folder first: https://docs.homebutler.dev/apps/docker#data-outside-a-volume",
				Text: "postgres keeps /var/lib/postgresql in a volume without a name, which a new container may not get"},
		},
	}}
	if project == "" {
		for i := range all {
			for j := range all[i].Services {
				all[i].Services[j].NewImage, all[i].Services[j].Why = update.ImageNotKnown, "the registry was not asked"
			}
		}
		return update.Outlooks{Projects: all}, nil
	}
	for _, o := range all {
		if o.Project == project {
			return update.Outlooks{Projects: []update.Outlook{o}}, nil
		}
	}
	return nil, fmt.Errorf("%w: the demo has monitoring and web", update.ErrNoProject)
}

// demoDockerStats mirrors demoDocker's containers so the two tools do not
// describe different machines.
func demoDockerStats(server string) []map[string]any {
	switch server {
	case "nas-box":
		return []map[string]any{
			{"id": "aa11bb22cc33", "name": "samba", "cpu_percent": "0.42%", "mem_usage": "88MiB / 8GiB", "mem_percent": "1.07%", "net_io": "1.2GB / 340MB", "block_io": "820MB / 4.1GB", "pids": "12"},
			{"id": "dd44ee55ff66", "name": "plex", "cpu_percent": "18.30%", "mem_usage": "1.4GiB / 8GiB", "mem_percent": "17.50%", "net_io": "44GB / 2.1GB", "block_io": "12GB / 900MB", "pids": "48"},
		}
	case "raspberry-pi":
		return []map[string]any{
			{"id": "pi11pi22pi33", "name": "pihole", "cpu_percent": "1.10%", "mem_usage": "76MiB / 1GiB", "mem_percent": "7.42%", "net_io": "3.4GB / 2.9GB", "block_io": "120MB / 640MB", "pids": "9"},
		}
	default:
		return []map[string]any{
			{"id": "a1b2c3d4e5f6", "name": "nginx", "cpu_percent": "0.15%", "mem_usage": "24MiB / 16GiB", "mem_percent": "0.15%", "net_io": "890MB / 1.1GB", "block_io": "12MB / 8MB", "pids": "5"},
			{"id": "b2c3d4e5f6a1", "name": "postgres", "cpu_percent": "2.80%", "mem_usage": "412MiB / 16GiB", "mem_percent": "2.51%", "net_io": "220MB / 180MB", "block_io": "3.4GB / 9.8GB", "pids": "21"},
			{"id": "c3d4e5f6a1b2", "name": "redis", "cpu_percent": "0.60%", "mem_usage": "38MiB / 16GiB", "mem_percent": "0.23%", "net_io": "140MB / 96MB", "block_io": "44MB / 12MB", "pids": "6"},
			{"id": "d4e5f6a1b2c3", "name": "grafana", "cpu_percent": "1.90%", "mem_usage": "186MiB / 16GiB", "mem_percent": "1.13%", "net_io": "310MB / 420MB", "block_io": "88MB / 210MB", "pids": "14"},
			{"id": "e5f6a1b2c3d4", "name": "prometheus", "cpu_percent": "4.20%", "mem_usage": "740MiB / 16GiB", "mem_percent": "4.51%", "net_io": "1.8GB / 640MB", "block_io": "5.2GB / 14GB", "pids": "17"},
		}
	}
}

func serverOrDefault(server string) string {
	if server != "" {
		return server
	}
	return "homelab-server"
}

func demoStatus(server string) map[string]any {
	switch server {
	case "nas-box":
		return map[string]any{
			"hostname": "nas-box", "os": "linux", "arch": "amd64", "uptime": "12d 3h",
			"time":   "2026-02-27T14:30:00Z",
			"cpu":    map[string]any{"usage_percent": 5.2, "cores": 4},
			"memory": map[string]any{"total_gb": 16.0, "used_gb": 6.8, "usage_percent": 42.5},
			"disks": []map[string]any{
				{"mount": "/", "total_gb": 120.0, "used_gb": 32.0, "usage_percent": 26.7},
				{"mount": "/mnt/storage", "total_gb": 8000.0, "used_gb": 4960.0, "usage_percent": 62.0},
			},
		}
	case "raspberry-pi":
		return map[string]any{
			"hostname": "raspberry-pi", "os": "linux", "arch": "arm64", "uptime": "28d 7h",
			"time":   "2026-02-27T14:30:00Z",
			"cpu":    map[string]any{"usage_percent": 12.1, "cores": 4},
			"memory": map[string]any{"total_gb": 4.0, "used_gb": 2.1, "usage_percent": 52.5},
			"disks": []map[string]any{
				{"mount": "/", "total_gb": 64.0, "used_gb": 18.0, "usage_percent": 28.1},
			},
		}
	default:
		return map[string]any{
			"hostname": "homelab-server", "os": "linux", "arch": "amd64", "uptime": "4d 12h",
			"time":   "2026-02-27T14:30:00Z",
			"cpu":    map[string]any{"usage_percent": 23.4, "cores": 8},
			"memory": map[string]any{"total_gb": 32.0, "used_gb": 12.4, "usage_percent": 38.8},
			"disks": []map[string]any{
				{"mount": "/", "total_gb": 500.0, "used_gb": 187.5, "usage_percent": 37.5},
				{"mount": "/mnt/data", "total_gb": 2000.0, "used_gb": 1740.0, "usage_percent": 87.0},
			},
		}
	}
}

func demoDocker(server string) map[string]any {
	switch server {
	case "nas-box":
		return map[string]any{
			"available": true,
			"containers": []map[string]any{
				{"id": "aa11bb22cc33", "name": "samba", "image": "dperson/samba:latest", "status": "Up 12 days", "state": "running", "ports": "445/tcp"},
				{"id": "dd44ee55ff66", "name": "plex", "image": "plexinc/pms-docker:latest", "status": "Up 12 days", "state": "running", "ports": "0.0.0.0:32400->32400/tcp"},
			},
		}
	case "raspberry-pi":
		return map[string]any{
			"available": true,
			"containers": []map[string]any{
				{"id": "pi11pi22pi33", "name": "pihole", "image": "pihole/pihole:latest", "status": "Up 28 days", "state": "running", "ports": "0.0.0.0:53->53/tcp, 0.0.0.0:80->80/tcp"},
			},
		}
	default:
		return map[string]any{
			"available": true,
			"containers": []map[string]any{
				{"id": "a1b2c3d4e5f6", "name": "nginx", "image": "nginx:1.25-alpine", "status": "Up 4 days", "state": "running", "ports": "0.0.0.0:80->80/tcp, 0.0.0.0:443->443/tcp"},
				{"id": "b2c3d4e5f6a1", "name": "postgres", "image": "postgres:16", "status": "Up 4 days", "state": "running", "ports": "5432/tcp"},
				{"id": "c3d4e5f6a1b2", "name": "redis", "image": "redis:7-alpine", "status": "Up 4 days", "state": "running", "ports": "6379/tcp"},
				{"id": "d4e5f6a1b2c3", "name": "grafana", "image": "grafana/grafana:10.2", "status": "Up 3 days", "state": "running", "ports": "0.0.0.0:3000->3000/tcp"},
				{"id": "e5f6a1b2c3d4", "name": "prometheus", "image": "prom/prometheus:v2.48", "status": "Up 3 days", "state": "running", "ports": "0.0.0.0:9090->9090/tcp"},
				{"id": "f6a1b2c3d4e5", "name": "backup", "image": "restic/restic:0.16", "status": "Exited (0) 6h ago", "state": "exited", "ports": ""},
			},
		}
	}
}

func demoLogs(container, lines string) docker.LogsResult {
	logs := map[string]string{
		"nginx":    "2026/02/27 14:25:01 [notice] 1#1: start worker process 29\n2026/02/27 14:28:33 192.168.1.5 - - \"GET /api/health HTTP/1.1\" 200 2\n2026/02/27 14:29:01 192.168.1.10 - - \"GET / HTTP/1.1\" 200 612\n2026/02/27 14:30:15 192.168.1.20 - - \"GET /dashboard HTTP/1.1\" 304 0",
		"postgres": "2026-02-27 14:25:00 UTC [1] LOG:  database system is ready to accept connections\n2026-02-27 14:28:00 UTC [45] LOG:  checkpoint starting: time\n2026-02-27 14:28:05 UTC [45] LOG:  checkpoint complete",
		"backup":   "2026-02-27 08:00:01 Starting backup...\n2026-02-27 08:12:33 Files: 2847 new, 156 changed, 98432 unmodified\n2026-02-27 08:12:33 Added: 1.284 GiB\n2026-02-27 08:12:34 Backup completed successfully",
	}
	text, ok := logs[container]
	if !ok {
		text = fmt.Sprintf("No recent logs for container %q", container)
	}
	return docker.LogsResult{Container: container, Lines: lines, Logs: text}
}

// demoDockerTop mirrors the demo fleet's containers so top, list and inspect
// do not describe different machines. Unknown containers get a plausible
// entrypoint row rather than an error, matching demoLogs' fallback behaviour.
// Each command is the executable name only, as the real tool returns it.
func demoDockerTop(container string) map[string]any {
	fleet := map[string][]map[string]any{
		"nginx": {
			{"pid": "1", "user": "root", "command": "nginx"},
			{"pid": "29", "user": "nginx", "command": "nginx"},
			{"pid": "30", "user": "nginx", "command": "nginx"},
		},
		"postgres": {
			{"pid": "1", "user": "postgres", "command": "postgres"},
			{"pid": "45", "user": "postgres", "command": "postgres"},
			{"pid": "46", "user": "postgres", "command": "postgres"},
		},
		"redis": {
			{"pid": "1", "user": "redis", "command": "redis-server"},
		},
		"grafana": {
			{"pid": "1", "user": "grafana", "command": "run.sh"},
		},
		"prometheus": {
			{"pid": "1", "user": "nobody", "command": "prometheus"},
		},
	}
	procs, ok := fleet[container]
	if !ok {
		procs = []map[string]any{{"pid": "1", "user": "root", "command": "entrypoint.sh"}}
	}
	return map[string]any{"container": container, "processes": procs}
}

// demoDockerInspect carries no env block anywhere in its shape — the real
// decode target has no field for it, so the demo must not teach one in.
func demoDockerInspect(container string) map[string]any {
	type demoContainer struct {
		image    string
		status   string
		uptime   string
		policy   string
		restarts int
		ports    []map[string]any
		mounts   []map[string]any
		nets     []map[string]any
		health   string
	}

	fleet := map[string]demoContainer{
		"nginx": {
			image:  "nginx:1.25-alpine",
			status: "running", uptime: "up 4d", policy: "unless-stopped", restarts: 0,
			ports: []map[string]any{
				{"host": "0.0.0.0:80", "container": "80/tcp"},
				{"host": "0.0.0.0:443", "container": "443/tcp"},
			},
			mounts: []map[string]any{
				{"source": "/srv/nginx/conf.d", "destination": "/etc/nginx/conf.d", "mode": "ro"},
			},
			nets:   []map[string]any{{"name": "bridge", "ip": "172.17.0.2"}},
			health: "healthy",
		},
		"postgres": {
			image:  "postgres:16",
			status: "running", uptime: "up 4d", policy: "unless-stopped", restarts: 1,
			ports: []map[string]any{{"container": "5432/tcp"}},
			mounts: []map[string]any{
				{"source": "/srv/postgres/data", "destination": "/var/lib/postgresql/data", "mode": "rw"},
			},
			nets: []map[string]any{{"name": "bridge", "ip": "172.17.0.3"}},
		},
	}
	c, ok := fleet[container]
	if !ok {
		c = demoContainer{image: "app:latest", status: "running", uptime: "up 2h", policy: "no"}
	}

	res := map[string]any{
		"name":           container,
		"image":          c.image,
		"status":         c.status,
		"restart_policy": c.policy,
		"restart_count":  c.restarts,
		"data_at_risk":   []docker.DataAtRisk{},
	}
	if c.uptime != "" {
		res["uptime"] = c.uptime
	}
	if len(c.ports) > 0 {
		res["ports"] = c.ports
	}
	if len(c.mounts) > 0 {
		res["mounts"] = c.mounts
	}
	if len(c.nets) > 0 {
		res["networks"] = c.nets
	}
	if c.health != "" {
		res["health"] = c.health
	}
	return res
}

func demoPorts(server string) []map[string]any {
	switch server {
	case "nas-box":
		return []map[string]any{
			{"protocol": "tcp", "address": "0.0.0.0", "port": "445", "pid": "1100", "process": "smbd"},
			{"protocol": "tcp", "address": "0.0.0.0", "port": "32400", "pid": "1200", "process": "plex"},
			{"protocol": "tcp", "address": "0.0.0.0", "port": "22", "pid": "200", "process": "sshd"},
		}
	case "raspberry-pi":
		return []map[string]any{
			{"protocol": "tcp", "address": "0.0.0.0", "port": "53", "pid": "800", "process": "pihole-FTL"},
			{"protocol": "tcp", "address": "0.0.0.0", "port": "80", "pid": "900", "process": "lighttpd"},
			{"protocol": "tcp", "address": "0.0.0.0", "port": "22", "pid": "300", "process": "sshd"},
		}
	default:
		return []map[string]any{
			{"protocol": "tcp", "address": "0.0.0.0", "port": "80", "pid": "1234", "process": "nginx"},
			{"protocol": "tcp", "address": "0.0.0.0", "port": "443", "pid": "1234", "process": "nginx"},
			{"protocol": "tcp", "address": "127.0.0.1", "port": "5432", "pid": "2345", "process": "postgres"},
			{"protocol": "tcp", "address": "127.0.0.1", "port": "6379", "pid": "5678", "process": "redis-server"},
			{"protocol": "tcp", "address": "0.0.0.0", "port": "3000", "pid": "6789", "process": "grafana"},
			{"protocol": "tcp", "address": "0.0.0.0", "port": "9090", "pid": "7890", "process": "prometheus"},
		}
	}
}

func demoNetworkScan() []network.Device {
	return demoAs[[]network.Device]([]map[string]any{
		{"ip": "192.168.1.1", "mac": "00:11:22:33:44:55", "hostname": "router.local", "status": "up"},
		{"ip": "192.168.1.10", "mac": "AA:BB:CC:11:22:33", "hostname": "homelab-server", "status": "up"},
		{"ip": "192.168.1.20", "mac": "DD:EE:FF:44:55:66", "hostname": "nas-box", "status": "up"},
		{"ip": "192.168.1.30", "mac": "11:22:33:AA:BB:CC", "hostname": "raspberry-pi", "status": "up"},
		{"ip": "192.168.1.50", "mac": "44:55:66:DD:EE:FF", "hostname": "gaming-pc", "status": "up"},
	})
}

func demoAlerts(server string) map[string]any {
	switch server {
	case "nas-box":
		return map[string]any{
			"cpu":    map[string]any{"status": "ok", "current": 5.2, "threshold": 90.0},
			"memory": map[string]any{"status": "ok", "current": 42.5, "threshold": 85.0},
			"disks": []map[string]any{
				{"mount": "/", "status": "ok", "current": 26.7, "threshold": 90.0},
				{"mount": "/mnt/storage", "status": "warning", "current": 62.0, "threshold": 70.0},
			},
		}
	case "raspberry-pi":
		return map[string]any{
			"cpu":    map[string]any{"status": "ok", "current": 12.1, "threshold": 90.0},
			"memory": map[string]any{"status": "ok", "current": 52.5, "threshold": 85.0},
			"disks": []map[string]any{
				{"mount": "/", "status": "ok", "current": 28.1, "threshold": 90.0},
			},
		}
	default:
		return map[string]any{
			"cpu":    map[string]any{"status": "ok", "current": 23.4, "threshold": 90.0},
			"memory": map[string]any{"status": "ok", "current": 38.8, "threshold": 85.0},
			"disks": []map[string]any{
				{"mount": "/", "status": "ok", "current": 37.5, "threshold": 90.0},
				{"mount": "/mnt/data", "status": "warning", "current": 87.0, "threshold": 90.0},
			},
		}
	}
}

// demoWatchHistory honours limit, container and include_logs so a caller can
// see what those arguments actually do. A demo that ignored them would teach
// the wrong thing about the tool it is demonstrating — particularly
// include_logs, whose whole purpose is that the expensive shape is opt-in.
func demoWatchHistory(args map[string]any) []watch.Incident {
	incidents := []map[string]any{
		{
			"id": "demo-nextcloud-20260430T120000Z", "container": "nextcloud",
			"detected_at": "2026-04-30T12:00:00Z", "restart_count": 3,
			"prev_started_at": "2026-04-30T09:14:02Z", "curr_started_at": "2026-04-30T11:58:41Z",
			"pre_logs":  "PHP Fatal error: Allowed memory size exhausted",
			"post_logs": "MySQL server has gone away\nRetrying connection (1/5)",
		},
		{
			"id": "demo-nextcloud-20260429T031500Z", "container": "nextcloud",
			"detected_at": "2026-04-29T03:15:00Z", "restart_count": 2,
			"prev_started_at": "2026-04-28T20:02:11Z", "curr_started_at": "2026-04-29T03:14:47Z",
			"pre_logs":  "Redis connection refused",
			"post_logs": "Starting apache2",
		},
		{
			"id": "demo-postgres-20260427T181200Z", "container": "postgres",
			"detected_at": "2026-04-27T18:12:00Z", "restart_count": 1,
			"prev_started_at": "2026-04-20T11:00:00Z", "curr_started_at": "2026-04-27T18:11:30Z",
			"pre_logs":  "received fast shutdown request",
			"post_logs": "database system is ready to accept connections",
		},
	}

	if c := stringArg(args, "container"); c != "" {
		filtered := incidents[:0:0]
		for _, inc := range incidents {
			if strings.EqualFold(inc["container"].(string), c) {
				filtered = append(filtered, inc)
			}
		}
		incidents = filtered
	}

	if n := intArg(args, "limit", 10); n > 0 && len(incidents) > n {
		incidents = incidents[:n]
	}

	if !boolArg(args, "include_logs") {
		stripped := make([]map[string]any, 0, len(incidents))
		for _, inc := range incidents {
			c := make(map[string]any, len(inc))
			for k, v := range inc {
				if k == "pre_logs" || k == "post_logs" {
					continue
				}
				c[k] = v
			}
			stripped = append(stripped, c)
		}
		incidents = stripped
	}

	// watch.Incident declares pre_logs and post_logs without omitempty, so
	// the real tool sends them empty rather than leaving them out. Going
	// through the type keeps the demo saying the same thing.
	return demoAs[[]watch.Incident](incidents)
}

// demoIncidentContext answers for the demo incidents watch_history lists, so
// an ID taken from one is found by the other. The newest nextcloud incident
// follows an image change to nextcloud itself, which is the case the tool is
// for; the others show the answer with nothing before them to compare.
func demoIncidentContext(args map[string]any) (report.IncidentContext, error) {
	id, target := stringArg(args, "id"), stringArg(args, "container")
	if err := watch.CheckIncidentQuery(id, target); err != nil {
		return report.IncidentContext{}, err
	}
	incidents := demoWatchHistory(map[string]any{"limit": 0, "include_logs": boolArg(args, "include_logs")})
	var found *watch.Incident
	for i, inc := range incidents {
		// Newest first, so the first match for a target is its latest.
		if inc.ID == id || (id == "" && inc.Container == target) {
			found = &incidents[i]
			break
		}
	}
	if found == nil {
		if id != "" {
			return report.IncidentContext{}, fmt.Errorf("incident %q not found", id)
		}
		return report.IncidentContext{}, fmt.Errorf("no incident recorded for %q", target)
	}
	found.Kind = watch.KindDocker
	if found.ID != "demo-nextcloud-20260430T120000Z" {
		return report.IncidentContext{
			Incident:     *found,
			AnchoredAt:   found.CurrStarted,
			AnchoredOn:   "curr_started_at",
			AboutTarget:  []report.ChangeLine{},
			OtherChanges: []report.ChangeLine{},
			Note:         "No snapshot kept here is older than this incident: the oldest is from 2026-04-29T06:00:00Z. Either report had not run before it, or the snapshots from before it were pruned; report keeps the newest --keep of them, 30 by default.",
		}, nil
	}
	return report.IncidentContext{
		Incident:       *found,
		AnchoredAt:     found.CurrStarted,
		AnchoredOn:     "curr_started_at",
		Compared:       true,
		Before:         "2026-04-30T06:00:00Z",
		After:          "2026-04-30T12:00:00Z",
		AfterIsCurrent: false,
		AboutTarget: []report.ChangeLine{
			{Kind: "image", Target: "nextcloud", Detail: "nextcloud:28 → nextcloud:29", Text: "image: nextcloud — nextcloud:28 → nextcloud:29"},
		},
		OtherChanges: []report.ChangeLine{
			{Kind: "new", Target: "redis-cache", Detail: "now running", Text: "new: redis-cache — now running"},
			{Kind: "disk", Target: "/", Detail: "+3.2 GB since last report", Text: "disk: / — +3.2 GB since last report"},
		},
		Note: "These are the changes between the report at 2026-04-30T06:00:00Z and the next one at 2026-04-30T12:00:00Z, around the incident at 2026-04-30T11:58:41Z (curr_started_at). Any of them may have happened after the incident rather than before it.",
	}, nil
}

// demoProcesses honours limit and sort_by, and always carries a zombie. The
// real tool breaks zombies out separately because they do not show up in a
// CPU-sorted top ten while still being worth knowing about; a demo without one
// would hide the field that exists for that.
func demoProcesses(args map[string]any) map[string]any {
	procs := []map[string]any{
		{"pid": 1187, "name": "postgres", "cpu": 12.4, "mem": 8.1, "rss": 1329152},
		{"pid": 902, "name": "plex", "cpu": 9.7, "mem": 14.6, "rss": 2394112},
		{"pid": 1544, "name": "prometheus", "cpu": 4.2, "mem": 4.5, "rss": 738304},
		{"pid": 311, "name": "dockerd", "cpu": 2.1, "mem": 2.2, "rss": 360448},
		{"pid": 1290, "name": "nginx", "cpu": 0.4, "mem": 0.2, "rss": 24576},
	}

	if stringArg(args, "sort_by") == "mem" {
		sort.SliceStable(procs, func(i, j int) bool {
			return procs[i]["mem"].(float64) > procs[j]["mem"].(float64)
		})
	}

	total := len(procs) + 173
	if n := intArg(args, "limit", 10); n > 0 && len(procs) > n {
		procs = procs[:n]
	}

	return map[string]any{
		"processes": procs,
		"total":     total,
		"zombies": []map[string]any{
			{"pid": 2077, "name": "ffmpeg", "cpu": 0.0, "mem": 0.0, "rss": 0, "state": "Z", "zombie": true},
		},
	}
}

// demoKind mirrors the default the real tool applies, so the demo answer is
// the shape a caller would get rather than an empty field.
func demoKind(args map[string]any) string {
	if kind := stringArg(args, "kind"); kind != "" {
		return kind
	}
	return "docker"
}

// demoConfigValidate answers with the types the real tool answers with. The
// map this replaced carried a "section" key, which config.Finding does not
// have — it has "field" — so demo mode was showing a shape the product never
// produces. Errors and Warnings are counted from the findings rather than
// written next to them, which is the other thing a map let drift.
func demoConfigValidate(strict bool) ConfigValidateResult {
	result := &config.ValidationResult{
		Path:   "/home/demo/.homebutler/config.yaml",
		Source: "default location (~/.homebutler/config.yaml)",
		Exists: true,
		Valid:  true,
		Findings: []config.Finding{{
			Severity: "warning",
			Field:    "watch.cooldwn",
			Message:  `unknown key "cooldwn" is ignored`,
			Hint:     `did you mean "cooldown"?`,
		}},
	}
	return ConfigValidateResult{
		Passed:   !strict,
		Errors:   result.Errors(),
		Warnings: result.Warnings(),
		Result:   result,
	}
}

// The demo data below is written as maps because the values are what matter
// and retyping two hundred lines of them by hand is how a digit moves. The
// shape comes from the types instead: these adapters marshal the map and
// unmarshal it into the type the tool declares, so a field the map forgot
// arrives as a zero value rather than not arriving, and a key the type does
// not have is dropped rather than shown to a caller.
//
// A dropped key would be a silent version of the `section`/`field` defect, so
// TestDemoDataHasNoKeysItsTypeLacks fails when the map carries one.
func demoAs[T any](data any) T {
	var out T
	raw, err := json.Marshal(data)
	if err != nil {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	return out
}

func demoStatusInfo(server string) *system.StatusInfo {
	out := demoAs[system.StatusInfo](demoStatus(server))
	return &out
}

func demoContainers(server string) []docker.Container {
	d := demoDocker(server)
	list := d["containers"]
	return demoAs[[]docker.Container](list)
}

func demoPortInfos(server string) []ports.PortInfo {
	return demoAs[[]ports.PortInfo](demoPorts(server))
}

// demoLines is the lines argument as the real tool would have received it.
func demoLines(args map[string]any) string {
	if v := stringArg(args, "lines"); v != "" {
		return v
	}
	return "100"
}

// demoActions is a fixed ledger. Demo mode records nothing, so what a demo
// call "did" is not added to it.
func demoActions(limit int) ledger.History {
	at := func(s string) time.Time {
		t, _ := time.Parse(time.RFC3339, s)
		return t
	}
	ended := func(s string) *time.Time { t := at(s); return &t }
	all := []ledger.Record{
		{ID: "5d1f0c7a9be24e63", StartedAt: at("2026-04-30T11:58:40Z"), EndedAt: ended("2026-04-30T11:58:44Z"), Tool: "docker_restart", Target: "nextcloud", Args: map[string]string{"name": "nextcloud"}, Via: ledger.ViaMCP, ClaimedClient: "claude-code 2.1.0", Result: ledger.ResultOK},
		{ID: "a07be3319c5d4f12", StartedAt: at("2026-04-30T03:00:01Z"), EndedAt: ended("2026-04-30T03:02:17Z"), Tool: "backup_create", Via: ledger.ViaCLI, Result: ledger.ResultOK},
		{ID: "c4e81d22f06a4b9e", StartedAt: at("2026-04-28T06:41:55Z"), EndedAt: ended("2026-04-28T06:41:59Z"), Tool: "docker_restart", Target: "plex", Args: map[string]string{"name": "plex"}, Via: ledger.ViaRule, Rule: "container", Result: ledger.ResultOK},
	}
	h := ledger.History{Actions: all, Total: len(all)}
	if limit > 0 && limit < len(all) {
		h.Actions = all[:limit]
	}
	return h
}

// demoReport answers with report.Report rather than a map, because the thing
// this product sells is that an agent does not parse sentences — and the demo
// was answering with `notable_changes: ["Demo baseline created"]`, a list of
// strings, two releases after the typed kind/target/detail landed. The first
// shape a caller ever saw from us contradicted the claim it came to check.
func demoReport(server string, saved bool) report.Report {
	status := demoStatusInfo(server)
	containers := demoContainers(server)

	running, stopped := 0, 0
	for _, c := range containers {
		if c.State == "running" {
			running++
		} else {
			stopped++
		}
	}
	public := 0
	for _, p := range demoPortInfos(server) {
		if p.Address == "0.0.0.0" {
			public++
		}
	}

	now := time.Now().UTC()
	return report.Report{
		Timestamp:     now.Format(time.RFC3339),
		ServerName:    serverOrDefault(server),
		IsBaseline:    false,
		SnapshotSaved: saved,
		ComparedTo:    now.Add(-6 * time.Hour).Format(time.RFC3339),
		System:        status,
		Running:       &running,
		Stopped:       &stopped,
		PublicPorts:   &public,
		Status: []string{
			fmt.Sprintf("Containers: %d running, %d stopped", running, stopped),
			fmt.Sprintf("Public ports: %d", public),
		},
		NeedsAttention: []report.Finding{
			{Kind: "port", Target: ":8080/tcp", Text: "Port :8080/tcp is answered by caddy now, and was not at the last report"},
		},
		NotableChanges: []report.ChangeLine{
			{Kind: "replaced", Target: "vaultwarden", Detail: "recreated, 4f2a1c → 9b7e03, vaultwarden:1.32 → vaultwarden:1.33",
				Text: "replaced: vaultwarden — recreated, 4f2a1c → 9b7e03, vaultwarden:1.32 → vaultwarden:1.33"},
			{Kind: "port", Target: ":8080/tcp", Detail: "nginx → caddy", Text: "port: :8080/tcp — nginx → caddy"},
			{Kind: "skipped", Target: "processes", Detail: "not compared — the process collector did not answer",
				Text: "skipped: processes — not compared — the process collector did not answer"},
		},
		// The skipped line above says a collector did not answer, so the field
		// that says which one has to be here too. A demo that showed one
		// without the other would be demonstrating the false zero this
		// release fixed.
		Failed: []string{inventory.CollectorProcesses},
		SuggestedActions: []report.Action{
			{Text: "Verify :8080/tcp should be answering from caddy."},
		},
	}
}

// demoDrill answers with the drill's own type. The map it replaced carried
// five of the twelve fields, so a caller meeting demo first would not know
// that a drill reports the archive it used or how long it took.
func demoDrill(app string) backup.DrillResult {
	return backup.DrillResult{
		App:          app,
		Archive:      "~/.homebutler/backups/demo.tar.gz",
		Size:         "12.3 MB",
		FileCount:    8,
		Integrity:    true,
		Booted:       true,
		BootSeconds:  1,
		HealthStatus: 200,
		HealthPort:   "60405",
		Passed:       true,
		TotalSeconds: 3,
		DrilledAt:    time.Now().UTC().Format(time.RFC3339),
	}
}
