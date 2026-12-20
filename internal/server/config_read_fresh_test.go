package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
)

const handEditedConfig = `servers:
  - name: local
    host: 127.0.0.1
    local: true
alerts:
  cpu: 60
  memory: 50
  disk: 90
`

func readConfig(t *testing.T, srv *Server) (alerts map[string]any, revision string) {
	t.Helper()
	var body struct {
		Alerts   map[string]any `json:"alerts"`
		Revision string         `json:"revision"`
	}
	if err := json.Unmarshal(do(t, srv, "GET", "/api/config", "").Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Alerts, body.Revision
}

// GET /api/config answered from the config serve loaded at start, with the
// revision read from disk. After a hand edit that was the old values under the
// new revision, so the page's next save passed the staleness check and wrote
// its view of the file over the edit.
func TestConfigAfterAHandEditIsTheEditedFile(t *testing.T) {
	srv, path := writableServer(t)
	_, before := readConfig(t, srv)

	if err := os.WriteFile(path, []byte(handEditedConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	alerts, after := readConfig(t, srv)
	if after == "" || after == before {
		t.Fatalf("expected a new revision after the hand edit, got %q (was %q)", after, before)
	}
	if alerts["cpu"] != 60.0 || alerts["memory"] != 50.0 {
		t.Fatalf("expected the hand-edited values, got cpu %v memory %v", alerts["cpu"], alerts["memory"])
	}
}

// The dashboard's "Reload and keep my changes", against a real file and no
// mocks: the page holds a revision, the file is edited by hand, the save is
// refused, the page reads the config again and sees the edit (which is what
// lets it flag a field that changed on disk), and the save it then sends
// changes only what it sent.
func TestReloadAfterAConflictKeepsTheHandEdit(t *testing.T) {
	srv, path := writableServer(t)
	alerts, page := readConfig(t, srv)
	if alerts["cpu"] != 90.0 {
		t.Fatalf("unexpected starting cpu %v", alerts["cpu"])
	}

	if err := os.WriteFile(path, []byte(handEditedConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	if w := do(t, srv, "PUT", "/api/config/alerts", fmt.Sprintf(`{"revision":%q,"disk":95}`, page)); w.Code != http.StatusConflict {
		t.Fatalf("expected 409 for a save over a hand edit, got %d: %s", w.Code, w.Body)
	}

	alerts, page = readConfig(t, srv)
	if alerts["cpu"] != 60.0 {
		t.Fatalf("the re-read after a conflict still shows cpu %v; the page cannot flag the change", alerts["cpu"])
	}

	if w := do(t, srv, "PUT", "/api/config/alerts", fmt.Sprintf(`{"revision":%q,"disk":95}`, page)); w.Code != http.StatusOK {
		t.Fatalf("expected the save after reloading to go through, got %d: %s", w.Code, w.Body)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cpu: 60", "memory: 50", "disk: 95"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("expected %q in the file after the save, got:\n%s", want, data)
		}
	}
}

// A config file deleted while serve runs has nothing to save to. That is said
// as no file, not as a file that does not load.
func TestConfigDeletedWhileServing(t *testing.T) {
	srv, path := writableServer(t)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Revision  string `json:"revision"`
		LoadError string `json:"load_error"`
	}
	if err := json.Unmarshal(do(t, srv, "GET", "/api/config", "").Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Revision != "" || got.LoadError != "" {
		t.Fatalf("expected neither a revision nor a load_error, got %q / %q", got.Revision, got.LoadError)
	}
}

// A file that does not load as it stands gets no revision, so nothing can be
// saved over a file serve has not read, and the answer says why, without
// quoting the value the parser choked on: it can be a credential.
func TestConfigThatDoesNotLoadGetsNoRevision(t *testing.T) {
	srv, path := writableServer(t)
	for name, body := range map[string]string{
		"broken yaml": "alerts: [this is not\n",
		"wrong type":  "alerts:\n  cpu: sk-secret-value\n",
		"empty":       "",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		var got struct {
			Revision  string         `json:"revision"`
			LoadError string         `json:"load_error"`
			Alerts    map[string]any `json:"alerts"`
		}
		raw := do(t, srv, "GET", "/api/config", "").Body.Bytes()
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got.Revision != "" || got.LoadError == "" {
			t.Errorf("%s: expected no revision and a load_error, got %q / %q", name, got.Revision, got.LoadError)
		}
		if strings.Contains(string(raw), "sk-secr") {
			t.Errorf("%s: the value the parser refused was served: %s", name, got.LoadError)
		}
		// The running config is what serve last loaded, not the defaults.
		if got.Alerts["cpu"] != 90.0 {
			t.Errorf("%s: serve swapped its config for one it could not load: cpu %v", name, got.Alerts["cpu"])
		}
	}
}

// A save reads the file back once, so the config it keeps and the revision it
// answers with are of the same bytes. Under a writer racing the saves, every
// revision handed out must always come with the same values.
func TestRevisionsNeverCarryTwoSetsOfValues(t *testing.T) {
	srv, path := writableServer(t)
	seen := map[string]float64{}
	var wg sync.WaitGroup
	defer wg.Wait()
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body := fmt.Sprintf("alerts:\n  cpu: %d\n  memory: 85\n  disk: 90\n", 50+i%3)
			tmp := path + ".tmp"
			_ = os.WriteFile(tmp, []byte(body), 0o600)
			_ = os.Rename(tmp, path)
		}(i)
		alerts, rev := readConfig(t, srv)
		if rev == "" {
			continue
		}
		cpu, _ := alerts["cpu"].(float64)
		if prev, ok := seen[rev]; ok && prev != cpu {
			t.Fatalf("revision %s came with cpu %v and with cpu %v", rev[:8], prev, cpu)
		}
		seen[rev] = cpu
	}
}
