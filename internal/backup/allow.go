package backup

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Higangssh/homebutler/internal/util"
)

// notAllowed refuses a bind target that only lacks an --allow-bind. The path is
// the clean one, and no part of it is a link.
type notAllowed struct{ path string }

func (e *notAllowed) Error() string {
	return fmt.Sprintf("bind target %s was not permitted; pass --allow-bind %s to restore it", e.path, allowBindValue(e.path))
}

// allowBindValue is a path as --allow-bind takes it in a shell. The flag reads
// its value as a line of CSV: unquoted, the folder "/srv/app,/etc" would allow
// /etc.
func allowBindValue(path string) string {
	if strings.ContainsAny(path, `,"`) {
		path = `"` + strings.ReplaceAll(path, `"`, `""`) + `"`
	}
	return util.ShellQuote(path)
}

// offerCommand looks at what was refused only because nobody allowed it, and
// gives the one command that restores that as well.
//
// The paths are the archive's. Somebody in a hurry copies the command without
// reading it, so a path that no app keeps its data in is not put there, and its
// reason says what it is.
func (r *restorer) offerCommand() {
	refused := r.result.Refused
	var all, allow []string
	for _, m := range refused {
		if m.lacks != "" && notAnAppsFolder(m.lacks) == "" {
			all = append(all, m.lacks)
		}
	}
	// A folder comes before what is in it, which it allows too.
	slices.Sort(all)
	covered := func(path string) bool {
		return slices.ContainsFunc(allow, func(folder string) bool { return under(path, folder) })
	}
	for _, path := range all {
		if !covered(path) {
			allow = append(allow, path)
		}
	}
	for i, m := range refused {
		switch {
		case m.lacks == "":
			if belongsToHost(m.Target) {
				refused[i].Reason += ". " + hostsOwn
			}
		case covered(m.lacks):
			refused[i].NeedsAllowBind = true
		default:
			refused[i].Reason = fmt.Sprintf("bind target %s was not permitted: %s", m.lacks, notAnAppsFolder(m.lacks))
		}
		refused[i].Reason = util.OneLine(refused[i].Reason)
	}
	if len(allow) == 0 {
		return
	}
	opts := r.opts
	opts.AllowBind = append(slices.Clone(opts.AllowBind), allow...)
	command := restoreCommand(r.archive, opts)
	if withSudo() {
		command = "sudo " + command
	}
	if util.Shown(command) {
		r.result.FinishCommand = command
	}
}

// under reports whether a clean path is folder or in it.
func under(path, folder string) bool {
	return path == folder || strings.HasPrefix(path, strings.TrimSuffix(folder, "/")+"/")
}

// withSudo is whether this was started with sudo, and has to be again.
func withSudo() bool { return os.Geteuid() == 0 && os.Getenv("SUDO_USER") != "" }

const hostsOwn = "It is this machine's own setting, and no app's data is missing without it"

// belongsToHost is a setting of the host that many containers mount to read,
// such as /etc/localtime.
func belongsToHost(path string) bool { return under(path, "/etc") && systemFile(path) }

// systemFolders hold what the machine runs on, and Docker's own data.
var systemFolders = []string{"/etc", "/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32", "/boot", "/dev", "/proc", "/sys", "/run",
	"/var/run", "/var/spool", "/var/lib/docker", "/var/lib/containerd", "/private/etc", "/private/var/db", "/private/var/run", "/system", "/library", "/applications"}

// notAnAppsFolder says what is wrong with a path that is not where an app keeps
// its data, for whoever would allow it, and is "" for any other. It cannot know
// every such place, which is why the output shows each path as well.
func notAnAppsFolder(path string) string {
	const unless = ". The archive chose this path. Only if you made the backup yourself and want this back, add --allow-bind "
	if !util.Shown(path) {
		return "its name has characters that a terminal does not show, so what you see is not what it is"
	}
	if path == "/" {
		return "it is the whole disk"
	}
	if belongsToHost(path) {
		return hostsOwn
	}
	flag := allowBindValue(path)
	// Some filesystems take /ETC for /etc.
	low := strings.ToLower(path)
	if slices.ContainsFunc(systemFolders, func(own string) bool { return under(low, own) }) {
		return "it is a part of the system, not a folder of an app" + unless + flag
	}
	home, _ := os.UserHomeDir()
	if isHome(path) || home != "" && under(home, path) {
		return "it is a whole home folder, or holds one" + unless + flag
	}
	if filepath.Dir(path) == "/" || low == "/var/lib" || low == "/private/var" || low == "/private/tmp" {
		return "it is a folder that can hold far more than one app" + unless + flag
	}
	// What homebutler install put there is an app's, also on a new machine, which
	// has no record of it. The Compose file beside the data is not.
	rest := path
	if at, in, ok := strings.Cut(path, "/.homebutler/apps/"); ok && isHome(at) {
		if _, data, ok := strings.Cut(in, "/"); ok && data != "docker-compose.yml" {
			rest = data
		}
	}
	for part := range strings.SplitSeq(rest, "/") {
		if strings.HasPrefix(part, ".") {
			return "it is or lies in the hidden " + part + ", and such places hold keys and settings" + unless + flag
		}
	}
	return ""
}

func isHome(path string) bool {
	home, _ := os.UserHomeDir()
	return path == home || path == "/root" || slices.Contains([]string{"/home", "/var/home", "/Users"}, filepath.Dir(path))
}

// needAllowing lists the host paths in the archive that a restore writes to only
// when it is told to. A setting of the host is not listed: nobody should.
func needAllowing(containers []container, copies map[string]*mountCopy, appData []string) []string {
	var paths []string
	for _, c := range containers {
		for _, m := range c.Mounts {
			mc := copies[mountKey(m)]
			source := mc.mount.Source
			if mc.mount.Type != "bind" && mc.mount.Type != typeFile || mc.mount.Excluded || mc.leftOut != "" ||
				systemFile(source) || slices.Contains(paths, source) {
				continue
			}
			if _, own := ownAppData(source, appData); !own {
				paths = append(paths, source)
			}
		}
	}
	return paths
}

// notInArchive says that there is no such service, and what there is instead.
// Backing up and restoring go by the name of a service in its Compose file, and
// a person more often knows the project, which is the folder's name.
func notInArchive(m Manifest, service string) error {
	const most = 20
	var all, of []string
	for _, svc := range m.Services {
		name := svc.Name
		if svc.Project != "" {
			name = svc.Project + "/" + name
		}
		if name = util.OneLine(name); !slices.Contains(all, name) {
			all = append(all, name)
			if svc.Project == service {
				of = append(of, util.OneLine(svc.Name))
			}
		}
	}
	msg := fmt.Sprintf("service %q not found in backup archive", service)
	switch {
	case len(all) == 0:
		return fmt.Errorf("%s, which holds no service", msg)
	case len(of) > 0:
		return fmt.Errorf("%s. That is a project in it, and --service takes a service of its Compose file: %s", msg, strings.Join(of, ", "))
	}
	if more := len(all) - most; more > 0 {
		all = append(all[:most], fmt.Sprintf("and %d more", more))
	}
	msg += "; it has " + strings.Join(all, ", ")
	if strings.Contains(all[0], "/") {
		msg += ". --service takes the part after the slash"
	}
	return fmt.Errorf("%s", msg)
}
