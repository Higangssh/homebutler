package mcp

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Higangssh/homebutler/internal/docker"
)

// maxLogBytes is the most log text docker_logs answers with. The whole answer
// goes into an agent's conversation: 100000 lines were 1.6 MB, which fills it,
// or which the client cuts without saying where. The default of 50 lines is a
// few KB.
const maxLogBytes = 64 << 10

// capLogs keeps the newest lines that fit in maxLogBytes, whole, and says what
// it left out. server is where the container is, empty for this machine.
func capLogs(r *docker.LogsResult, server string) *docker.LogsResult {
	if len(r.Logs) <= maxLogBytes {
		return r
	}
	all := strings.Count(r.Logs, "\n") + 1
	kept := r.Logs[len(r.Logs)-maxLogBytes:]
	what := ""
	if whole := r.Logs[len(r.Logs)-maxLogBytes-1] == '\n'; !whole {
		if _, after, found := strings.Cut(kept, "\n"); found {
			kept = after
		} else {
			// One line longer than the limit. Its end is better than nothing.
			for len(kept) > 0 && !utf8.RuneStart(kept[0]) {
				kept = kept[1:]
			}
			what = "Only the end of the newest line, which is longer than this answer may be"
		}
	}
	if what == "" {
		what = fmt.Sprintf("Only the newest %d of %d lines", strings.Count(kept, "\n")+1, all)
	}
	command := "homebutler docker logs " + r.Container + " " + r.Lines
	if server != "" {
		command += " --server " + server
	}
	cut := *r
	cut.Logs, cut.Truncated = kept, true
	cut.Note = fmt.Sprintf("%s: the answer is held to %d KB. Ask for fewer lines, or have the operator run %s for all of them.",
		what, maxLogBytes>>10, command)
	return &cut
}
