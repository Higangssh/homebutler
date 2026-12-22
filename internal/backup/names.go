package backup

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/Higangssh/homebutler/internal/util"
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
	stagingIn   = regexp.MustCompile(regexp.QuoteMeta(stagePrefix) + idPattern)
)

// ourFolder reports whether a restore gives this name to a folder inside a
// mount: its staging, or the old data of a mount it could not rename.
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
  case $1 in ` + stagingGlob + `) ;; *) return 1 ;; esac
  id=${1#` + stagePrefix + `}
  case ${id%-*} in *[!0-9]*) return 1 ;; esac
}
`
	// notInside is for find, and noInside for tar.
	notInside = func() string {
		var b strings.Builder
		for _, g := range insideGlobs {
			b.WriteString(" ! -name '" + g + "'")
		}
		return b.String()
	}()
	noInside = func() string {
		var b strings.Builder
		for _, g := range insideGlobs {
			b.WriteString(" --exclude './" + g + "'")
		}
		return b.String()
	}()
)

// ourNames picks from what a script printed the names it may have: one a line,
// and nothing else in it. The top of a volume is the app's to write to, so a
// name there can be anything, a second command included.
func ourNames(out string) []string {
	return slices.DeleteFunc(strings.Split(out, "\n"), func(name string) bool { return !ourFolder(name) })
}

// restoring has the ids of the restores that run in this process.
var restoring sync.Map

// restoreRuns reports whether the restore that gave a staging folder its name is
// still running. ownerRuns answers for a process number alone, which is enough
// to leave something be. This is asked before a job is refused, and a number
// that has gone to another program since would refuse it for good.
func restoreRuns(staging string) bool {
	m := stagingName.FindStringSubmatch(filepath.Base(staging))
	if m == nil {
		return false
	}
	if _, here := restoring.Load(m[1]); here {
		return true
	}
	return ownerRuns(m[1]) && util.SameProgram(pidOf(m[1]))
}
