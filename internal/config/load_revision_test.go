package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// The values and the revision come from the same bytes. Under a writer
// swapping the file between two versions, every pair read must be one of the
// two versions: never the values of one with the revision of the other.
func TestLoadWithRevisionPairsValuesWithTheirOwnBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	versions := map[float64]string{}
	for _, cpu := range []float64{60, 70} {
		body := fmt.Sprintf("alerts:\n  cpu: %v\n", cpu)
		versions[cpu] = revisionOf([]byte(body)).String()
	}
	write := func(cpu float64) {
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(fmt.Sprintf("alerts:\n  cpu: %v\n", cpu)), 0o600); err != nil {
			t.Error(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Error(err)
		}
	}
	write(60)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
				write([]float64{60, 70}[i%2])
			}
		}
	}()
	for i := 0; i < 2000; i++ {
		cfg, rev, err := LoadWithRevision(path)
		if err != nil {
			continue
		}
		if want := versions[cfg.Alerts.CPU]; rev.String() != want {
			close(stop)
			wg.Wait()
			t.Fatalf("cpu %v came with the revision of the other version", cfg.Alerts.CPU)
		}
	}
	close(stop)
	wg.Wait()
}

// An editor that truncates and then writes leaves the file empty for a
// moment. Loading that moment as the defaults would swap every setting.
func TestLoadWithRevisionRefusesAnEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadWithRevision(path); err == nil {
		t.Fatal("an empty file loaded, as the defaults")
	}
}
