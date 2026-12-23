package mcp

import (
	"context"
	"slices"
	"testing"

	"github.com/Higangssh/homebutler/internal/config"
	"github.com/Higangssh/homebutler/internal/update"
)

func TestUpdateCheckSinceABackup(t *testing.T) {
	oldAhead, oldBack, oldRemote := lookAhead, lookBack, runRemote
	t.Cleanup(func() { lookAhead, lookBack, runRemote = oldAhead, oldBack, oldRemote })
	lookAhead = func(context.Context, string) ([]update.Outlook, error) {
		t.Error("it looked ahead")
		return nil, nil
	}
	asked := ""
	lookBack = func(_ context.Context, name, dir string) (*update.SinceBackup, error) {
		asked = name + " " + dir
		return &update.SinceBackup{Project: name, Result: update.Look}, nil
	}
	s := &Server{cfg: &config.Config{BackupDir: "/b"}}
	got, err := s.executeTool("update_check", map[string]any{"project": "paper", "since_backup": true})
	out, ok := got.(update.Outlooks)
	if err != nil || !ok || asked != "paper /b" || out.Projects == nil || len(out.Projects) != 0 || out.SinceBackup.Result != update.Look {
		t.Errorf("%+v, %v, asked %q", got, err, asked)
	}

	var ran []string
	runRemote = func(_ *config.ServerConfig, args ...string) ([]byte, error) {
		ran = args
		return []byte(`{"projects":[],"since_backup":{"project":"paper","result":"look"}}`), nil
	}
	if _, err := s.executeRemote(&config.ServerConfig{Name: "nas"}, "update_check", map[string]any{"project": "paper", "since_backup": true}); err != nil || !slices.Equal(ran, []string{"update", "--check", "--json", "paper", "--since-backup"}) {
		t.Errorf("ran %q, %v", ran, err)
	}

	ran = nil
	if _, err := s.executeTool("update_check", map[string]any{"since_backup": true}); err == nil {
		t.Error("every project was compared")
	}
	if _, err := s.executeRemote(&config.ServerConfig{Name: "nas"}, "update_check", map[string]any{"since_backup": true}); err == nil || ran != nil {
		t.Errorf("ran %q", ran)
	}
}
