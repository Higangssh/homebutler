package backup

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/Higangssh/homebutler/internal/util"
)

// notAllowed refuses a bind target that only lacks an --allow-bind.
type notAllowed struct {
	target string // the clean path the archive asks for
	path   string // where it leads once every link is followed, which is what would be written
}

func (e *notAllowed) Error() string {
	if e.target != e.path {
		return fmt.Sprintf("bind target %s resolves to %s, which is outside every permitted root. If that is where you keep it, add --allow-bind %s", e.target, e.path, allowBindValue(e.path))
	}
	return fmt.Sprintf("bind target %s was not permitted; pass --allow-bind %s to restore it", e.path, allowBindValue(e.path))
}

// notAnApps says why neither name may go into the command, and is "" when both
// may. A link must not hide either end: one in an app's folder can lead to
// ~/.ssh, and ~/.ssh can itself be a link to a folder with a harmless name.
func (e *notAllowed) notAnApps() string {
	why := notAnAppsFolder(e.target)
	if why == "" && e.path != e.target {
		why = notAnAppsFolder(e.path)
	}
	return why
}

// leftOut is the reason for one that the command does not allow.
func (e *notAllowed) leftOut() string {
	what := e.target
	if e.path != e.target {
		what += " resolves to " + e.path + ", which"
	}
	reason := fmt.Sprintf("bind target %s was not permitted: %s", what, e.notAnApps())
	// Nobody should put those back, so nothing says how.
	for _, path := range []string{e.target, e.path} {
		if path == "/" || belongsToHost(path) || !util.Shown(path) {
			return reason
		}
	}
	return reason + ". The archive chose this path. Only if you made the backup yourself and want this back, add --allow-bind " + allowBindValue(e.path)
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
		if m.lacks != nil && m.lacks.notAnApps() == "" {
			all = append(all, m.lacks.path)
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
		case m.lacks == nil:
			if belongsToHost(m.Target) {
				refused[i].Reason += ". " + hostsOwn
			}
		case covered(m.lacks.path):
			refused[i].NeedsAllowBind = true
		default:
			refused[i].Reason = m.lacks.leftOut()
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

// systemFolders hold what the machine runs on, what it starts by itself, and the
// data of Docker and of package managers.
var systemFolders = []string{"/etc", "/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32", "/boot", "/efi", "/dev", "/proc", "/sys", "/run",
	"/nix", "/snap", "/opt/homebrew", "/opt/local", "/system", "/library", "/applications",
	"/var/run", "/var/spool", "/var/at", "/var/cron", "/var/db",
	"/var/lib/apt", "/var/lib/cloud", "/var/lib/containerd", "/var/lib/containers", "/var/lib/dkms", "/var/lib/docker", "/var/lib/dpkg", "/var/lib/flatpak",
	"/var/lib/networkmanager", "/var/lib/pacman", "/var/lib/polkit-1", "/var/lib/rpm", "/var/lib/snapd", "/var/lib/systemd"}

// composeFile is a name docker compose reads by itself. Whoever writes the file
// chooses what the next docker compose up runs.
var composeFile = regexp.MustCompile(`^(docker-)?compose.*\.ya?ml$`)

// notAnAppsFolder says what is wrong with a path that is not where an app keeps
// its data, and is "" for any other. It cannot know every such place, which is
// why the output shows each path as well.
func notAnAppsFolder(path string) string {
	if !util.Shown(path) {
		return "its name has characters that a terminal does not show, so what you see is not what it is"
	}
	if path == "/" {
		return "it is the whole disk"
	}
	if belongsToHost(path) {
		return hostsOwn
	}
	up := upward(path)
	name := up[0].name
	for _, own := range systemFolders {
		// A desktop mounts a USB disk there.
		if strings.HasSuffix(own, "/run") && under(name, "/run/media") {
			continue
		}
		if within(up, own) {
			return "it is a part of the system, not a folder of an app"
		}
		if leadsInto(own, path) {
			return "it holds a part of the system, to which " + own + " leads"
		}
	}
	home, _ := os.UserHomeDir()
	here := homesHere(home)
	if here.has(up) || home != "" && (within(upward(home), path) || leadsInto(home, path)) {
		return "it is a whole home folder, or holds one"
	}
	if filepath.Dir(name) == "/" || name == "/var/lib" {
		return "it is a folder that can hold far more than one app"
	}
	const private = ", and such places hold keys and settings"
	if home != "" {
		// Each can be a link to a folder of another name.
		for _, own := range []string{".ssh", ".gnupg", ".config", ".local"} {
			if own := filepath.Join(home, own); within(up, own) || leadsInto(own, path) {
				return "it is, holds or lies in the hidden " + filepath.Base(own) + private
			}
		}
	}
	for i, at := range up[:len(up)-1] {
		if base := filepath.Base(at.path); here.has(up[i+1:]) && slices.ContainsFunc([]string{"Library", "Applications"}, func(own string) bool {
			return base == own || runtime.GOOS == "darwin" && strings.EqualFold(base, own)
		}) {
			return "it is or lies in the " + base + " of a home folder, which holds settings and programs that start by themselves"
		}
	}
	if composeFile.MatchString(filepath.Base(name)) {
		return "it is a Compose file, which says what Docker runs"
	}
	// What homebutler install put there is an app's, also on a new machine, which
	// has no record of it.
	rest := path
	if at, in, ok := strings.Cut(path, "/.homebutler/apps/"); ok && here.has(upward(at)) {
		if _, data, ok := strings.Cut(in, "/"); ok {
			rest = data
		}
	}
	for part := range strings.SplitSeq(rest, "/") {
		if strings.HasPrefix(part, ".") {
			return "it is or lies in the hidden " + part + private
		}
		if low := strings.ToLower(part); low == "bin" || low == "sbin" {
			return "it is or lies in " + part + ", and such places hold programs"
		}
	}
	return ""
}

// plainPath is a path for comparing. Some filesystems take /ETC for /etc, and
// macOS keeps /etc, /var and /tmp in /private.
func plainPath(path string) string {
	path = strings.ToLower(strings.ToUpper(path)) // the way up finds the letters that have two small forms
	if in, ok := strings.CutPrefix(path, "/private"); ok && (under(in, "/etc") || under(in, "/var") || under(in, "/tmp")) {
		return in
	}
	return path
}

// spot is a path and what is there. Two of them are compared by both, whatever
// link or spelling one was reached through.
type spot struct {
	path, name string
	info       os.FileInfo
}

func spotAt(path string) spot {
	info, _ := os.Stat(path)
	return spot{path, plainPath(path), info}
}

func (s spot) is(o spot) bool {
	return s.name == o.name || s.info != nil && o.info != nil && os.SameFile(s.info, o.info)
}

// upward is a path and every folder above it. Each is looked at once: on macOS
// a look into /home asks the automounter.
func upward(path string) []spot {
	up := []spot{spotAt(path)}
	for path != filepath.Dir(path) {
		path = filepath.Dir(path)
		up = append(up, spotAt(path))
	}
	return up
}

// within reports whether the path that up belongs to is folder or in it.
func within(up []spot, folder string) bool { return slices.ContainsFunc(up, spotAt(folder).is) }

// leadsInto reports whether link is one, and leads to folder or into it.
func leadsInto(link, folder string) bool {
	to, err := filepath.EvalSymlinks(link)
	return err == nil && to != link && within(upward(to), folder)
}

// homes are the home folders themselves, and the folders that hold them.
type homes struct{ own, parents []spot }

func homesHere(home string) homes {
	h := homes{own: []spot{spotAt("/root"), spotAt("/var/root")}, parents: []spot{spotAt("/home"), spotAt("/var/home"), spotAt("/Users")}}
	if home != "" {
		h.own = append(h.own, spotAt(home))
	}
	return h
}

// has reports whether the path that up belongs to is a home folder.
func (h homes) has(up []spot) bool {
	return slices.ContainsFunc(h.own, up[0].is) || len(up) > 1 && slices.ContainsFunc(h.parents, up[1].is)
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
