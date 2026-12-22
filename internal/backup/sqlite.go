package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// An app answers its health check on a database it has not looked at closely: a
// login page needs none of the rows that are damaged. So a drill also asks
// SQLite, in a helper container, since the host may not have it.

// errDamaged is in the error of a drill that found a damaged database.
var errDamaged = errors.New("the data in the archive is damaged")

// sqliteLimit bounds the check of one app's databases.
const sqliteLimit = 10 * time.Minute

// maxDatabases is how many are checked. Each path is an argument.
const maxDatabases = 200

// fetchSQLite puts the sqlite3 program of Alpine in a folder of its own. The
// container that can reach the network for it sees none of the data.
func (j *job) fetchSQLite() (dir string, remove func() error, err error) {
	if dir, remove, err = j.temp("sqlite"); err != nil {
		return "", nil, err
	}
	_, err = j.helper(helperRun{
		mounts:  []string{dir + ":/tools"},
		network: true,
		script: helperWatchdog + `(apk add --no-cache sqlite >&2 && cp -L /usr/bin/sqlite3 /tools/ &&
ldd /usr/bin/sqlite3 | sed -n 's/.*=> \(\/[^ ]*\).*/\1/p' | while read -r lib; do cp -L "$lib" /tools/ || exit 1; done &&
chmod -R a+rX /tools) & wait $!`,
	})
	return dir, remove, err
}

// checkDatabases has SQLite check every database in the drill's copy of the
// data. It returns an error for one that is damaged; what could not be checked is
// a warning.
func (iso *drillIsolation) checkDatabases() error {
	found, err := findDatabases(iso.mountDir)
	if err != nil {
		iso.warn("the data could not be searched for SQLite databases (%v), so none was checked", err)
		return nil
	}
	if len(found) == 0 {
		return nil
	}
	if len(found) > maxDatabases {
		iso.warn("the data has %d SQLite databases, and only %d of them were checked", len(found), maxDatabases)
		found = found[:maxDatabases]
	}
	tools, err := iso.sqlite()
	if err != nil {
		if !iso.interrupted() {
			iso.warn("the SQLite databases in the data were not checked: the program for it could not be fetched (%v)", err)
		}
		return nil
	}
	out, err := iso.helper(helperRun{
		mounts: []string{tools + ":/tools:ro", iso.mountDir + ":/data"},
		script: helperWatchdog + sqliteScript,
		args:   found,
		limit:  sqliteLimit,
	})
	if iso.interrupted() {
		return iso.ctx.Err()
	}
	if err != nil {
		iso.warn("the SQLite databases in the data were not checked: %v", err)
		return nil
	}
	return iso.judge(found, out)
}

// sqliteScript checks each database it is given, and prints a line with "@@",
// its number and the exit code after what SQLite says. The lines of SQLite itself
// are indented, so that no name in a database can pass for one.
//
// The database is opened for writing, as the app will open it: SQLite then takes
// up what is in its log, and cannot read one that has a log otherwise.
const sqliteScript = `n=0
for f; do
  LD_LIBRARY_PATH=/tools /tools/sqlite3 -batch "/data/$f" 'PRAGMA integrity_check(100);' </dev/null >/tmp/said 2>&1 &
  wait $!; code=$?
  head -c 20000 /tmp/said | sed 's/^/ /'
  echo; echo "@@ $n $code"
  n=$((n+1))
done
`

func (iso *drillIsolation) warn(format string, args ...any) {
	iso.warnings = append(iso.warnings, fmt.Sprintf(format, args...))
}

// findDatabases lists the SQLite databases under dir, relative to it, by what
// their first bytes say.
func findDatabases(dir string) (found []string, err error) {
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		head := make([]byte, 16)
		if n, _ := f.Read(head); n == 16 && string(head) == "SQLite format 3\x00" {
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	return found, err
}

var (
	// databaseName is what apps call the database they use. Something else, such
	// as db.sqlite3.old or a dated copy, may have been put aside because it is
	// damaged.
	databaseName = regexp.MustCompile(`(?i)\.(db|db3|sqlite|sqlite3)$`)
	// sqliteNotFit is what this sqlite3 says when it is the wrong program for the
	// database: Plex and others build their own, with functions of their own.
	sqliteNotFit = regexp.MustCompile(`(?i)malformed database schema.*(unknown|syntax error|unrecognized|unsupported)|no such (module|function|collation|tokenizer)|unknown tokenizer|unsupported file format|unable to open|is locked|disk is full|disk I/O`)
	// sqliteDamage is what no sound database makes SQLite say, whatever else it
	// says, and however it ends.
	sqliteDamage = regexp.MustCompile(`(?i)^\*\*\* in database|^Tree \d+ |malformed|not a database`)
	// sqliteContent is a row the database's own rules would not take now. That
	// is how the app wrote it, and nothing is damaged.
	sqliteContent = regexp.MustCompile(`^(NULL value in|CHECK constraint failed in|(NUMERIC|TEXT|INT|REAL|BLOB|non-\w+) value in) `)
)

// judge reads what sqliteScript printed.
func (iso *drillIsolation) judge(found []string, out string) error {
	var damaged []string
	var said []string
	checked := 0
	for _, line := range strings.Split(out, "\n") {
		end, ok := strings.CutPrefix(line, "@@ ")
		if !ok {
			if line = strings.TrimSpace(line); line != "" && !sqliteContent.MatchString(line) {
				said = append(said, line)
			}
			continue
		}
		number, code, _ := strings.Cut(end, " ")
		i, err := strconv.Atoi(number)
		if err != nil || i != checked || i >= len(found) {
			break
		}
		checked++
		name, first := found[i], "SQLite ended with status "+code
		if len(said) > 0 {
			first = said[0]
			if strings.HasPrefix(first, "*** in database") && len(said) > 1 {
				first = said[1]
			}
		}
		notFit := slices.ContainsFunc(said, sqliteNotFit.MatchString)
		broken := slices.ContainsFunc(said, func(line string) bool {
			return sqliteDamage.MatchString(line) && !sqliteNotFit.MatchString(line)
		})
		switch {
		case code == "0" && (len(said) == 0 || slices.Equal(said, []string{"ok"})):
		case !broken && (code != "0" || notFit):
			iso.warn("%s was not checked: %s", name, first)
		case !databaseName.MatchString(name):
			iso.warn("%s is a damaged SQLite database (%s). By its name the app does not use it, so the drill went on", name, first)
		default:
			damaged = append(damaged, fmt.Sprintf("%s (%s)", name, first))
		}
		said = nil
	}
	if checked < len(found) {
		iso.warn("%s and what comes after it were not checked: SQLite did not get to them", found[checked])
	}
	if len(damaged) > 0 {
		return fmt.Errorf("%w: SQLite found errors in %s", errDamaged, strings.Join(damaged, ", "))
	}
	return nil
}
