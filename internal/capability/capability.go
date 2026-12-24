// Package capability is what homebutler can do, described once.
//
// It was private to internal/mcp, which made the MCP tool list the only place
// the answer existed: the dashboard had eleven hand-registered endpoints and no
// way to know it was missing the other twenty-nine. Risk and targets are not
// protocol details — risk is what decides whether an operation needs a token
// and a confirmation, and targets is what decides which selector applies — so
// they belong to homebutler rather than to one of its interfaces.
package capability

import "sort"

// Definition is what a capability is called, what it does, and what it takes.
// The json tags are the MCP tools/list shape and must not drift: a client reads
// them to decide how to call the tool.
type Definition struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema Schema `json:"inputSchema"`
	// Annotations are filled in by Capability.Definition from the class and,
	// for a write, from Erases. A registry entry leaves this nil.
	Annotations *ToolAnnotations `json:"annotations,omitempty"`
}

// ToolAnnotations are the MCP tool hints, as the 2025-03-26 revision added them
// and every later one keeps them. A client may use them in its own approval
// prompt, for example to ask before a destructive call. They are hints: a
// client may ignore them, and --max-risk is what this server enforces.
//
// Both are always sent. The spec defines destructiveHint only when
// readOnlyHint is false, but a client that reads destructiveHint without
// checking readOnlyHint first would otherwise see the default, true, on every
// read.
//
// Two hints are left out on purpose, so a client reads the spec's default.
// idempotentHint (default false) is not true of every tool in any class:
// docker_restart restarts again and backup_create writes another archive,
// while docker_stop on a stopped container does nothing more. openWorldHint
// (default true) is about what a tool talks to, not what it may change:
// network_scan pings the whole subnet and notify_test posts to a chat service,
// and getting it right is a per-tool decision nobody has made yet.
type ToolAnnotations struct {
	ReadOnlyHint    bool `json:"readOnlyHint"`
	DestructiveHint bool `json:"destructiveHint"`
}

// Erasure is a write's answer to whether one call can delete or overwrite
// something that was already there. The class cannot answer it: write holds
// docker_restart, which loses nothing, and install_uninstall, which removes an
// app's containers. A hint taken from the class alone told a client the second
// was safer than docker_stop.
//
// Every write states one, and TestEveryWriteSaysWhetherItErases fails on one
// that does not. A read and a destructive tool leave it empty: neither class
// has a second answer.
type Erasure string

const (
	// Adds something, or changes something that returns to how it was without
	// anyone acting. Nothing that was there before is gone after the call.
	ErasesNothing Erasure = "nothing"
	// Can delete or overwrite something that was there before, including
	// housekeeping such as a retention cap pruning old records.
	ErasesSomething Erasure = "something"
)

type Schema struct {
	Type       string              `json:"type"`
	Properties map[string]Property `json:"properties,omitempty"`
	Required   []string            `json:"required,omitempty"`
}

type Property struct {
	Type        string   `json:"type"`
	Description string   `json:"description,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Minimum     *float64 `json:"minimum,omitempty"`
	Maximum     *float64 `json:"maximum,omitempty"`
	// Items is what an array holds. A JSON Schema array without it says
	// nothing about its contents, and a client generating a call from the
	// schema has to guess.
	Items *Property `json:"items,omitempty"`
}

type Risk string

const (
	RiskRead        Risk = "read"
	RiskWrite       Risk = "write"
	RiskDestructive Risk = "destructive"
)

// Risks is every class, least to most dangerous. It is the list --max-risk
// ranks against and the list annotations are checked against, so a class
// added to one is added to both. TestEveryRiskClassHasAnnotations fails when a
// class here has no hints, or a registry entry uses a class not here.
func Risks() []Risk {
	return []Risk{RiskRead, RiskWrite, RiskDestructive}
}

// TargetKind is what a tool can be pointed at. A bool could only ask "is this a
// named SSH server from servers:", which is the only kind of target homebutler
// has had so far. An API-backed target has no agent on the far side and a
// different way of being addressed, so the question has to be open-ended before
// 1.0 freezes the answer.
type TargetKind string

const (
	TargetLocal   TargetKind = "local"   // this machine; no target argument
	TargetServer  TargetKind = "server"  // a named SSH server from servers:
	TargetProxmox TargetKind = "proxmox" // a named endpoint from proxmox:
)

// HTTP is how a capability is reached from the dashboard, or why it is not.
//
// Every capability carries one, because the failure this field exists to
// prevent is silent: a tool added to the registry appears in MCP immediately
// and in the browser never, and nothing said which of those was intended. An
// absent exposure has to name its reason, and Exposed is what the server
// registers routes from rather than a second list kept alongside this one.
type HTTP struct {
	Method string // GET or POST; empty when the dashboard cannot reach it
	Path   string
	Absent string // why not, when Method is empty
	// Protection is what a caller has to bring. It is recorded rather than
	// inferred from Risk so that exposing something and deciding how it is
	// guarded are the same edit, and so a mismatch between the two is a test
	// failure rather than a judgement nobody wrote down.
	Protection Protection
	// Target names the tool a caller gets this route's target from, for a
	// route that acts on something it has to be told the name of.
	//
	// An endpoint that takes an identifier, with no endpoint that produces
	// one, is half an API: the caller has to find that value somewhere other
	// than here, and for anyone who is not our own dashboard there is nowhere
	// else. It is recorded rather than worked out from the path because an
	// identifier is not always in the path — backup_restore takes the archive
	// name in the body — and a rule that can only see paths would pass the
	// case it exists for.
	//
	// TestARouteThatTakesATargetCanFindOne holds it.
	Target string
}

// TargetFromConfig is what Target says when the identifier is not something
// homebutler discovers on a machine but something the operator wrote in the
// config file. GET /api/wake serves that list, and it is not a capability
// because it describes configuration rather than a machine — so there is no
// tool name to point at, and the value is still reachable through this API.
const TargetFromConfig = "the configured list"

// Protection is what reaching a capability from a browser costs.
type Protection string

// The tiers are decided by one question: can this be undone by doing something
// else? A restarted container comes back and a started guest can be shut down,
// so asking twice for those would buy nothing and teach people to click through
// confirmations — which is what the two tiers below it depend on not happening.
//
// All three are frozen at 1.0. docs/compatibility.md carries the table.
const (
	// Nothing beyond being able to reach the page.
	ProtectionNone Protection = ""
	// A bearer token, and the route is not registered at all without one.
	// Reads, settings, and actions that are undone by doing something else.
	ProtectionToken Protection = "token"
	// A token, plus a confirmation the caller sends deliberately — the same
	// line --confirm draws for a guest action in the CLI. For a destructive
	// action that is reversible: the service comes back when it is started
	// again.
	ProtectionTokenAndConfirm Protection = "token+confirm"
	// A token, plus the name of the target echoed back in the request. For a
	// destructive action that is not reversible — data is gone, and a click
	// cannot say which thing the operator meant to lose.
	ProtectionTokenAndName Protection = "token+name"
)

// protections is the closed set, so a capability cannot carry a tier written
// on the spot. See TestProtectionsAreFromTheClosedSet.
var protections = map[Protection]bool{
	ProtectionNone:            true,
	ProtectionToken:           true,
	ProtectionTokenAndConfirm: true,
	ProtectionTokenAndName:    true,
}

// Exposed reports whether the dashboard can reach this capability.
func (c Capability) Exposed() bool { return c.HTTP.Method != "" }

// The reasons a capability is not on the HTTP surface. A closed set: a reason
// written inline would be prose nobody could count, and this list going out of
// `GET /api/capabilities` makes each string a sentence we say to whoever asks
// what the dashboard can do.
//
// Every one of these says "not yet". None of them says "never" — that is a
// product decision, and when one is taken the reason moves here as its own
// constant rather than being implied by silence.
const (
	// A read nobody has built a screen for. Not a decision against it.
	AbsentNoViewYet = "no view built for it yet"
	// #154 gave the dashboard a write surface: it edits the config, with a
	// token, and the validation comes back from the one validator. What it did
	// not decide is running an action — a restart is not a setting, and the
	// confirmation a browser should ask for before starting one is open.
	AbsentNoActionRuleYet = "the dashboard writes settings since #154, and no rule has been decided for running an action from a browser"
	// The same question with data loss behind it, which is why it is a
	// different reason and a different issue.
	AbsentNoDestructiveRuleYet = "no confirmation rule for a destructive action in a browser: #242. The MCP tools take an explicit confirm argument; a browser tab holding a token is a weaker credential than a shell, and what it must show before it removes data has not been decided."
)

// absentReasons is the closed set, so a capability cannot carry a reason
// written on the spot. See TestAbsentReasonsAreFromTheClosedSet.
var absentReasons = map[string]bool{
	AbsentNoViewYet:            true,
	AbsentNoActionRuleYet:      true,
	AbsentNoDestructiveRuleYet: true,
}

type Capability struct {
	Tool    Definition
	Risk    Risk
	Targets []TargetKind
	HTTP    HTTP
	// Erases is set on every write and on nothing else. See Erasure.
	Erases Erasure
}

// supports reports whether the tool can be pointed at kind.
func (c Capability) Supports(kind TargetKind) bool {
	for _, t := range c.Targets {
		if t == kind {
			return true
		}
	}
	return false
}

// For returns the registry entry for a tool name.
func For(name string) (Capability, bool) {
	for _, c := range Registry {
		if c.Tool.Name == name {
			return c, true
		}
	}
	return Capability{}, false
}

// annotationsFor is the one place a tool's class, and a write's Erases, become
// MCP hints. The hints are a claim about what one call can do, and they are
// never less cautious than the class:
//
//   - read: read-only, not destructive.
//   - write: not read-only, and destructive exactly when it says it erases
//     something. A write that has not said is annotated destructive.
//   - destructive: not read-only, destructive.
//
// A class it does not know is reported unmapped and annotated destructive, so
// a client meeting it asks first. That is the direction --max-risk fails in
// too.
func annotationsFor(risk Risk, erases Erasure) (ToolAnnotations, bool) {
	switch risk {
	case RiskRead:
		return ToolAnnotations{ReadOnlyHint: true}, true
	case RiskWrite:
		return ToolAnnotations{DestructiveHint: erases != ErasesNothing}, true
	case RiskDestructive:
		return ToolAnnotations{DestructiveHint: true}, true
	}
	return ToolAnnotations{DestructiveHint: true}, false
}

// ReadOnlyAnnotations are the hints of a read, for a tool a read-only server
// offers with arguments that keep it from changing anything.
func ReadOnlyAnnotations() ToolAnnotations {
	a, _ := annotationsFor(RiskRead, "")
	return a
}

// Annotations returns the MCP hints for this capability.
func (c Capability) Annotations() ToolAnnotations {
	a, _ := annotationsFor(c.Risk, c.Erases)
	return a
}

// Definition is the tool as tools/list sends it: the registry entry's name,
// description and schema, with its annotations.
func (c Capability) Definition() Definition {
	d := c.Tool
	a := c.Annotations()
	d.Annotations = &a
	return d
}

func Definitions() []Definition {
	defs := make([]Definition, 0, len(Registry))
	for _, c := range Registry {
		defs = append(defs, c.Definition())
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name })
	return defs
}

var Registry = []Capability{
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetProxmox},
		HTTP:    HTTP{Method: "GET", Path: "/api/proxmox/status"},
		Tool: Definition{
			Name:        "proxmox_status",
			Description: "Get Proxmox VE version, cluster status, and resources",
			InputSchema: Schema{Type: "object", Properties: proxmoxEndpointProperties()},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetProxmox},
		HTTP:    HTTP{Method: "GET", Path: "/api/proxmox/guests"},
		Tool: Definition{
			Name:        "proxmox_guests",
			Description: "List Proxmox QEMU and LXC guests, optionally filtered by node, status, or type",
			InputSchema: Schema{Type: "object", Properties: map[string]Property{
				"endpoint": {Type: "string", Description: "Proxmox endpoint name from config (optional when exactly one is configured)"},
				"node":     {Type: "string", Description: "Only guests on this Proxmox node (optional)"},
				"status":   {Type: "string", Description: "Only guests with this status, such as running or stopped (optional)"},
				"type":     {Type: "string", Description: "Only guests of this type: qemu or lxc (optional)"},
			}},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetProxmox},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "proxmox_node",
			Description: "Get detailed Proxmox node status",
			InputSchema: Schema{Type: "object", Properties: map[string]Property{
				"endpoint": {Type: "string", Description: "Proxmox endpoint name from config (optional when exactly one is configured)"},
				"node":     {Type: "string", Description: "Proxmox node name"},
			}, Required: []string{"node"}},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetProxmox},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "proxmox_tasks",
			Description: "Get the 50 most recent Proxmox tasks for a node",
			InputSchema: Schema{Type: "object", Properties: map[string]Property{
				"endpoint": {Type: "string", Description: "Proxmox endpoint name from config (optional when exactly one is configured)"},
				"node":     {Type: "string", Description: "Proxmox node name"},
			}, Required: []string{"node"}},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "GET", Path: "/api/status"},
		Tool: Definition{
			Name:        "system_status",
			Description: "Get system status including CPU, memory, disk usage, and uptime, for the machine this binary runs on. Inside a container it refuses rather than describe the container as the host; name a server to read a machine over SSH",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted; inside a container a local call is refused, because a container cannot see the machine it is on)"},
				},
			},
		},
	},
	{
		Risk:    RiskWrite,
		Erases:  ErasesNothing, // starts a stopped guest; nothing that was there is gone
		Targets: []TargetKind{TargetProxmox},
		HTTP:    HTTP{Method: "POST", Path: "/api/proxmox/guests/{vmid}/start", Protection: ProtectionToken, Target: "proxmox_guests"},
		Tool: Definition{
			Name:        "proxmox_guest_start",
			Description: "Start one explicitly targeted Proxmox guest after confirmation and return the accepted task UPID",
			InputSchema: proxmoxGuestActionSchema(),
		},
	},
	{
		Risk:    RiskWrite,
		Erases:  ErasesNothing, // the guest comes back by itself; its disks are untouched
		Targets: []TargetKind{TargetProxmox},
		HTTP:    HTTP{Method: "POST", Path: "/api/proxmox/guests/{vmid}/reboot", Protection: ProtectionToken, Target: "proxmox_guests"},
		Tool: Definition{
			Name:        "proxmox_guest_reboot",
			Description: "Reboot one explicitly targeted Proxmox guest after confirmation and return the accepted task UPID",
			InputSchema: proxmoxGuestActionSchema(),
		},
	},
	{
		Risk:    RiskDestructive,
		Targets: []TargetKind{TargetProxmox},
		HTTP:    HTTP{Method: "POST", Path: "/api/proxmox/guests/{vmid}/shutdown", Protection: ProtectionTokenAndConfirm, Target: "proxmox_guests"},
		Tool: Definition{
			Name:        "proxmox_guest_shutdown",
			Description: "Gracefully shut down one explicitly targeted Proxmox guest after confirmation and return the accepted task UPID",
			InputSchema: proxmoxGuestActionSchema(),
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetProxmox},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "proxmox_task_status",
			Description: "Inspect one asynchronous Proxmox task by node and opaque UPID",
			InputSchema: Schema{Type: "object", Properties: map[string]Property{
				"endpoint": {Type: "string", Description: "Explicit Proxmox endpoint name from config"},
				"node":     {Type: "string", Description: "Proxmox node name"},
				"upid":     {Type: "string", Description: "Opaque Proxmox task UPID"},
			}, Required: []string{"endpoint", "node", "upid"}},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "proxmox_script_list",
			Description: "List the curated Proxmox VE Community Scripts catalog (community-scripts/ProxmoxVE)",
			InputSchema: Schema{Type: "object"},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "proxmox_script_command",
			Description: "Render the pinned install command for one Proxmox VE Community Script. Never fetches or runs it; the caller reviews and runs it themselves on the Proxmox host",
			InputSchema: Schema{Type: "object", Properties: map[string]Property{
				"slug": {Type: "string", Description: "Script slug from proxmox_script_list, such as docker"},
			}, Required: []string{"slug"}},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "GET", Path: "/api/docker"},
		Tool: Definition{
			Name:        "docker_list",
			Description: "List Docker containers with their status, image, and ports. Stopped containers are included, so a name appearing here is not a name that is running — read state",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
			},
		},
	},
	{
		Risk:    RiskWrite,
		Erases:  ErasesNothing, // docker restart: the same container comes back with its data
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "POST", Path: "/api/docker/{name}/restart", Protection: ProtectionToken, Target: "docker_list"},
		Tool: Definition{
			Name:        "docker_restart",
			Description: "Restart a Docker container by name. It goes down and comes back, and one that is stopped is started, so do not call it on a container the operator stopped on purpose. The result says the restart command succeeded, not that the app inside is serving again. Read the logs first if you do not know why it needs restarting",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"name":   {Type: "string", Description: "Container name to restart"},
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
				Required: []string{"name"},
			},
		},
	},
	{
		Risk:    RiskDestructive,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "POST", Path: "/api/docker/{name}/stop", Protection: ProtectionTokenAndConfirm, Target: "docker_list"},
		Tool: Definition{
			Name:        "docker_stop",
			Description: "Stop a Docker container by name. Its service is down until something starts it again. There is no start tool, but docker_restart also starts a container that is stopped",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"name":   {Type: "string", Description: "Container name to stop"},
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
				Required: []string{"name"},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "docker_logs",
			Description: "Get logs from a Docker container: the last lines only, 50 by default, and it returns rather than following the stream. The answer holds at most 64 KB of log text: past that the oldest lines are left out, truncated is true and note says how many",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"name":   {Type: "string", Description: "Container name to get logs from"},
					"lines":  {Type: "integer", Description: "Number of log lines to return (default: 50)"},
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
				Required: []string{"name"},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "GET", Path: "/api/docker/stats"},
		Tool: Definition{
			Name:        "docker_stats",
			Description: "Get resource usage statistics (CPU, memory, network, block I/O) for all running Docker containers",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "docker_top",
			Description: "List the processes running inside a Docker container, read from the host. Nothing runs in the container: no exec, no TTY. Each process's command is the kernel's name for it (ps comm, at most 15 characters), never read from its command line, because a token passed on a command line would otherwise be in the result",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"name":   {Type: "string", Description: "Container name to inspect"},
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
				Required: []string{"name"},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "docker_inspect",
			Description: "Summarize a Docker container's image, state, restart policy, ports, mounts, networks, and health. data_at_risk names data that a new container in its place would not have, because it is in the container itself or in an unnamed volume: look at it before anyone removes, recreates or updates the container, and copy it out first. It can miss plain files, so an empty list is no promise. Environment variable values are never included",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"name":   {Type: "string", Description: "Container name to summarize"},
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
				Required: []string{"name"},
			},
		},
	},
	{
		// It asks docker and, for one project, the registries. Nothing is pulled.
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "update_check",
			Description: "Say what would be in the way of taking back an update of a Docker Compose project, however it was started, and change nothing. Call it before anyone pulls, recreates or updates one. way_back: with_backup, a backup taken first holds all the data that was found; gaps, the findings with gap true say what is in the way and next what to do; unknown, docker did not say enough. old_image names what a service runs now: keep it, because the tag moves on. data is what to copy first. Plain files outside a volume are missed, so with_backup is no promise. When installed is true, use install_update. With since_backup true, call it after an update, whoever did it: projects is empty then, and since_backup compares the project with its newest backup from before. result nothing_found is no proof that the app works or that its data is there, so ask the operator to open it and look for something recent. look: a finding with look true needs a person, and may be what they wanted. too_early: ask again in five minutes. Any other result, and look with why, means nothing was compared across an update. Never restore or prune because of the answer without asking: a restore loses what was written since",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"project":      {Type: "string", Description: "Compose project name (optional: without it every project is looked at, and no registry is asked)"},
					"since_backup": {Type: "boolean", Description: "Compare the project with its newest backup from before an update, in place of looking ahead to the next one. Needs project (default: false)"},
					"server":       {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
			},
		},
	},
	{
		Risk:    RiskWrite,
		Erases:  ErasesNothing, // sends a magic packet and writes nothing
		Targets: []TargetKind{TargetLocal},
		HTTP:    HTTP{Method: "POST", Path: "/api/wake/{name}", Protection: ProtectionToken, Target: TargetFromConfig},
		Tool: Definition{
			Name:        "wake",
			Description: "Send a Wake-on-LAN magic packet to wake a machine. The packet is fire-and-forget: a successful result means it was sent, not that anything woke up",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"target":    {Type: "string", Description: "MAC address or configured device name"},
					"broadcast": {Type: "string", Description: "Broadcast address (default: 255.255.255.255)"},
				},
				Required: []string{"target"},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "GET", Path: "/api/ports"},
		Tool: Definition{
			Name:        "open_ports",
			Description: "List open network ports with associated process information. The process behind a port is not always readable without privilege, and missing_process says so rather than leaving the field quietly empty",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted; inside a container a local call is refused, because a container cannot see the machine it is on)"},
				},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "network_scan",
			Description: "Scan the local network to discover devices (IP, MAC, hostname). It probes every address on the subnet and takes up to 30 seconds, so it is an answer to a question somebody asked rather than a way to begin. Inside a container it refuses, because the subnet it would scan is the container's own",
			InputSchema: Schema{
				Type: "object",
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "GET", Path: "/api/alerts"},
		Tool: Definition{
			Name:        "alerts",
			Description: "Check resource alerts for CPU, memory, and disk usage against configured thresholds. It reads and compares; nothing is sent anywhere and nothing is recorded, which is what a running watcher does instead",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted; inside a container a local call is refused, because a container cannot see the machine it is on)"},
				},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "inventory_scan",
			Description: "Collect server inventory/topology including system status, Docker containers, app ports, and system ports",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted; inside a container a local call is refused, because a container cannot see the machine it is on)"},
				},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "inventory_export",
			Description: "Export server inventory/topology as a Mermaid diagram locally, or JSON locally/remotely. Inside a container a local export is refused, because a container cannot see the machine it is on",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"format": {Type: "string", Description: "Export format: mermaid (default, local) or json"},
					"server": {Type: "string", Description: "Remote server name from config (optional; remote supports format=json, and is the only way to export from inside a container)"},
				},
			},
		},
	},
	{
		// Reading the comparison and saving a snapshot are separate over HTTP:
		// GET /api/report compares without saving, so a dashboard polling it
		// cannot prune the baseline somebody wanted. This entry is the write —
		// the one that saves.
		Risk:    RiskWrite,
		Erases:  ErasesSomething, // prunes snapshots past keep, which the caller sets: keep 1 leaves one
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "POST", Path: "/api/report/snapshot", Protection: ProtectionToken},
		Tool: Definition{
			Name:        "report",
			Description: "Generate a butler-style health report with snapshot comparison, warnings, notable changes, and suggested actions. It saves a snapshot unless no_save is set, which moves the window every later comparison is measured from — so a loop that calls this leaves nothing to compare against",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"keep":    {Type: "integer", Description: "Number of snapshots to retain (default: 30)"},
					"no_save": {Type: "boolean", Description: "Preview without writing a snapshot"},
					"server":  {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted; inside a container a local call is refused, because a container cannot see the machine it is on)"},
				},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "GET", Path: "/api/doctor"},
		Tool: Definition{
			Name:        "doctor",
			Description: "Run a read-only diagnosis for resource pressure, stopped containers, containers whose data is outside a named volume, public ports, backup hygiene, notifications, report baseline readiness, expiring TLS certificates, and pending security updates or reboots",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"backup_max_age_hours": {Type: "integer", Description: "Warn when the latest backup is older than this many hours (default: 168)"},
					"server":               {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted; inside a container a local call is refused, because a container cannot see the machine it is on)"},
				},
			},
		},
	},
	{
		// Write rather than read: CheckTargets records the new container state
		// and saves any incident it detects, so a caller cannot treat this as a
		// free query the way system_status is.
		Risk:    RiskWrite,
		Erases:  ErasesSomething, // prunes the oldest incidents past the retention cap
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "POST", Path: "/api/watch/check", Protection: ProtectionToken},
		Tool: Definition{
			Name:        "watch_check",
			Description: "Run a one-shot restart check on watched targets and report restarts detected since the last check. Only docker targets can be inspected this way; systemd and pm2 targets are reported as skipped rather than assumed healthy",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "GET", Path: "/api/processes"},
		Tool: Definition{
			Name:        "processes",
			Description: "List the top processes by CPU or memory, with a total count and any zombies broken out separately",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"limit":   {Type: "integer", Description: "Number of processes to return (default: 10, 0 for all)"},
					"sort_by": {Type: "string", Description: "Sort by cpu (default) or mem"},
					"server":  {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted; inside a container a local call is refused, because a container cannot see the machine it is on)"},
				},
			},
		},
	},
	{
		// Local only. It answers "is the config this MCP server is running on
		// valid", which is a question about this machine. Pointing it at a
		// remote would silently answer about a different file.
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "config_validate",
			Description: "Check the config file this server is running on: which file was used, which rule selected it, what was read from each section, and anything wrong or silently ignored",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"strict": {Type: "boolean", Description: "Treat warnings as failures in the passed field (default: false)"},
				},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "GET", Path: "/api/watch/incidents"},
		Tool: Definition{
			Name:        "watch_history",
			Description: "List recorded restart incidents, newest first. Captured logs are excluded unless include_logs is set, because every incident carries a hundred lines of output twice over",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"limit":        {Type: "integer", Description: "Most recent N incidents (default: 10, 0 for all)"},
					"container":    {Type: "string", Description: "Only incidents for this target (optional)"},
					"include_logs": {Type: "boolean", Description: "Include the logs captured before and after each restart (default: false)"},
					"server":       {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
			},
		},
	},
	{
		// A read: it compares snapshots already saved and saves none. When no
		// snapshot follows the incident it reads the current state, as
		// report with no_save does.
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "incident_context",
			Description: "One restart incident with what changed around it: the newest report snapshot before the incident compared with the first one after it, or with the current state when no report has run since, split into the changes to the incident's own container and its ports and everything else. The window is placed at the restart, and a change in it may have come after the incident; note says so, or why nothing was compared",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"id":           {Type: "string", Description: "Incident ID, as watch_history returns it (give this or container)"},
					"container":    {Type: "string", Description: "Target name as watch_list shows it, matched exactly; its latest incident is used (give this or id)"},
					"include_logs": {Type: "boolean", Description: "Include the logs captured before and after the restart (default: false)"},
					"server":       {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "GET", Path: "/api/watch"},
		Tool: Definition{
			Name:        "watch_list",
			Description: "List the targets being watched, with their kind and what the last check recorded",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
			},
		},
	},
	{
		// Putting a target on the watch list writes one file under the watch
		// directory. No privilege is taken and nothing is installed, which is
		// what separates it from watch_install (#157).
		Risk:    RiskWrite,
		Erases:  ErasesNothing, // refuses a target already watched; only adds
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "POST", Path: "/api/watch/targets", Protection: ProtectionToken},
		Tool: Definition{
			Name:        "watch_add",
			Description: "Add a Docker container, systemd unit, or PM2 app to the watch list. This writes the list and nothing begins watching it — a supervisor has to be installed separately, which only the operator can do. Adding a target twice is reported as added=false rather than an error",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"container": {Type: "string", Description: "Container, unit, or app name to watch"},
					"kind":      {Type: "string", Description: "What it is: docker, systemd, or pm2 (default docker)", Enum: []string{"docker", "systemd", "pm2"}},
					"unit":      {Type: "string", Description: "Actual unit or app name when it differs from the name above (optional)"},
					"server":    {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
				Required: []string{"container"},
			},
		},
	},
	{
		// Removing a target stops future checks. Recorded incidents are left
		// alone, so nothing already observed is lost.
		Risk:    RiskWrite,
		Erases:  ErasesSomething, // deletes the target's entry from the watch list
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "POST", Path: "/api/watch/targets/{name}/remove", Protection: ProtectionToken, Target: "watch_list"},
		Tool: Definition{
			Name:        "watch_remove",
			Description: "Remove a target from the watch list, leaving its recorded incidents in place. Only the list changes: whatever was supervising it keeps running until the operator stops it",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"container": {Type: "string", Description: "Name to stop watching"},
					"server":    {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
				Required: []string{"container"},
			},
		},
	},
	{
		// Sends one real message through every configured channel, which is a
		// write in the sense that matters: something leaves the machine and
		// arrives on someone's phone.
		Risk:    RiskWrite,
		Erases:  ErasesNothing, // sends a message to each channel and changes nothing here
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "POST", Path: "/api/notify/test", Protection: ProtectionToken},
		Tool: Definition{
			Name:        "notify_test",
			Description: "Send one test notification through every configured channel and report which ones arrived. A real message goes out to each, so anyone reading those channels sees it",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "alerts_history",
			Description: "Show the alert rules that fired and the action each one took, including a container rule finding a container down. An entry is written only when a configured rule triggers; restarts and crashes the watcher records as incidents are in watch_history. An empty list means no rule fired or none is configured, and says nothing about whether a watcher is running",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Absent: AbsentNoViewYet},
		Tool: Definition{
			Name:        "actions_history",
			Description: "List what homebutler itself did on this machine, newest first: the tool, its target, whether it was asked for over MCP, in the chat, in the dashboard, on the command line or by an alert rule, and how it ended. claimed_client is what an MCP client called itself, which nothing verifies. unfinished means no end was recorded: the action is still running, its process was killed, or its end could not be written. A change with no entry here proves nothing about who made it, and homebutler may still have: each user has a list of their own, so a watch service running as root keeps another one, the oldest entries are dropped, an action whose record could not be written is missing, and report snapshots, watch checks, deploy, upgrade and saved settings are never listed",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"limit":  {Type: "integer", Description: "Most recent N actions (default: 20, 0 for all)"},
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
			},
		},
	},
	{
		Risk:    RiskWrite,
		Erases:  ErasesSomething, // prunes older archives when retention is configured
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "POST", Path: "/api/backup", Protection: ProtectionToken},
		Tool: Definition{
			Name:        "backup_create",
			Description: "Create a Docker compose backup archive for all services or one service. The containers that write to a project's data are paused while it is copied, so an app stands still for as long as its data takes to copy, for backup.max_pause in the config at most (1m by default), and paused in the answer says which and for how long. warnings names what was copied while the app ran, because that would have taken longer or a container could not be paused, and a database in it may be damaged in the archive; an archive is not evidence it restores, which is what backup_drill answers",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"service": {Type: "string", Description: "Specific service to back up (optional)"},
					"project": {Type: "string", Description: "Compose project to back up (optional). Use it before an update: a restore of that archive puts back this project and no other, unless they share a volume or a folder. Without to it goes to a folder of its own, which backup_list does not show, so keep archive from the answer"},
					"to":      {Type: "string", Description: "Custom backup destination directory (optional)"},
					"server":  {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
					"exclude": {
						Type:        "array",
						Items:       &Property{Type: "string"},
						Description: "Host paths not to archive, covering bind mounts at or under each one. What was excluded is written into the archive manifest, so a later restore can tell a mount that was left out from one that never existed (optional)",
					},
					"no_pause": {Type: "boolean", Description: "Copy the data while the apps go on writing to it. No app stands still, and a database can be archived damaged (optional; default is backup.pause in the config, which pauses)"},
				},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "GET", Path: "/api/backup"},
		Tool: Definition{
			Name:        "backup_list",
			Description: "List existing backup archives in the configured backup directory. It reads names, sizes and dates — that an archive is here says nothing about whether it restores, which is what backup_drill answers",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"server": {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
			},
		},
	},
	{
		Risk:    RiskWrite,
		Erases:  ErasesSomething, // prunes drill records past the newest 50
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "POST", Path: "/api/backup/drill", Protection: ProtectionToken},
		Tool: Definition{
			Name:        "backup_drill",
			Description: "Verify a backup by booting an app in an isolated Docker environment and checking that it responds. A second copy runs beside the live one on a network and port of its own, and everything it made is removed either way. A pass means the archive is not corrupt and the app starts on it, not that every row is there",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"app":     {Type: "string", Description: "App/service to drill (required unless all=true)"},
					"all":     {Type: "boolean", Description: "Drill all supported apps in the backup"},
					"archive": {Type: "string", Description: "Specific backup archive to verify (optional)"},
					"server":  {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
			},
		},
	},
	{
		Risk:    RiskDestructive,
		Targets: []TargetKind{TargetLocal, TargetServer},
		HTTP:    HTTP{Method: "POST", Path: "/api/backup/restore", Protection: ProtectionTokenAndName, Target: "backup_list"},
		Tool: Definition{
			Name:        "backup_restore",
			Description: "Restore Docker volumes from a backup archive, replacing the data the app is running on. Containers using that data are stopped and started again, and what was replaced is kept where the result says. Destructive: confirm intent before calling. Read status before reporting success: complete, partial or none. When finish_command is there, folders were left out: show it to the user, who has to know the paths in it as their own, and with server set say that it is to be run on that server. A bind mount the archive declares is refused here, because an agent has no way to name a host path it may write to, unless it is the data folder of an app homebutler installed on that machine",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"archive": {Type: "string", Description: "Backup archive path to restore"},
					"service": {Type: "string", Description: "Specific service to restore (optional)"},
					"server":  {Type: "string", Description: "Remote server name from config (optional, runs locally if omitted)"},
				},
				Required: []string{"archive"},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal},
		HTTP:    HTTP{Method: "GET", Path: "/api/install"},
		Tool: Definition{
			Name:        "install_list",
			Description: "List available self-hosted apps that can be installed. The catalogue is compiled into the binary, so this reaches no network and answers the same on any machine",
			InputSchema: Schema{
				Type: "object",
			},
		},
	},
	{
		Risk:    RiskWrite,
		Erases:  ErasesSomething, // rewrites docker-compose.yml over an existing one, edits and all
		Targets: []TargetKind{TargetLocal},
		HTTP:    HTTP{Method: "POST", Path: "/api/install/{app}", Protection: ProtectionToken, Target: "install_list"},
		Tool: Definition{
			Name:        "install_app",
			Description: "Install a self-hosted app via docker compose. Pre-checks docker, ports, and duplicates automatically, and a refusal comes back as a result with the reasons rather than as an error. Then it waits a few seconds to see that the app stays up: one that exits or keeps restarting is status failed too, with path and state present, and is left in place. warning is present when an earlier install of the app left state in Docker volumes this install could not carry over",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"app":  {Type: "string", Description: "App name (e.g. uptime-kuma, vaultwarden)"},
					"port": {Type: "integer", Description: "Custom host port (optional, uses default if omitted)"},
				},
				Required: []string{"app"},
			},
		},
	},
	{
		Risk:    RiskRead,
		Targets: []TargetKind{TargetLocal},
		HTTP:    HTTP{Method: "GET", Path: "/api/install/{app}", Target: "install_list"},
		Tool: Definition{
			Name:        "install_status",
			Description: "Check the status of an installed app, as its containers report it. An app homebutler did not install is not known here",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"app": {Type: "string", Description: "App name"},
				},
				Required: []string{"app"},
			},
		},
	},
	{
		Risk:    RiskWrite,
		Erases:  ErasesSomething, // compose down removes the containers, and whatever an app wrote inside them rather than to its directory
		Targets: []TargetKind{TargetLocal},
		HTTP:    HTTP{Method: "POST", Path: "/api/install/{app}/uninstall", Protection: ProtectionToken, Target: "install_list"},
		Tool: Definition{
			Name:        "install_uninstall",
			Description: "Stop an installed app and remove its containers. The app directory and its volumes stay on disk; install_purge is the one that deletes them. warning is present when part of the app's state is in Docker volumes outside the app directory, left there by an earlier install",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"app": {Type: "string", Description: "App name"},
				},
				Required: []string{"app"},
			},
		},
	},
	{
		// Destructive although it is made to be undone: it stops the app, a new
		// version may change the data for good, and a rollback takes what was
		// written since out of the live data.
		Risk:    RiskDestructive,
		Targets: []TargetKind{TargetLocal},
		HTTP:    HTTP{Absent: AbsentNoDestructiveRuleYet},
		Tool: Definition{
			Name:        "install_update",
			Description: "Update an app homebutler installed on this machine to the image its tag names now, and undo that when the new version does not work. It pulls while the app runs, stops the app, copies its data, starts the new version and watches it for half a minute, so a call takes a minute or more and the app is down for part of it. Read status before reporting success. updated: the new version answers its health check, which does not show that everything in it works. unchanged: there was nothing newer. refused: nothing was changed. not_updated: given up before the new version started; running says whether the old one runs. rolled_back: the new version did not work, and the old image and the data from before are back; what was written between snapshot_at and failed_at is not in the live data but in kept. rollback_failed: the app needs a person now. reason says why and next what to do. Call it with dry_run first and show the answer: that asks the registry, pulls and changes nothing, and answers available, unchanged or refused. An ending that is not updated is not an error of the call. A call after an update that was cut off sees to that one, says so in recovered, and begins no new one. If the new version may have been in use since and does not work, it is refused and left as it is: a person has to decide whether to undo it",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"app":     {Type: "string", Description: "App name, as homebutler install put it here"},
					"dry_run": {Type: "boolean", Description: "Only say whether there is another image and whether homebutler would update to it (default false)"},
				},
				Required: []string{"app"},
			},
		},
	},
	{
		Risk:    RiskDestructive,
		Targets: []TargetKind{TargetLocal},
		HTTP:    HTTP{Method: "POST", Path: "/api/install/{app}/purge", Protection: ProtectionTokenAndName, Target: "install_list"},
		Tool: Definition{
			Name:        "install_purge",
			Description: "Stop an installed app and delete all data including containers, config, and volumes. Nothing here restores it and no backup is taken first: take one before calling if the data matters. A volume that still exists afterwards (external, or used by another container) is listed in kept_volumes, and one Docker could not be asked about in unchecked_volumes",
			InputSchema: Schema{
				Type: "object",
				Properties: map[string]Property{
					"app": {Type: "string", Description: "App name"},
				},
				Required: []string{"app"},
			},
		},
	},
}

func proxmoxEndpointProperties() map[string]Property {
	return map[string]Property{
		"endpoint": {Type: "string", Description: "Proxmox endpoint name from config (optional when exactly one is configured)"},
	}
}

func proxmoxGuestActionSchema() Schema {
	return Schema{Type: "object", Properties: map[string]Property{
		"endpoint": {Type: "string", Description: "Explicit Proxmox endpoint name from config"},
		"node":     {Type: "string", Description: "Proxmox node name"},
		"type":     {Type: "string", Description: "Guest type: qemu or lxc", Enum: []string{"qemu", "lxc"}},
		"vmid":     {Type: "integer", Description: "Proxmox guest VMID from 1 through 999999999"},
		"confirm":  {Type: "boolean", Description: "Must be true to confirm the explicit guest action target"},
	}, Required: []string{"endpoint", "node", "type", "vmid", "confirm"}}
}
