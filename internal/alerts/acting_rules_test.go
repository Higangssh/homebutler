//go:build !windows

package alerts

import (
	"strings"
	"testing"
	"time"

	"github.com/Higangssh/homebutler/internal/deliberate"
)

// A rule that looks while homebutler restarts or replaces a container would
// restart it in the middle of that, and send a notification.
func TestARuleLeavesAContainerHomebutlerIsRestartingAlone(t *testing.T) {
	useRunner(t, &fakeRunner{})
	rule := Rule{Name: "heal", Metric: "container", Watch: []string{"app"}, Action: "restart"}
	for _, state := range []string{"exited", "dead", "created", ""} {
		useDeliberateDir(t)
		states := map[string]string{"app": state}
		if state == "" {
			states = nil // between the old container and the new one
		}
		restarts := dockerWith(t, states)
		done := deliberate.Begin("install", "app", time.Now().Add(-time.Hour))
		if out := evaluateOnce(rule); strings.Contains(out, "triggered") || !strings.Contains(out, "not checked: heal") || restarts() != "" {
			t.Errorf("%q: restarted %q and said\n%s", state, restarts(), out)
		}
		check := func() bool {
			ch := make(chan Event, 20)
			prev := newPrevState()
			prev.containers["app"] = "running"
			checkAndEmit(WatchConfig{}, prev, ch)
			close(ch)
			said := false
			for e := range ch {
				said = said || e.Resource == "container:app"
			}
			return said
		}
		if check() {
			t.Errorf("%q: watch start reported it", state)
		}
		done(false)
		time.Sleep(20 * time.Millisecond)
		if state != "" && !check() {
			t.Errorf("%q, after it failed: watch start said nothing", state)
		}
		if out := evaluateOnce(rule); !strings.Contains(out, "triggered") || restarts() != "app" {
			t.Errorf("%q, after it failed: restarted %q and said\n%s", state, restarts(), out)
		}
	}
}
