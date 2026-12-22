package update

import (
	"context"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"

	"github.com/Higangssh/homebutler/internal/backup"
)

var stopRequested atomic.Bool

// StopRequested reports whether an update took a signal that was meant to end
// this process. One with no signal handling of its own, such as `homebutler
// mcp`, asks after the update; see backup.StopRequested.
func StopRequested() bool { return stopRequested.Load() }

// untilSignal is a context that ends on the signals that ask a process to stop,
// none of which ends the process until letGo is called: the update has to be
// undone first, and a second Ctrl-C does not change that. backup.WaitIdle waits
// for it.
func untilSignal(ctx context.Context) (_ context.Context, letGo func()) {
	idle := backup.KeepAlive()
	ctx, cancel := context.WithCancel(ctx)
	ch := make(chan os.Signal, 1)
	for _, s := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		// Asking for one that is ignored would undo what nohup is for.
		if !signal.Ignored(s) {
			signal.Notify(ch, s)
		}
	}
	// A terminal that has gone away must not end it at the next line printed.
	pipe := make(chan os.Signal, 1)
	signal.Notify(pipe, syscall.SIGPIPE)
	go func() {
		select {
		case <-ch:
			stopRequested.Store(true)
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		cancel()
		signal.Stop(ch)
		signal.Stop(pipe)
		idle()
	}
}
