package backup

import (
	"fmt"
	"io/fs"
	"path/filepath"
)

// deviceMode is what a device node has in its mode. A test may not make one, and
// has this be a pipe.
var deviceMode = fs.ModeDevice

// warnDevices names the bind mounts that were archived with a device node in
// them. A restore refuses one, and with it everything it was asked for, before it
// changes anything. The owner has to hear of that while the data is still there
// to be backed up in another way.
//
// Volumes are not looked at: tar in a container of Docker's unpacks those, and
// makes the node again.
func warnDevices(j *job, order []*mountCopy) []string {
	var out []string
	for _, mc := range order {
		if mc.mount.Type != "bind" || mc.leftOut != "" {
			continue
		}
		first, n := devicesIn(j, mc.mount.Source)
		if n == 0 {
			continue
		}
		what := first + ", which is a device"
		if n > 1 {
			what = fmt.Sprintf("%d devices, such as %s", n, first)
		}
		out = append(out, fmt.Sprintf("%s holds %s. restore refuses an archive of a folder with a device in it, so this one cannot be restored as it is. Remove the device, or leave the folder out with --exclude %s, and back up again", mc.mount.Source, what, mc.mount.Source))
	}
	return out
}

// devicesIn counts the device nodes in what is archived of a folder, and names
// the first. Nothing is opened but folders.
func devicesIn(j *job, source string) (first string, n int) {
	root, err := filepath.EvalSymlinks(source)
	if err != nil {
		return "", 0
	}
	_ = filepath.WalkDir(root, func(at string, d fs.DirEntry, err error) error {
		switch {
		case j.interrupted():
			return fs.SkipAll
		case err != nil: // one that went meanwhile, as the copy has read them all
			return nil
		case d.IsDir() && filepath.Dir(at) == root && ourFolder(d.Name()):
			return fs.SkipDir
		case d.Type()&deviceMode != 0:
			if n++; n == 1 {
				first, _ = filepath.Rel(root, at)
			}
		}
		return nil
	})
	return first, n
}
