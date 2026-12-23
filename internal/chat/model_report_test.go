package chat

import (
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/capability"
)

// offeredTool is what the model is told about one tool.
func offeredTool(t *testing.T, h *harness, name string) capability.Definition {
	t.Helper()
	for _, d := range h.bot.offeredTools() {
		if d.Name == name {
			return d
		}
	}
	t.Fatalf("%s is not offered", name)
	return capability.Definition{}
}

// Marked as something the user has to approve, report went unused when they
// asked what changed, and the answer was that nothing had.
func TestAModelIsNotToldThatAReadNeedsApproval(t *testing.T) {
	for _, risk := range []capability.Risk{capability.RiskRead, capability.RiskWrite, capability.RiskDestructive} {
		t.Run(string(risk), func(t *testing.T) {
			h, _ := modelHarness(t, ProviderAnthropic, risk, false)
			if d := offeredTool(t, h, "report"); strings.Contains(d.Description, "Proposal only") {
				t.Errorf("report is offered as a proposal: %s", d.Description)
			}
			update := offeredTool(t, h, "install_update").Description
			switch {
			case risk != capability.RiskDestructive && strings.Contains(update, "Proposal only"):
				t.Errorf("a dry run is offered as a proposal: %s", update)
			case risk == capability.RiskDestructive && !strings.HasPrefix(update, "Proposal only, unless dry_run is true"):
				t.Errorf("install_update does not say which call needs an approval: %s", update)
			}
			if risk != capability.RiskRead {
				if d := offeredTool(t, h, "docker_restart"); !strings.HasPrefix(d.Description, "Proposal only: ") {
					t.Errorf("a restart is not offered as a proposal: %s", d.Description)
				}
			}
		})
	}
}

func TestAModelsReportRunsAtOnceAndSavesNothing(t *testing.T) {
	bothShapes(t, func(t *testing.T, kind string) {
		for _, risk := range []capability.Risk{capability.RiskRead, capability.RiskWrite, capability.RiskDestructive} {
			for name, args := range map[string]map[string]any{"no arguments": {}, "keep": {"keep": 5}, "no_save": {"no_save": true}} {
				t.Run(string(risk)+" "+name, func(t *testing.T) {
					h, _ := modelHarness(t, kind, risk, false, call("report", args), say("vaultwarden was replaced."))
					h.deliver(message(alice, aliceDM, "what changed?"))
					runs := h.tools.executed()
					if len(runs) != 1 || runs[0].Tool != "report" || runs[0].Args["no_save"] != true || runs[0].Risk != capability.RiskRead {
						t.Fatalf("ran %+v", runs)
					}
					if n := h.proposals(); n != 0 {
						t.Errorf("%d proposal(s) for a read", n)
					}
				})
			}
		}
	})
}

// Saving moves what later reports compare against, so it still takes a tap.
func TestAModelsReportThatSavesIsProposed(t *testing.T) {
	h, _ := modelHarness(t, ProviderAnthropic, capability.RiskWrite, false,
		call("report", map[string]any{"no_save": false}), say("It waits for your approval."))
	h.deliver(message(alice, aliceDM, "save a report snapshot"))
	if runs := h.tools.executed(); len(runs) != 0 {
		t.Fatalf("saved without approval: %+v", runs)
	}
	if n := h.proposals(); n != 1 {
		t.Fatalf("%d proposals, want 1", n)
	}
}
