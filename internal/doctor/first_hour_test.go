package doctor

import (
	"strings"
	"testing"

	"github.com/Higangssh/homebutler/internal/inventory"
)

// Doctor's next step for Docker not answering was to run doctor.
func TestWhatStoppedDoctorIsNotAnsweredWithDoctor(t *testing.T) {
	r := &Result{}
	checkCollectionWarnings(r, &inventory.Inventory{Warnings: []string{"docker: this user may not use Docker: permission denied"}})
	got := findingsFor(r, "incomplete")
	if len(got) != 1 || got[0].Command != "" || got[0].Tool != "" || got[0].Runner != "" {
		t.Fatalf("the finding still sends people round in a circle: %+v", got)
	}
	if !strings.Contains(got[0].Detail, "may not use Docker") {
		t.Errorf("the cause is lost: %+v", got[0])
	}
}
