package mcp

import (
	"testing"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/testhome"
)

func TestBackupPausesUnlessToldNotTo(t *testing.T) {
	pauses := testhome.OneAppDocker(t)
	off := false
	for _, tc := range []struct {
		pause *bool
		args  map[string]any
		want  string
	}{
		{nil, map[string]any{}, "pause c1, unpause c1"},
		{nil, map[string]any{"no_pause": true}, ""},
		{&off, map[string]any{}, ""},
	} {
		s := NewServer(&config.Config{BackupDir: t.TempDir(), Backup: config.BackupConfig{Pause: tc.pause}}, "test")
		if _, err := s.executeTool("backup_create", tc.args); err != nil {
			t.Fatal(err)
		}
		if got := pauses(); got != tc.want {
			t.Errorf("%v: docker was told %q, want %q", tc.args, got, tc.want)
		}
	}
}
