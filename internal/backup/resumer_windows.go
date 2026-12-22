//go:build windows

package backup

import "os"

var suspendSignals []os.Signal

// startResumer does nothing here: the notes are what is left of a backup that was
// killed; see ResumeCutOff.
var startResumer = func([]string) (spare func(string), done func()) { return func(string) {}, func() {} }
