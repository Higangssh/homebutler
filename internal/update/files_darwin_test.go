package update

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// A file nobody may move or remove would stop a rollback half way. On Linux it
// takes root to make one, so this is seen here only.
func TestALockedFileIsRefused(t *testing.T) {
	j := fileJob{Op: opMeasure, Dir: t.TempDir(), Units: []string{"data"}}
	locked := filepath.Join(j.Dir, "data", "wal")
	if err := os.Mkdir(filepath.Dir(locked), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(locked, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for flag, says := range map[int]string{unix.UF_IMMUTABLE: "data/wal is immutable", unix.UF_APPEND: "data/wal is append-only", 0: ""} {
		if err := unix.Chflags(locked, flag); err != nil {
			t.Fatal(err)
		}
		_, err := j.do(context.Background())
		if (err != nil) != (says != "") || err != nil && !strings.Contains(err.Error(), says) {
			t.Errorf("%q: %v", says, err)
		}
	}
	_ = unix.Chflags(locked, 0)
}
