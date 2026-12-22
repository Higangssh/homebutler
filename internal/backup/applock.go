package backup

import "github.com/Higangssh/homebutler/internal/install"

// An app homebutler installed has a lock of its own, which an update, a purge or
// a second install of it takes. A backup or restore of its data takes it too: the
// folder's lock says nothing about a job that uses no backup folder. A drill does
// not need it, since it never touches the app or its data.

func lockApps(containers []container) (release func(), err error) {
	var paths []string
	for _, c := range containers {
		for _, m := range c.Mounts {
			if m.Type == "bind" {
				paths = append(paths, hostPath(m.Source))
			}
		}
	}
	return install.LockData(paths, "a backup")
}

func (r *restorer) lockApps() (release func(), err error) {
	var paths []string
	for _, t := range r.targets {
		if b, ok := t.(*bindTarget); ok {
			paths = append(paths, b.path)
		}
	}
	return install.LockData(paths, "a restore")
}
