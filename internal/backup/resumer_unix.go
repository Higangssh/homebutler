//go:build !windows

package backup

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/Higangssh/homebutler/internal/util"
)

// suspendSignals would stop this process with containers paused, for as long as
// nobody types fg.
var suspendSignals = []os.Signal{syscall.SIGTSTP}

// resumeScript waits until its input ends and then resumes the containers it is
// given, each followed by the file that says it is paused. The word "not" before
// it takes the container whose ID follows off the list, and "done" means that
// there is nothing to do.
//
// It gives a docker pause that was on its way when homebutler was killed a moment
// to arrive, and a Docker that is being restarted five minutes.
const resumeScript = `trap '' HUP INT TERM
spared=' '
while read -r word id; do
  case $word in
  done) exit 0 ;;
  not) spared="$spared$id " ;;
  esac
done
try=0
while [ "$try" -lt 150 ]; do
  try=$((try+1))
  sleep 2
  n=$#
  while [ "$n" -gt 0 ]; do
    id=$1
    note=$2
    shift 2
    n=$((n-2))
    case $spared in *" $id "*) continue ;; esac
    if docker unpause "$id" >/dev/null 2>&1 || [ "$(docker inspect -f '{{.State.Paused}}' "$id" 2>/dev/null)" = false ]; then
      if [ -n "$note" ]; then rm -f -- "$note"; fi
    else
      set -- "$@" "$id" "$note"
    fi
  done
  if [ $# = 0 ]; then exit 0; fi
done
`

// startResumer starts a process that resumes the containers when this one is
// killed: its end closes the pipe, which is all that is left to notice then. It
// is in a session of its own, out of reach of what is sent to the terminal's or
// this process's group. A system that kills it along with this process, as
// systemd does with all of a unit, leaves the notes; see ResumeCutOff. A
// container that turns out not to be paused by this process is taken off its list
// with spare.
//
// A variable, so that no test starts one that could reach a real daemon.
var startResumer = func(pairs []string) (spare func(id string), done func()) {
	nothing := func(string) {}
	util.EnsureDockerHost()
	r, w, err := os.Pipe()
	if err != nil {
		return nothing, func() {}
	}
	cmd := exec.Command("sh", append([]string{"-c", resumeScript, "sh"}, pairs...)...)
	cmd.Stdin = r
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = cmd.Start()
	r.Close()
	if err != nil {
		w.Close()
		return nothing, func() {}
	}
	return func(id string) { _, _ = w.WriteString("not " + id + "\n") }, func() {
		_, _ = w.WriteString("done\n")
		w.Close()
		_ = cmd.Wait()
	}
}
