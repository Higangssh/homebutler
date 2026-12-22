package server

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"path/filepath"

	"github.com/Higangssh/homebutler/internal/alerts"
	"github.com/Higangssh/homebutler/internal/backup"
	"github.com/Higangssh/homebutler/internal/capability"
	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/docker"
	"github.com/Higangssh/homebutler/internal/inventory"
	"github.com/Higangssh/homebutler/internal/ports"
	"github.com/Higangssh/homebutler/internal/proxmox"
	"github.com/Higangssh/homebutler/internal/remote"
	"github.com/Higangssh/homebutler/internal/system"
	"github.com/Higangssh/homebutler/internal/util"
	"github.com/Higangssh/homebutler/internal/wake"
	"github.com/Higangssh/homebutler/internal/watch"
)

//go:embed all:web_dist
var webFS embed.FS

// listPorts reads this machine's listeners. A variable so the route's tests
// decide what the read answers instead of depending on the machine running
// them having ss or lsof.
var listPorts = ports.List

// RemoteRunner executes a homebutler command on a remote server via SSH.
// Default implementation uses remote.Run.
type RemoteRunner func(srv *config.ServerConfig, args ...string) ([]byte, error)

// Server is the HTTP server for the homebutler web dashboard.
type Server struct {
	// cfg is replaced wholesale when a save reloads the file, while requests
	// are in flight reading it. The pointer swaps atomically and every handler
	// takes its own copy, so a reader either sees the config before the save
	// or the one after it, never a half-updated struct.
	cfg          atomic.Pointer[config.Config]
	host         string
	port         int
	demo         bool
	token        string
	version      string
	mux          *http.ServeMux
	registered   []string
	revisionKey  []byte
	remoteRunner RemoteRunner
	proxmoxMu    sync.RWMutex
	proxmoxCache map[string]proxmoxSnapshot
	serverMu     sync.RWMutex
	serverCache  map[string]serverSnapshot

	// loadedRevision is the revision of the file cfg was loaded from, when
	// that is known, so GET /api/config can tell a file edited by hand since.
	loadedRevision atomic.Pointer[config.Revision]

	// The demo's backup folder, held in memory so an archive created from the
	// dashboard is in the list that follows. See demo_backup.go.
	// backupJob is the backup create, drill or restore running now, if
	// any. See oneBackupJob.
	backupJobMu sync.Mutex
	backupJob   string

	demoBackupMu sync.Mutex
	demoBackups  []backup.ListEntry
	demoDrills   []backup.DrillRecord

	// restarts remembers which saves needed the watch service restarted.
	// See watch_restart.go.
	restarts restartLog
}

type proxmoxSnapshot struct {
	view      proxmox.DefaultView
	updatedAt time.Time
}

type proxmoxStatusResponse struct {
	proxmox.DefaultView
	Status                  string                          `json:"status"`
	UpdatedAt               *time.Time                      `json:"updated_at,omitempty"`
	FailureClass            proxmox.FailureClass            `json:"failure_class,omitempty"`
	Message                 string                          `json:"message,omitempty"`
	RefreshFailedCollectors []string                        `json:"refresh_failed_collectors,omitempty"`
	RefreshFailureClasses   map[string]proxmox.FailureClass `json:"refresh_failure_classes,omitempty"`
}

// New creates a new Server with the given config, host, port, and version.
func New(cfg *config.Config, host string, port int, demo ...bool) *Server {
	d := len(demo) > 0 && demo[0]
	if host == "" {
		host = "127.0.0.1"
	}
	s := &Server{host: host, port: port, demo: d, version: "dev", mux: http.NewServeMux(), remoteRunner: remote.Run, proxmoxCache: make(map[string]proxmoxSnapshot), serverCache: make(map[string]serverSnapshot)}
	s.cfg.Store(cfg)
	s.revisionKey = newRevisionKey()
	s.routes()
	return s
}

// config is the snapshot a request works from. Take it once at the top of a
// handler and use the local: calling it twice can straddle a save, and a
// response built from two different configs can disagree with itself.
func (s *Server) config() *config.Config {
	return s.cfg.Load()
}

// SetToken configures bearer token authentication for /api/* endpoints.
//
// The routes are rebuilt, because whether a write endpoint exists at all
// depends on there being a token and New runs before the caller sets one. A
// token arriving after the mux was built would otherwise leave every protected
// route unregistered on a dashboard that was started with one.
func (s *Server) SetToken(t string) {
	s.token = t
	s.mux = http.NewServeMux()
	s.routes()
}

// SetVersion sets the version string shown in the dashboard.
func (s *Server) SetVersion(v string) {
	s.version = v
}

// Handler returns the underlying http.Handler (for testing).
func (s *Server) Handler() http.Handler {
	return s.mux
}

// Run starts the HTTP server.
func (s *Server) Run() error {
	if ports.IsPublicBind(s.host) {
		bound := s.host
		if bound == "" {
			bound = "all interfaces"
		}
		fmt.Fprintf(os.Stderr, "⚠️  WARNING: binding to %s exposes the dashboard to all network interfaces.\n", bound)
		if s.token == "" {
			fmt.Fprintln(os.Stderr, "   Set web.token in the config, or HOMEBUTLER_TOKEN in a container, to require authentication.")
		}
	}

	addr := fmt.Sprintf("%s:%d", s.host, s.port)
	displayAddr := fmt.Sprintf("http://%s:%d", s.host, s.port)

	srv := &http.Server{
		Addr:    addr,
		Handler: s.mux,
	}

	serverErrors := make(chan error, 1)

	go func() {
		if s.demo {
			fmt.Printf("homebutler dashboard (DEMO MODE): %s\n", displayAddr)
		} else {
			fmt.Printf("homebutler dashboard: %s\n", displayAddr)
		}
		serverErrors <- srv.ListenAndServe()
	}()

	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, syscall.SIGINT, syscall.SIGTERM)
	// A terminal going away ended serve without a word. It is caught now so
	// that a restore that is running is waited for; see backup.WaitIdle.
	if !signal.Ignored(syscall.SIGHUP) {
		signal.Notify(shutdown, syscall.SIGHUP)
	}

	select {
	case err := <-serverErrors:
		if err != nil && strings.Contains(err.Error(), "address already in use") {
			return fmt.Errorf("port %d is already in use. Try a different port:\n  homebutler serve --port %d", s.port, s.port+1)
		}
		return err

	case sig := <-shutdown:
		log.Printf("\nReceived signal: %v. Starting graceful shutdown...\n", sig)

		// 5 second timeout to allow active connections to drain
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if err := srv.Shutdown(ctx); err != nil {
			srv.Close()
			return fmt.Errorf("could not stop server gracefully: %w", err)
		}
		log.Println("Server stopped")
	}

	return nil
}

// Routes reports every pattern this server registers, and whether reaching it
// costs a token.
//
// The mux cannot be asked what is in it, and the contract test needs to know:
// a route the dashboard or a documented widget depends on is part of what 1.0
// freezes, and half of them are registered here rather than declared in the
// capability registry. A second list written by hand would drift from this one
// — which is the whole failure being guarded against.
func (s *Server) Routes() []string {
	return append([]string(nil), s.registered...)
}

// record notes a pattern as it is registered, so Routes reflects what the mux
// actually has rather than what somebody remembered to add.
func (s *Server) record(pattern string, handler http.HandlerFunc) {
	s.registered = append(s.registered, pattern)
	s.mux.HandleFunc(pattern, handler)
}

// requireTier applies what a capability's tier asks the caller to bring, in
// the one place every capability route is registered. Doing it inside each
// handler would make it a thing fourteen handlers have to remember, and the
// fifteenth would not.
//
// The tiers are decided by whether doing something else undoes the action.
// docs/compatibility.md carries the table; internal/capability holds the
// vocabulary.
func requireTier(c capability.Capability, h http.HandlerFunc) http.HandlerFunc {
	switch c.HTTP.Protection {
	case capability.ProtectionTokenAndConfirm:
		return func(w http.ResponseWriter, r *http.Request) {
			if !confirmed(r) {
				writeError(w, http.StatusBadRequest,
					fmt.Sprintf("%s stops a running service: send confirm=true to say that is what you meant", c.Tool.Name))
				return
			}
			h(w, r)
		}
	case capability.ProtectionTokenAndName:
		return func(w http.ResponseWriter, r *http.Request) {
			target := tierTarget(c, r)
			if target == "" {
				writeError(w, http.StatusBadRequest,
					fmt.Sprintf("%s destroys data and the request does not say what it is about", c.Tool.Name))
				return
			}
			// The name typed back, not a flag: a click cannot say which thing
			// the operator meant to lose, and this one does not come back.
			if confirmName(r) != target {
				writeError(w, http.StatusBadRequest,
					fmt.Sprintf("%s cannot be undone: send confirm_name=%q to say that is the one you meant", c.Tool.Name, target))
				return
			}
			h(w, r)
		}
	default:
		return h
	}
}

// tierTarget is what the name has to match: the path value when the route
// names one, and the body's own field when it does not.
func tierTarget(c capability.Capability, r *http.Request) string {
	for _, key := range []string{"name", "app", "vmid"} {
		if v := r.PathValue(key); v != "" {
			return v
		}
	}
	// backup_restore names its target in the body rather than the path.
	return bodyString(r, "archive")
}

func (s *Server) routes() {
	s.registered = nil
	// api wraps handlers with CORS and optional bearer token auth.
	api := func(h http.HandlerFunc) http.HandlerFunc {
		return s.requireAuth(s.cors(h))
	}

	// The method and path of anything that is a capability come from the
	// registry rather than from this list, so an endpoint the dashboard can
	// reach is one the registry says it can reach. This file supplies the
	// implementation and nothing else; TestEveryExposedCapabilityHasAHandler
	// pins that the two sets match, in both modes.
	handlers := s.capabilityHandlers()
	for _, c := range capability.Registry {
		if !c.Exposed() {
			continue
		}
		// A capability that says it needs a token is not registered without
		// one. Answering "unauthorized" would leave the surface there to be
		// reached the moment that check was got wrong; a route that does not
		// exist cannot be.
		if c.HTTP.Protection != capability.ProtectionNone && s.token == "" {
			continue
		}
		if h, ok := handlers[c.Tool.Name]; ok {
			s.record(c.HTTP.Method+" "+c.HTTP.Path, api(requireTier(c, h)))
		}
	}

	// Endpoints that are not capabilities: they describe this server rather
	// than something homebutler can do to a machine, so the registry has
	// nothing to say about them.
	if s.demo {
		s.record("GET /api/wake", api(s.demoWake))
		s.record("GET /api/overview", api(s.demoOverview))
		s.record("GET /api/servers", api(s.demoServers))
		s.record("GET /api/servers/{name}/status", api(s.demoServerStatus))
		s.record("GET /api/config", api(s.demoConfig))
		s.record("GET /api/watch/incidents/{id}", api(s.demoWatchIncident))
		s.record("GET /api/report", api(s.demoReport))
		s.record("GET /api/backup/drills/latest", api(s.demoBackupLatestDrill))
	} else {
		s.record("GET /api/wake", api(s.handleWakeList))
		s.record("GET /api/overview", api(s.handleOverview))
		s.record("GET /api/servers", api(s.handleServers))
		s.record("GET /api/servers/{name}/status", api(s.handleServerStatus))
		s.record("GET /api/config", api(s.handleConfig))
		s.record("GET /api/watch/incidents/{id}", api(s.handleWatchIncident))
		s.record("GET /api/report", api(s.handleReport))
		s.record("GET /api/backup/drills/latest", api(s.handleBackupLatestDrill))
	}
	// Write endpoints exist only when a token does. Registering them behind a
	// check that says "unauthorized" would still be a write surface on an
	// unauthenticated dashboard the moment that check was got wrong; a route
	// that was never registered cannot be reached by getting anything wrong.
	// #154 decided this: a read-only dashboard on 127.0.0.1 without a token is
	// defensible, and the same page able to rewrite the config is not.
	if s.token != "" {
		if s.demo {
			s.record("PUT /api/config/alerts", api(s.demoSaveAlerts))
			s.record("PUT /api/config/watch", api(s.demoSaveWatch))
			s.record("PUT /api/config/notify", api(s.demoSaveNotify))
			s.record("PUT /api/config/alert-rules", api(s.demoSaveAlertRules))
			s.record("PUT /api/config/wake", api(s.demoSaveWake))
			s.record("PUT /api/config/backup", api(s.demoSaveBackup))
			s.record("PUT /api/config/doctor", api(s.demoSaveDoctor))
			s.record("PUT /api/config/servers", api(s.demoSaveServers))
			s.record("PUT /api/config/chat", api(s.demoSaveChat))
			s.record("PUT /api/config/proxmox", api(s.demoSaveProxmox))
		} else {
			s.record("PUT /api/config/alerts", api(s.handleSaveAlerts))
			s.record("PUT /api/config/watch", api(s.handleSaveWatch))
			s.record("PUT /api/config/notify", api(s.handleSaveNotify))
			s.record("PUT /api/config/alert-rules", api(s.handleSaveAlertRules))
			s.record("PUT /api/config/wake", api(s.handleSaveWake))
			s.record("PUT /api/config/backup", api(s.handleSaveBackup))
			s.record("PUT /api/config/doctor", api(s.handleSaveDoctor))
			s.record("PUT /api/config/servers", api(s.handleSaveServers))
			s.record("PUT /api/config/chat", api(s.handleSaveChat))
			s.record("PUT /api/config/proxmox", api(s.handleSaveProxmox))
		}
	}

	s.record("GET /api/proxmox/endpoints", api(s.handleProxmoxEndpoints))
	s.record("GET /api/capabilities", api(s.handleCapabilities))
	s.record("GET /api/version", api(s.handleVersion))
	s.record("OPTIONS /api/", s.handleOptions)

	// An /api/ path that matched nothing is a missing endpoint, and saying so
	// is the whole point of not registering the write routes without a token:
	// falling through to the single-page app answered 200 with HTML, which a
	// caller cannot tell from a working endpoint until it tries to parse it.
	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such endpoint")
	})

	// Serve frontend static files
	s.mux.Handle("/", frontendHandler(webFS))
}

// capabilityHandlers maps a capability to what answers for it here. Demo mode
// answers the same paths from fixed data, which is what makes the end-to-end
// suite deterministic, so the split is over handlers rather than over routes.
func (s *Server) capabilityHandlers() map[string]http.HandlerFunc {
	if s.demo {
		return map[string]http.HandlerFunc{
			"system_status":          s.demoStatus,
			"docker_list":            s.demoDocker,
			"docker_stats":           s.demoDockerStats,
			"processes":              s.demoProcesses,
			"alerts":                 s.demoAlerts,
			"open_ports":             s.demoPorts,
			"wake":                   s.demoWakeSend,
			"proxmox_status":         s.handleProxmoxStatus,
			"watch_list":             s.demoWatch,
			"watch_history":          s.demoWatchIncidents,
			"notify_test":            s.demoNotifyTest,
			"report":                 s.demoReportSnapshot,
			"doctor":                 s.demoDoctor,
			"docker_restart":         s.demoDockerRestart,
			"docker_stop":            s.demoDockerStop,
			"backup_create":          s.oneBackupJob("a backup", s.demoBackupCreate),
			"backup_drill":           s.oneBackupJob("a drill", s.demoBackupDrill),
			"backup_restore":         s.oneBackupJob("a restore", s.demoBackupRestore),
			"install_app":            s.demoInstallApp,
			"install_uninstall":      s.demoInstallUninstall,
			"install_purge":          s.demoInstallPurge,
			"watch_add":              s.demoWatchAdd,
			"watch_remove":           s.demoWatchRemove,
			"watch_check":            s.demoWatchCheck,
			"proxmox_guest_start":    s.demoGuestAction("start"),
			"proxmox_guest_reboot":   s.demoGuestAction("reboot"),
			"proxmox_guest_shutdown": s.demoGuestAction("shutdown"),
			"backup_list":            s.demoBackupList,
			"install_list":           s.demoInstallList,
			"install_status":         s.demoInstallStatus,
			"proxmox_guests":         s.demoProxmoxGuests,
		}
	}
	return map[string]http.HandlerFunc{
		"system_status":          s.handleStatus,
		"docker_list":            s.handleDocker,
		"docker_stats":           s.handleDockerStats,
		"processes":              s.handleProcesses,
		"alerts":                 s.handleAlerts,
		"open_ports":             s.handlePorts,
		"wake":                   s.handleWakeSend,
		"proxmox_status":         s.handleProxmoxStatus,
		"watch_list":             s.handleWatch,
		"watch_history":          s.handleWatchIncidents,
		"notify_test":            s.handleNotifyTest,
		"report":                 s.handleReportSnapshot,
		"docker_restart":         s.handleDockerRestart,
		"docker_stop":            s.handleDockerStop,
		"backup_create":          s.oneBackupJob("a backup", s.handleBackupCreate),
		"backup_drill":           s.oneBackupJob("a drill", s.handleBackupDrill),
		"backup_restore":         s.oneBackupJob("a restore", s.handleBackupRestore),
		"install_app":            s.handleInstallApp,
		"install_uninstall":      s.handleInstallUninstall,
		"install_purge":          s.handleInstallPurge,
		"watch_add":              s.handleWatchAdd,
		"watch_remove":           s.handleWatchRemove,
		"watch_check":            s.handleWatchCheck,
		"proxmox_guest_start":    s.proxmoxGuestAction(proxmox.GuestActionStart),
		"proxmox_guest_reboot":   s.proxmoxGuestAction(proxmox.GuestActionReboot),
		"proxmox_guest_shutdown": s.proxmoxGuestAction(proxmox.GuestActionShutdown),
		"doctor":                 s.handleDoctor,
		"backup_list":            s.handleBackupList,
		"install_list":           s.handleInstallList,
		"install_status":         s.handleInstallStatus,
		"proxmox_guests":         s.handleProxmoxGuests,
	}
}

// capabilityInfo is one row of what homebutler can do, as the dashboard needs
// to know it: what it is called, what it costs to call, what it can be pointed
// at, and whether this interface can reach it at all.
type capabilityInfo struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Risk        string   `json:"risk"`
	Targets     []string `json:"targets"`
	Method      string   `json:"method,omitempty"`
	Path        string   `json:"path,omitempty"`
	Absent      string   `json:"absent,omitempty"`
}

// handleCapabilities answers what homebutler can do and how much of it this
// interface reaches. The absent half is the point: MCP has forty tools and the
// dashboard reaches ten, and until now nothing said so.
func (s *Server) handleCapabilities(w http.ResponseWriter, r *http.Request) {
	out := make([]capabilityInfo, 0, len(capability.Registry))
	for _, c := range capability.Registry {
		targets := make([]string, 0, len(c.Targets))
		for _, t := range c.Targets {
			targets = append(targets, string(t))
		}
		out = append(out, capabilityInfo{
			Name:        c.Tool.Name,
			Description: c.Tool.Description,
			Risk:        string(c.Risk),
			Targets:     targets,
			Method:      c.HTTP.Method,
			Path:        c.HTTP.Path,
			Absent:      c.HTTP.Absent,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	writeJSON(w, out)
}

func (s *Server) cors(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			allowed := fmt.Sprintf("http://%s:%d", s.host, s.port)
			if origin == allowed || origin == fmt.Sprintf("http://localhost:%d", s.port) || origin == fmt.Sprintf("http://127.0.0.1:%d", s.port) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			}
		}
		next(w, r)
	}
}

// requireAuth wraps a handler and enforces bearer token authentication
// on /api/* paths when a token is configured.
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.token != "" && strings.HasPrefix(r.URL.Path, "/api/") {
			auth := r.Header.Get("Authorization")
			expected := "Bearer " + s.token
			if len(auth) != len(expected) || subtle.ConstantTimeCompare([]byte(auth), []byte(expected)) != 1 {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
		}
		next(w, r)
	}
}

// isRemoteRequest checks the ?server query param and returns the server config if it's a remote server.
// Returns (nil, false) if no server param, server is local, or server not found.
func (s *Server) isRemoteRequest(r *http.Request) (*config.ServerConfig, bool) {
	name := r.URL.Query().Get("server")
	if name == "" {
		return nil, false
	}
	srv := s.config().FindServer(name)
	if srv == nil || srv.Local {
		return nil, false
	}
	return srv, true
}

// forwardRemote runs a homebutler subcommand on a remote server via SSH and writes the JSON response.
func (s *Server) forwardRemote(w http.ResponseWriter, srv *config.ServerConfig, args ...string) {
	out, err := s.remoteRunner(srv, args...)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	var raw json.RawMessage
	if err := json.Unmarshal(out, &raw); err != nil {
		writeError(w, http.StatusBadGateway, "invalid response from remote server")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(out)
}

func (s *Server) handleOptions(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if origin != "" {
		allowed := fmt.Sprintf("http://%s:%d", s.host, s.port)
		if origin == allowed || origin == fmt.Sprintf("http://localhost:%d", s.port) || origin == fmt.Sprintf("http://127.0.0.1:%d", s.port) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// refuseInContainer answers a request about the machine this binary runs on
// when that machine is a container, and reports whether it did. Every route
// that reads this machine — with no server named, or naming one marked
// local: true — asks it first, so the refusal is the same 501 and the same
// sentence whichever route a caller took. The container's own /proc and
// sockets are a convincing answer about the wrong machine.
//
// The docker routes do not ask: with the host's socket mounted they reach the
// host's daemon, which is the machine somebody meant.
func refuseInContainer(w http.ResponseWriter) bool {
	if !system.InContainer() {
		return false
	}
	writeError(w, http.StatusNotImplemented, system.ContainerCannotSeeHost)
	return true
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if srv, ok := s.isRemoteRequest(r); ok {
		s.forwardRemote(w, srv, "status", "--json")
		return
	}
	if refuseInContainer(w) {
		return
	}
	info, err := system.Status()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, system.Document(info))
}

func (s *Server) handleDocker(w http.ResponseWriter, r *http.Request) {
	if srv, ok := s.isRemoteRequest(r); ok {
		out, err := s.remoteRunner(srv, "docker", "list", "--json")
		if err != nil {
			writeJSON(w, map[string]any{
				"available":  false,
				"message":    err.Error(),
				"containers": []any{},
			})
			return
		}
		var containers json.RawMessage
		if err := json.Unmarshal(out, &containers); err != nil {
			writeJSON(w, map[string]any{
				"available":  false,
				"message":    "invalid response from remote server",
				"containers": []any{},
			})
			return
		}
		writeJSON(w, map[string]any{
			"available":  true,
			"containers": containers,
		})
		return
	}
	containers, err := docker.List()
	if err != nil {
		// Return empty list with unavailable status instead of raw error
		writeJSON(w, map[string]any{
			"available":  false,
			"message":    "Docker is not available",
			"containers": []any{},
		})
		return
	}
	writeJSON(w, map[string]any{
		"available":  true,
		"containers": containers,
	})
}

func (s *Server) handleDockerStats(w http.ResponseWriter, r *http.Request) {
	if srv, ok := s.isRemoteRequest(r); ok {
		out, err := s.remoteRunner(srv, "docker", "stats", "--json")
		if err != nil {
			writeJSON(w, map[string]any{
				"available": false,
				"message":   err.Error(),
				"stats":     []any{},
			})
			return
		}
		var stats json.RawMessage
		if err := json.Unmarshal(out, &stats); err != nil {
			writeJSON(w, map[string]any{
				"available": false,
				"message":   "invalid response from remote server",
				"stats":     []any{},
			})
			return
		}
		writeJSON(w, map[string]any{
			"available": true,
			"stats":     stats,
		})
		return
	}
	stats, err := docker.Stats()
	if err != nil {
		writeJSON(w, map[string]any{
			"available": false,
			"message":   "Docker is not available",
			"stats":     []any{},
		})
		return
	}
	writeJSON(w, map[string]any{
		"available": true,
		"stats":     stats,
	})
}

func (s *Server) handleProcesses(w http.ResponseWriter, r *http.Request) {
	if srv, ok := s.isRemoteRequest(r); ok {
		s.forwardRemoteAs(w, srv, remoteProcessList, "processes", "--json")
		return
	}
	if refuseInContainer(w) {
		return
	}
	procs, err := system.TopProcesses(10)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, procs)
}

func (s *Server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	if srv, ok := s.isRemoteRequest(r); ok {
		s.forwardRemote(w, srv, "alerts", "--json")
		return
	}
	if refuseInContainer(w) {
		return
	}
	result, err := alerts.Check(&s.config().Alerts)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, result)
}

func (s *Server) handlePorts(w http.ResponseWriter, r *http.Request) {
	if srv, ok := s.isRemoteRequest(r); ok {
		s.forwardRemoteAs(w, srv, remotePortsResult, "ports", "--json")
		return
	}
	if refuseInContainer(w) {
		return
	}
	openPorts, err := listPorts()
	if err != nil {
		// An empty list here read as "nothing is listening", on a machine
		// where nothing had been looked at: Windows, or a Linux host without
		// ss. /api/processes already answers a failed read this way.
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// The same correlation report makes, so the dashboard does not call a port
	// anonymous that the Report tab names two panels away.
	if containers, dockerErr := docker.List(); dockerErr == nil {
		openPorts.Ports = inventory.AttributePorts(openPorts.Ports, containers)
	}
	writeJSON(w, openPorts)
}

func (s *Server) handleWakeList(w http.ResponseWriter, r *http.Request) {
	cfg := s.config()
	targets := make([]map[string]string, len(cfg.Wake))
	for i, t := range cfg.Wake {
		targets[i] = map[string]string{
			"name": t.Name,
			"mac":  t.MAC,
		}
	}
	writeJSON(w, targets)
}

func (s *Server) handleWakeSend(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	target := s.config().FindWakeTarget(name)
	if target == nil {
		writeError(w, http.StatusNotFound, fmt.Sprintf("wake target %q not found", name))
		return
	}

	broadcast := target.Broadcast
	if broadcast == "" {
		broadcast = "255.255.255.255"
	}

	if refused(w, wake.CheckMAC(target.MAC)) {
		return
	}
	done := begin("wake", map[string]any{"target": name, "broadcast": broadcast})
	result, err := wake.Send(target.MAC, broadcast)
	done(err == nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, result)
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	cfg, revision, loadError := s.configForEditing()
	servers := make([]map[string]any, len(cfg.Servers))
	for i, srv := range cfg.Servers {
		auth := srv.AuthMode
		if auth == "" {
			auth = "key"
		}
		key := ""
		if srv.KeyFile != "" {
			key = filepath.Base(srv.KeyFile)
		}
		// Whether a password is set, never a stand-in for one. "••••••" is a
		// value shaped like a credential, and a caller sending it back would
		// write the bullets into the file as the password.
		hasPassword := srv.Password != ""
		servers[i] = map[string]any{
			"name":         srv.Name,
			"host":         srv.Host,
			"local":        srv.Local,
			"user":         srv.User,
			"port":         srv.Port,
			"auth":         auth,
			"key":          key,
			"password_set": hasPassword,
		}
	}

	wakeTargets := make([]map[string]string, len(cfg.Wake))
	for i, t := range cfg.Wake {
		wakeTargets[i] = map[string]string{
			"name":      t.Name,
			"mac":       t.MAC,
			"broadcast": t.Broadcast,
		}
	}

	cfgPath := cfg.Path
	if cfgPath == "" {
		cfgPath = "(defaults)"
	}

	editable := s.token != ""

	// Proxmox endpoints, as a form needs them: the token ids are not secret —
	// they name a user, not a credential — and whether each token is set is a
	// flag, never the token. An endpoint that keeps its token in a file says
	// so, because that is the one the dashboard cannot change the address of.
	endpoints := make([]map[string]any, len(cfg.Proxmox))
	for i, endpoint := range cfg.Proxmox {
		endpoints[i] = map[string]any{
			"name":                 endpoint.Name,
			"host":                 endpoint.Host,
			"port":                 endpoint.Port,
			"token_id":             endpoint.TokenID,
			"token_set":            endpoint.Token != "" || endpoint.TokenFile != "",
			"token_in_file":        endpoint.TokenFile != "",
			"action_token_id":      endpoint.ActionTokenID,
			"action_token_set":     endpoint.ActionToken != "" || endpoint.ActionTokenFile != "",
			"action_token_in_file": endpoint.ActionTokenFile != "",
			"fingerprint":          endpoint.Fingerprint,
			"ca_file":              endpoint.CAFile,
			"insecure":             endpoint.Insecure,
			"timeout":              endpoint.Timeout,
		}
	}

	body := map[string]any{
		"path":    cfgPath,
		"servers": servers,
		"proxmox": endpoints,
		"backup":  backupSettingsOf(cfg),
		"doctor":  doctorSettingsOf(cfg),
		"alerts": map[string]any{
			"cpu":    cfg.Alerts.CPU,
			"memory": cfg.Alerts.Memory,
			"disk":   cfg.Alerts.Disk,
			// sustain is as written; empty means one minute.
			"ignore":  nonNil(cfg.Alerts.Ignore),
			"sustain": cfg.Alerts.Sustain,
		},
		"alert_rules": alertRulesOf(cfg),
		"watch":       watchSettingsOf(cfg),
		"wake":        wakeTargets,
		"notify":      s.notifySettings(cfg),
		"chat":        chatSettingsOf(cfg),
		// Whether this dashboard can write at all, so the UI offers editing
		// only where it exists rather than offering it and failing.
		"editable":          editable,
		"transport_warning": s.transportWarning(),
		"restart_pending":   s.restartPending(cfg.Path),
	}

	// The revision this page was built from comes back with a save, so an edit
	// made in an editor meanwhile is not silently overwritten. A dashboard
	// that cannot write has nothing to send it back with, so it does not get
	// one — a digest of the file is not something to hand out for no reason.
	if editable && revision != "" {
		body["revision"] = revision
	}
	// Why there is no revision, when the file is there but does not load as
	// it stands. The page shows the settings read-only with this sentence
	// rather than offering a save that cannot be made.
	if editable && loadError != "" {
		body["load_error"] = loadError
	}

	writeJSON(w, body)
}

// configForEditing is the config GET /api/config answers with, and the
// revision that describes it.
//
// The two have to be of the same file. serve holds the config it loaded at
// start (or after its own last save), while the revision is read from disk;
// a file edited by hand in between used to come back as the old values with
// the new revision, so the page's next save went through the staleness check
// and wrote its old view over the hand edit. When the file has moved on, it
// is read again here, under the same lock a save takes.
//
// A file that cannot be loaded as it stands (broken YAML mid-edit, open
// permissions, an editor's empty moment between truncating and writing) gets
// no revision, and loadError says why: the page shows what serve last loaded,
// read-only, and cannot save over a file it has not seen.
func (s *Server) configForEditing() (cfg *config.Config, revision, loadError string) {
	cfg = s.config()
	if s.token == "" || cfg.Path == "" {
		return cfg, "", ""
	}

	saveMu.Lock()
	defer saveMu.Unlock()

	cfg = s.config()
	// The cheap check first: the file is still the bytes cfg came from.
	if current, err := config.ReadRevision(cfg.Path); err == nil && current.Exists() {
		if loaded := s.loadedRevision.Load(); loaded != nil && *loaded == current {
			return cfg, s.revisionToken(current), ""
		}
	}

	// Values and revision from one read of the file, so they cannot be of
	// two different versions of it.
	fresh, rev, err := config.LoadWithRevision(cfg.Path)
	if errors.Is(err, fs.ErrNotExist) {
		// Deleted while serve runs: there is no file to save to, which the
		// page says in its own words, not as a file that fails to load.
		return cfg, "", ""
	}
	if err != nil {
		return cfg, "", config.DescribeLoadError(err)
	}
	fresh.Source = cfg.Source
	s.cfg.Store(fresh)
	s.loadedRevision.Store(&rev)
	return fresh, s.revisionToken(rev), ""
}

// watchService is what doctor checks and the dashboard now shows: whether a
// unit exists to poll the watch list. Installed is about the file, not whether
// the supervisor has it running.
//
// Running and Since are what the supervisor says, and null when it was not
// asked (nothing installed) or could not say: Windows, a systemd too old to
// answer, or a launchd agent whose start time the kernel did not give. Since is only
// set while the service is running.
type watchService struct {
	Installed bool       `json:"installed"`
	Unit      string     `json:"unit,omitempty"`
	Running   *bool      `json:"running"`
	Since     *time.Time `json:"since"`
}

// watchRetention says how full the incident directory is. Max is 0 when
// history was made unlimited on purpose, which is a choice rather than a
// state to warn about.
type watchRetention struct {
	Kept int `json:"kept"`
	Max  int `json:"max"`
}

type watchOverview struct {
	Targets   []watch.Target `json:"targets"`
	Service   watchService   `json:"service"`
	Retention watchRetention `json:"retention"`
}

// handleWatch answers what is being watched, whether anything is installed to
// poll it, and how much history is being kept. The three are one request
// because a target list is misleading on its own: entries with no service is
// the state where every other monitoring feature is silent.
func (s *Server) handleWatch(w http.ResponseWriter, r *http.Request) {
	dir, err := watch.WatchDir()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	targets, err := watch.LoadTargets(dir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if targets == nil {
		targets = []watch.Target{}
	}

	svc := watchServiceState()

	// A directory that cannot be listed is reported as no incidents kept
	// rather than failing the whole view: the target list is the part that
	// answers "is anything watched at all".
	kept, _ := watch.CountIncidents(dir)

	writeJSON(w, watchOverview{
		Targets: targets,
		Service: svc,
		Retention: watchRetention{
			Kept: kept,
			Max:  s.config().Watch.Retention.MaxIncidents,
		},
	})
}

// handleWatchIncidents lists recorded incidents, newest first, without logs.
// Every incident carries two hundred lines of captured output, so the list
// stays cheap and a single incident is fetched whole when one is opened.
func (s *Server) handleWatchIncidents(w http.ResponseWriter, r *http.Request) {
	dir, err := watch.WatchDir()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	limit := 25
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}

	incidents, err := watch.History(dir, watch.HistoryOptions{
		Limit:     limit,
		Container: r.URL.Query().Get("container"),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if incidents == nil {
		incidents = []watch.Incident{}
	}
	writeJSON(w, incidents)
}

// handleWatchIncident returns one incident with the logs captured around it.
// The pre-restart logs are the reason watch takes them before the container
// dies rather than reading them afterwards, so they are the point of opening
// an incident at all.
func (s *Server) handleWatchIncident(w http.ResponseWriter, r *http.Request) {
	dir, err := watch.WatchDir()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	incident, err := watch.LoadIncident(dir, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, incident)
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]string{"version": s.version})
}

type proxmoxEndpointInfo struct {
	Name string `json:"name"`
}

func (s *Server) handleProxmoxEndpoints(w http.ResponseWriter, _ *http.Request) {
	cfg := s.config()
	endpoints := make([]proxmoxEndpointInfo, 0, len(cfg.Proxmox))
	if !s.demo {
		for _, endpoint := range cfg.Proxmox {
			endpoints = append(endpoints, proxmoxEndpointInfo{Name: endpoint.Name})
		}
	}
	writeJSON(w, endpoints)
}

func (s *Server) handleProxmoxStatus(w http.ResponseWriter, r *http.Request) {
	if s.demo {
		writeError(w, http.StatusNotFound, "no Proxmox endpoints configured in demo mode")
		return
	}

	endpoint, err := s.config().SelectProxmox(r.URL.Query().Get("endpoint"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	tokenID, token, err := endpoint.ResolveCredential(false)
	if err != nil {
		log.Print(err)
		s.writeProxmoxFailure(w, endpoint.Name, proxmox.Classify(err), nil, nil)
		return
	}
	client, err := proxmox.New(proxmox.Options{
		Host: endpoint.Host, Port: endpoint.APIPort(), TokenID: tokenID, Token: token,
		Fingerprint: endpoint.Fingerprint, CAFile: endpoint.CAFile, Insecure: endpoint.Insecure, Timeout: endpoint.TimeoutDuration(),
	})
	if err != nil {
		log.Printf("configure Proxmox endpoint %q: %v", endpoint.Name, err)
		s.writeProxmoxFailure(w, endpoint.Name, proxmox.Classify(err), nil, nil)
		return
	}
	view, err := client.DefaultView(r.Context())
	if err != nil {
		s.writeProxmoxFailure(w, endpoint.Name, proxmox.Classify(err), nil, nil)
		return
	}
	class := proxmox.Classify(view.FirstErr)
	if view.CollectorFailed(proxmox.CollectorVersion) && view.CollectorFailed(proxmox.CollectorCluster) && view.CollectorFailed(proxmox.CollectorResources) {
		s.writeProxmoxFailure(w, endpoint.Name, class, view.Failed, view.FailureClasses)
		return
	}

	updatedAt := time.Now().UTC()
	status := "current"
	if len(view.Failed) > 0 {
		status = "partially_readable"
	}
	s.proxmoxMu.Lock()
	s.proxmoxCache[endpoint.Name] = proxmoxSnapshot{view: view, updatedAt: updatedAt}
	s.proxmoxMu.Unlock()
	writeJSON(w, proxmoxStatusResponse{DefaultView: view, Status: status, UpdatedAt: &updatedAt, FailureClass: class})
}

func (s *Server) writeProxmoxFailure(w http.ResponseWriter, endpoint string, class proxmox.FailureClass, failed []string, failureClasses map[string]proxmox.FailureClass) {
	message := ""
	if class == "" {
		message = "Proxmox status is unavailable"
	}
	s.proxmoxMu.RLock()
	snapshot, ok := s.proxmoxCache[endpoint]
	s.proxmoxMu.RUnlock()
	if ok {
		writeJSON(w, proxmoxStatusResponse{DefaultView: snapshot.view, Status: "stale", UpdatedAt: &snapshot.updatedAt, FailureClass: class, Message: message, RefreshFailedCollectors: failed, RefreshFailureClasses: failureClasses})
		return
	}
	writeJSON(w, proxmoxStatusResponse{DefaultView: proxmox.DefaultView{Failed: failed, FailureClasses: failureClasses}, Status: "unavailable", FailureClass: class, Message: message})
}

// serverInfo is a safe subset of config.ServerConfig for the API response.
type serverInfo struct {
	Name  string `json:"name"`
	Host  string `json:"host"`
	Local bool   `json:"local"`
	// Visible is false for a local server when homebutler runs in a
	// container, which cannot see the machine it is on. The dashboard reads
	// it to pick a server it can show, rather than opening on one whose every
	// card is the same refusal.
	Visible bool `json:"visible"`
}

func (s *Server) handleServers(w http.ResponseWriter, r *http.Request) {
	cfg := s.config()
	inContainer := system.InContainer()
	servers := make([]serverInfo, len(cfg.Servers))
	for i, srv := range cfg.Servers {
		servers[i] = serverInfo{
			Name:    srv.Name,
			Host:    srv.Host,
			Local:   srv.Local,
			Visible: !srv.Local || !inContainer,
		}
	}
	writeJSON(w, servers)
}

func (s *Server) handleServerStatus(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	srv := s.config().FindServer(name)
	if srv == nil {
		writeError(w, http.StatusNotFound, fmt.Sprintf("server %q not found", name))
		return
	}

	if srv.Local {
		if refuseInContainer(w) {
			return
		}
		info, err := system.Status()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, system.Document(info))
		return
	}

	// Run remotely via SSH. The error is not passed through: remote failures
	// name the address, the config file, ~/.ssh/known_hosts and whatever the
	// far side printed, which is right for a terminal and wrong for a browser.
	// What crosses is the class and the sentence that goes with it.
	out, err := s.remoteRunner(srv, "status", "--json")
	if err != nil {
		log.Print(err)
		writeError(w, http.StatusBadGateway, remote.Describe(remote.Classify(err)))
		return
	}

	// Validate it's JSON before forwarding
	var raw json.RawMessage
	if err := json.Unmarshal(out, &raw); err != nil {
		writeError(w, http.StatusBadGateway, "invalid response from remote server")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Write(out)
}

// frontendHandler serves the dashboard embedded under web_dist in web. A binary
// built without the dashboard still embeds the tracked .gitkeep, so "built"
// means index.html is present, not that the directory has entries.
func frontendHandler(web fs.FS) http.Handler {
	sub, err := fs.Sub(web, "web_dist")
	if err == nil {
		_, err = fs.Stat(sub, "index.html")
	}
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(fallbackHTML))
		})
	}

	fileServer := http.FileServer(http.FS(sub))

	// SPA fallback: serve index.html for paths that don't match a file
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/" {
			fileServer.ServeHTTP(w, r)
			return
		}

		// Try to open the file; if it doesn't exist, serve index.html
		if !strings.HasPrefix(path, "/api/") {
			f, err := sub.Open(strings.TrimPrefix(path, "/"))
			if err != nil {
				r.URL.Path = "/"
				fileServer.ServeHTTP(w, r)
				return
			}
			f.Close()
		}
		fileServer.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(util.EmptyLists(data)); err != nil {
		log.Printf("json encode error: %v", err)
	}
}

func writeError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

const fallbackHTML = `<!DOCTYPE html>
<html>
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>homebutler</title></head>
<body style="background:#0d1117;color:#c9d1d9;font-family:monospace;display:flex;justify-content:center;align-items:center;min-height:100vh;margin:0;padding:0 16px;box-sizing:border-box">
<div style="text-align:center;min-width:0;max-width:100%">
<h1 style="color:#58a6ff">homebutler</h1>
<p>This binary was built without the web dashboard.</p>
<p>Installed with <code>go install</code>? The <a href="https://github.com/Higangssh/homebutler/releases" style="color:#58a6ff">release binaries</a> ship it:</p>
<pre style="background:#161b22;padding:1em;border-radius:6px;overflow-x:auto;text-align:left">curl -fsSL https://raw.githubusercontent.com/Higangssh/homebutler/main/install.sh | sh</pre>
<p>Building from a checkout? Compile the dashboard in and rebuild:</p>
<pre style="background:#161b22;padding:1em;border-radius:6px;overflow-x:auto">make build-all</pre>
</div>
</body>
</html>`
