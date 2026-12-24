package backup

import (
	"strings"
	"testing"
)

func TestADrillNamesTheAppsItCanCheckAndCountsTheOthers(t *testing.T) {
	err := CheckDrillable("notes")
	if err == nil || !strings.Contains(err.Error(), "a service in its Compose file") || !strings.Contains(err.Error(), "adguard-home, ") || !strings.Contains(err.Error(), ", vaultwarden") {
		t.Errorf("err = %v", err)
	}
	r := DrillReport{Total: 1, Passed: 1, Results: []DrillResult{{App: "gitea", Passed: true}}, NotDrilled: []NotDrilled{{Service: "x\n  ✅ y\x1b[2J", Reason: "no"}}}
	if out := r.String(); !strings.Contains(out, "Result: 1/1 passed, 1 not drilled\n") || !strings.Contains(out, "x?  ✅ y?[2J") {
		t.Errorf("%s", out)
	}
	r.NotDrilled = nil
	if out := r.String(); !strings.Contains(out, "Result: 1/1 passed\n") {
		t.Errorf("%s", out)
	}
}
