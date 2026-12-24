package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/install"
	"github.com/Higangssh/homebutler/internal/ledger"
	"github.com/Higangssh/homebutler/internal/proxmox"
	"github.com/Higangssh/homebutler/internal/watch"
)

// The actions the dashboard can run, as opposed to the settings it can save.
//
// What each one costs a caller is decided in internal/capability and applied
// once, where the routes are registered — a handler here does the thing and
// does not carry its own gate, because a gate per handler is a gate the next
// handler forgets.

// begin records an action in the ledger as asked for from the dashboard. A
// handler calls it right before what changes something: the token and the
// confirmation were checked where the route is registered, so a request
// refused there leaves no record.
func begin(tool string, args map[string]any, containers ...string) func(ok bool) {
	return ledger.Begin(ledger.Origin{Via: ledger.ViaDashboard}, tool, args, containers...).End
}

// refused answers for an argument the call would not accept, with what the
// call itself answers. It is asked before begin, so that what was refused is
// not recorded as an action that failed.
func refused(w http.ResponseWriter, err error) bool {
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
	}
	return err != nil
}

func (s *Server) handleDockerRestart(w http.ResponseWriter, r *http.Request) {
	if refused(w, docker.CheckName(r.PathValue("name"))) {
		return
	}
	done := begin("docker_restart", map[string]any{"name": r.PathValue("name")})
	result, err := docker.Restart(r.PathValue("name"))
	done(err == nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, result)
}

func (s *Server) handleDockerStop(w http.ResponseWriter, r *http.Request) {
	if refused(w, docker.CheckName(r.PathValue("name"))) {
		return
	}
	done := begin("docker_stop", map[string]any{"name": r.PathValue("name")})
	result, err := docker.Stop(r.PathValue("name"))
	done(err == nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, result)
}

func (s *Server) handleBackupCreate(w http.ResponseWriter, r *http.Request) {
	cfg := s.config()
	// After a signal the server stops waiting for this request before the
	// backup has ended, and the ledger still has to get its end.
	defer backup.KeepAlive()()
	noPause := bodyBool(r, "no_pause")
	done := begin("backup_create", map[string]any{"service": bodyString(r, "service"), "no_pause": noPause})
	result, err := backup.Run(cfg.ResolveBackupDir(), backup.Options{
		Service:   bodyString(r, "service"),
		Exclude:   bodyStrings(r, "exclude"),
		Retention: cfg.ResolveBackupRetention(),
		NoPause:   noPause || !cfg.BackupPauses(),
		MaxPause:  cfg.BackupMaxPause(),
		AppData:   install.DataMounts(),
	})
	done(err == nil)
	if err != nil {
		backupFailed(w, err)
		return
	}
	writeJSON(w, result)
}

func (s *Server) handleBackupDrill(w http.ResponseWriter, r *http.Request) {
	defer backup.KeepAlive()() // as for a restore: a drill has things to remove
	opts := backup.DrillOptions{
		BackupDir: s.config().ResolveBackupDir(),
		Archive:   bodyString(r, "archive"),
	}
	app := bodyString(r, "app")
	if app == "" {
		done := begin("backup_drill", map[string]any{"all": true, "archive": opts.Archive})
		report, err := backup.RunDrillAll(opts)
		done(err == nil && report.Failed == 0)
		if err != nil {
			backupFailed(w, err)
			return
		}
		writeJSON(w, report)
		return
	}
	if refused(w, backup.CheckDrillable(app)) {
		return
	}
	done := begin("backup_drill", map[string]any{"app": app, "archive": opts.Archive})
	result, err := backup.RunDrill(app, opts)
	done(err == nil && result.Passed)
	if err != nil {
		backupFailed(w, err)
		return
	}
	writeJSON(w, result)
}

func (s *Server) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	// No AllowBind, for the same reason the MCP tool has none: nothing in a
	// browser can name a host path it is permitted to write to, so a bind
	// mount the archive declares is refused and reported, unless it is the
	// data folder of an app homebutler installed here.

	// After a signal the server stops waiting for this request before the
	// restore has put things back, and the ledger still has to get its end.
	defer backup.KeepAlive()()
	action := ledger.Begin(ledger.Origin{Via: ledger.ViaDashboard}, "backup_restore", map[string]any{"archive": bodyString(r, "archive"), "service": bodyString(r, "service")})
	result, err := backup.Restore(bodyString(r, "archive"), backup.RestoreOptions{
		Service: bodyString(r, "service"),
		AppData: install.DataMounts(),
	})
	action.EndAs(err == nil && !result.NothingRestored(), result.Partial())
	if err != nil {
		backupFailed(w, err)
		return
	}
	writeJSON(w, result)
}

// backupFailed answers a backup, drill or restore that did not run. One
// refused because another holds the backup folder is a 409, like the one this
// server refuses itself: that job may be the CLI, cron or an agent, which the
// dashboard's own guard cannot see.
func backupFailed(w http.ResponseWriter, err error) {
	if errors.Is(err, backup.ErrBusy) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeError(w, http.StatusInternalServerError, err.Error())
}

func (s *Server) handleInstallApp(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("app")
	app, ok := install.Registry[name]
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("unknown app %q", name))
		return
	}
	port := bodyString(r, "port")
	if port == "" {
		port = app.DefaultPort
	}
	// The pre-flight is an answer, not an error: a refusal tells the operator
	// which port is taken so they can change it and ask again.
	if issues := preCheckApp(app, port); len(issues) > 0 {
		writeJSON(w, installResponse{Status: install.OutcomeFailed, App: app.Name, Port: port, Issues: issues})
		return
	}
	if refused(w, install.ValidatePort(port)) {
		return
	}
	done := begin("install_app", map[string]any{"app": name, "port": port})
	carried, err := installApp(app, install.InstallOptions{Port: port})
	done(err == nil)
	var notUp *install.NotUpError
	if errors.As(err, &notUp) {
		writeJSON(w, installResponse{
			Status: install.OutcomeFailed, App: app.Name, Issues: []string{notUp.Issue()},
			Port: port, Path: install.AppDir(app.Name), State: notUp.State,
			Warning: carried.InstallWarning(app.Name),
		})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	state, _ := install.Status(app.Name)
	writeJSON(w, installResponse{
		Status: install.OutcomeInstalled, App: app.Name, Port: port,
		Path: install.AppDir(app.Name), State: state,
		Warning: carried.InstallWarning(app.Name),
	})
}

func (s *Server) handleInstallUninstall(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("app")
	if refused(w, install.ValidateAppName(name)) {
		return
	}
	appDir := install.GetInstalledPath(name)
	done := begin("install_uninstall", map[string]any{"app": name}, install.ContainerIDs(name)...)
	carried, err := uninstallApp(name)
	done(err == nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	preserved := true
	writeJSON(w, installResponse{
		Status: install.OutcomeUninstalled, App: name, DataPreserved: &preserved,
		Warning: carried.UninstallWarning(name, appDir),
	})
}

func (s *Server) handleInstallPurge(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("app")
	if refused(w, install.ValidateAppName(name)) {
		return
	}
	done := begin("install_purge", map[string]any{"app": name}, install.ContainerIDs(name)...)
	result, err := purgeApp(name)
	done(err == nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	gone := false
	writeJSON(w, installResponse{
		Status: install.OutcomePurged, App: name, DataPreserved: &gone,
		KeptVolumes: result.Kept, UncheckedVolumes: result.Unchecked,
	})
}

// purgeApp is install.Purge, held in a variable so a test can answer for
// Docker with a volume that was kept.
var purgeApp = install.Purge

// installApp, uninstallApp and preCheckApp are install.Install, Uninstall and
// PreCheck, for the same reason: a test can answer with state an earlier
// install stranded, on a machine without Docker.
var (
	installApp   = install.Install
	uninstallApp = install.Uninstall
	preCheckApp  = install.PreCheck
)

// installResponse is the same shape the MCP tool answers with, named here so
// the two surfaces cannot drift into describing the same outcome differently.
type installResponse struct {
	Status        install.Outcome `json:"status"`
	App           string          `json:"app"`
	Issues        []string        `json:"issues,omitempty"`
	Port          string          `json:"port,omitempty"`
	Path          string          `json:"path,omitempty"`
	State         string          `json:"state,omitempty"`
	DataPreserved *bool           `json:"data_preserved,omitempty"`
	// What `install purge` lists under "Removed, except:". See the MCP
	// InstallResult.
	KeptVolumes      []string `json:"kept_volumes,omitempty"`
	UncheckedVolumes []string `json:"unchecked_volumes,omitempty"`
	// See the MCP InstallResult.
	Warning string `json:"warning,omitempty"`
}

func (s *Server) handleWatchAdd(w http.ResponseWriter, r *http.Request) {
	container := bodyString(r, "container")
	if container == "" {
		writeError(w, http.StatusBadRequest, "container is required")
		return
	}
	kind := bodyString(r, "kind")
	if kind == "" {
		kind = watch.KindDocker
	}
	dir, err := watch.WatchDir()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	done := begin("watch_add", map[string]any{"container": container, "kind": kind, "unit": bodyString(r, "unit")})
	added, err := watch.AddTarget(dir, watch.Target{
		Container: container, Kind: kind, Unit: bodyString(r, "unit"),
	})
	done(err == nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, map[string]any{"container": container, "kind": kind, "added": added})
}

func (s *Server) handleWatchRemove(w http.ResponseWriter, r *http.Request) {
	dir, err := watch.WatchDir()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := r.PathValue("name")
	done := begin("watch_remove", map[string]any{"container": name})
	removed, err := watch.RemoveTarget(dir, name)
	done(err == nil && removed)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, fmt.Sprintf("%s is not on the watch list", name))
		return
	}
	writeJSON(w, map[string]any{"container": name, "removed": true})
}

func (s *Server) handleWatchCheck(w http.ResponseWriter, r *http.Request) {
	dir, err := watch.WatchDir()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	result, err := watch.CheckTargets(dir, s.config().Watch.Retention.MaxIncidents)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, result)
}

func (s *Server) proxmoxGuestAction(action proxmox.GuestAction) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		endpoint, err := s.config().SelectProxmox(r.URL.Query().Get("endpoint"))
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		// The action credential, not the read one: without it these are
		// unavailable rather than falling back to a token that can only read.
		tokenID, token, err := endpoint.ResolveCredential(true)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		client, err := proxmox.New(proxmox.Options{
			Host: endpoint.Host, Port: endpoint.APIPort(), TokenID: tokenID, Token: token,
			Fingerprint: endpoint.Fingerprint, CAFile: endpoint.CAFile,
			Insecure: endpoint.Insecure, Timeout: endpoint.TimeoutDuration(),
		})
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		vmid, err := strconv.Atoi(r.PathValue("vmid"))
		if err != nil {
			writeError(w, http.StatusBadRequest, "vmid must be a number")
			return
		}
		node, guestType := bodyString(r, "node"), bodyString(r, "type")
		if node == "" || guestType == "" {
			writeError(w, http.StatusBadRequest, "node and type are required: a guest is addressed explicitly, never guessed")
			return
		}
		if refused(w, proxmox.ValidateGuestAction(node, guestType, vmid, action)) {
			return
		}
		done := begin("proxmox_guest_"+string(action), map[string]any{"endpoint": endpoint.Name, "node": node, "type": guestType, "vmid": vmid})
		upid, err := client.ActOnGuest(context.Background(), node, guestType, vmid, action)
		done(err == nil)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, proxmox.GuestActionResult{
			Endpoint: endpoint.Name, Node: node, Type: guestType,
			VMID: vmid, Action: action, Status: proxmox.ActionAccepted, UPID: upid,
		})
	}
}
