package ledger

import "strings"

// Actions of an alert rule that no tool performs. A rule restarting a
// container is recorded as docker_restart, which is what it does.
const (
	ToolSystemdRestart = "systemd_restart"
	ToolPM2Restart     = "pm2_restart"
	// ToolExec is a rule's own command. The command is never written, only
	// the rule that names it: the text is the operator's and can hold a token.
	ToolExec = "exec"
	// ToolUpdateRevert is going back from an update that worked. It is for a
	// person, so no MCP tool has its name.
	ToolUpdateRevert = "update_revert"
)

type spec struct {
	// args are the arguments known to be safe to write. Nothing else is.
	args []string
	// omits are the arguments left out, so that one added to a tool later is
	// in neither list and fails TestEveryArgumentIsDecided until somebody says
	// which it is.
	omits []string
	// target are the arguments that name what is acted on, joined with "/".
	target []string
}

var guest = spec{args: []string{"endpoint", "node", "type", "vmid"}, omits: []string{"confirm"},
	target: []string{"endpoint", "node", "type", "vmid"}}

// tools is every write and destructive capability, and the rule actions above.
// TestEveryActionIsRecorded fails on a capability that is not here.
var tools = map[string]spec{
	"docker_restart": {args: []string{"name"}, target: []string{"name"}},
	"docker_stop":    {args: []string{"name"}, target: []string{"name"}},

	"wake": {args: []string{"target", "broadcast"}, target: []string{"target"}},

	"watch_add":    {args: []string{"container", "kind", "unit"}, target: []string{"container"}},
	"watch_remove": {args: []string{"container"}, target: []string{"container"}},
	"notify_test":  {},

	// exclude is a list of host paths, which says more about the machine than
	// about the action, and the archive's manifest already holds it.
	"backup_create":  {args: []string{"service", "project", "to", "no_pause"}, omits: []string{"exclude"}, target: []string{"service", "project"}},
	"backup_drill":   {args: []string{"app", "all", "archive"}, target: []string{"app"}},
	"backup_restore": {args: []string{"archive", "service"}, target: []string{"archive"}},

	"install_app":       {args: []string{"app", "port"}, target: []string{"app"}},
	"install_uninstall": {args: []string{"app"}, target: []string{"app"}},
	"install_purge":     {args: []string{"app"}, target: []string{"app"}},
	// A dry run is no action, so what is recorded never was one.
	"install_update": {args: []string{"app"}, omits: []string{"dry_run"}, target: []string{"app"}},

	"proxmox_guest_start":    guest,
	"proxmox_guest_reboot":   guest,
	"proxmox_guest_shutdown": guest,

	ToolSystemdRestart: {args: []string{"name"}, target: []string{"name"}},
	ToolPM2Restart:     {args: []string{"name"}, target: []string{"name"}},
	ToolExec:           {},
	ToolUpdateRevert:   {args: []string{"app", "update"}, target: []string{"app"}},
}

// exempt is every write or destructive capability that is not recorded, with
// the reason.
var exempt = map[string]string{
	"watch_check": "it looks for restarts and changes nothing it looks at. Run every minute from cron, as the docs suggest, it would push the actions out of a file that keeps about ten thousand",
	"report":      "it saves homebutler's own snapshot and changes nothing it reports on. Run from cron, as it is meant to be, it would be most of the ledger, and the snapshot is already a dated file of its own",
}

// Records says whether a tool leaves a record.
func Records(tool string) bool {
	_, ok := tools[tool]
	return ok
}

func recorded(tool string, args map[string]any) (target string, kept map[string]string) {
	s := tools[tool]
	for _, name := range s.args {
		if v, ok := text(args[name]); ok {
			if kept == nil {
				kept = map[string]string{}
			}
			kept[name] = v
		}
	}
	var parts []string
	for _, name := range s.target {
		if kept[name] != "" {
			parts = append(parts, kept[name])
		}
	}
	return strings.Join(parts, "/"), kept
}
