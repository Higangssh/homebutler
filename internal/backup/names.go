package backup

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Names of what a restore leaves on disk. The staging name is hidden and
// removed again; the name of the old data is meant to be seen.
const (
	stagePrefix  = ".homebutler-restore-"
	insidePrefix = ".homebutler-before-restore-"
	keptInfix    = ".before-restore-"
	keptLabel    = "homebutler.kept-for"
	// keptByLabel has the id of the restore that made the volume.
	keptByLabel = "homebutler.kept-by"
	stampLayout = "20060102-150405"
	// keptUnfinished marks a kept volume the copy into was cut short.
	keptUnfinished = ".homebutler-incomplete"
	// tempPrefix starts the name of the folder an archive is unpacked in.
	tempPrefix = "homebutler-restore-"
)

// What stands behind those prefixes. Both sides match the whole name, always:
// a folder that only begins like one of these is the app's, and is archived,
// restored, moved and kept like everything else the app has.
const (
	idPattern   = `\d+-[0-9a-f]{8}`        // job.id
	keptPattern = `\d{8}-\d{6}(-\d{1,2})?` // stampLayout, numbered by unusedName
)

var (
	stagingName = regexp.MustCompile(`^` + regexp.QuoteMeta(stagePrefix) + `(` + idPattern + `)$`)
	insideName  = regexp.MustCompile(`^` + regexp.QuoteMeta(insidePrefix) + keptPattern + `$`)
	jobID       = regexp.MustCompile(`^` + idPattern + `$`)
	keptStamp   = regexp.MustCompile(`^` + keptPattern + `$`)
	tempName    = regexp.MustCompile(`^` + regexp.QuoteMeta(tempPrefix) + `(` + idPattern + `)-\d+$`)
	lockName    = regexp.MustCompile(`^` + regexp.QuoteMeta(tempPrefix) + `(` + idPattern + `)\.lock$`)
	stagingIn   = regexp.MustCompile(regexp.QuoteMeta(stagePrefix) + idPattern)
	// helperName is the name job.helper gives a container.
	helperName = regexp.MustCompile(`^homebutler-(backup|restore|drill)-` + idPattern + `-\d+$`)
)

// ourFolder reports whether a restore gives this name to a folder inside a
// mount: its staging, or the old data of a mount it could not rename. A file or
// a link of such a name is the app's, and whoever asks looks at that first.
func ourFolder(name string) bool {
	return stagingName.MatchString(name) || insideName.MatchString(name)
}

// The same for a shell, which has no pattern for "digits only": stagingGlob
// finds candidates and the function staging decides. insideGlobs are exact.
var (
	stagingGlob = stagePrefix + "[0-9]*-" + strings.Repeat("[0-9a-f]", 8)
	insideGlobs = func() []string {
		stamp := insidePrefix + strings.Repeat("[0-9]", 8) + "-" + strings.Repeat("[0-9]", 6)
		return []string{stamp, stamp + "-[0-9]", stamp + "-[0-9][0-9]"}
	}()
	stagingFunc = `
staging() {
  if [ ! -d "$1" ] || [ -L "$1" ]; then return 1; fi
  case $1 in ` + stagingGlob + `) ;; *) return 1 ;; esac
  id=${1#` + stagePrefix + `}
  case ${id%-*} in *[!0-9]*) return 1 ;; esac
}
`
	// notInside is the same for find.
	notInside = ` ! \( -type d \( -name '` + strings.Join(insideGlobs, `' -o -name '`) + `' \) \)`
)

// ourNames picks from what a script printed the names it may have: one a line,
// and nothing else in it. The top of a volume is the app's to write to, so a
// name there can be anything, a second command included.
func ourNames(out string) []string {
	return slices.DeleteFunc(strings.Split(out, "\n"), func(name string) bool { return !ourFolder(name) })
}

// restoreRuns reports whether the restore that gave a staging folder its name is
// still running; see holdRestore.
func restoreRuns(staging string) bool {
	m := stagingName.FindStringSubmatch(filepath.Base(staging))
	return m != nil && restoreHeld(m[1])
}
