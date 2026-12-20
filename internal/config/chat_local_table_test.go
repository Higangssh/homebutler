package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The dashboard says whether an edited chat model counts as local before it
// is saved, with its own port of LocalAddress. Both are held to one table,
// so a change to either that the other does not follow fails here or in
// web/src/lib/settings/chat.test.js.
func TestLocalAddressMatchesTheDashboardTable(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "lib", "settings", "local-addresses.json"))
	if err != nil {
		t.Fatal(err)
	}
	var table []struct {
		URL   string `json:"url"`
		Local bool   `json:"local"`
	}
	if err := json.Unmarshal(data, &table); err != nil {
		t.Fatal(err)
	}
	if len(table) < 40 {
		t.Fatalf("table has %d rows; expected the full list", len(table))
	}
	for _, row := range table {
		if got := LocalAddress(row.URL); got != row.Local {
			t.Errorf("LocalAddress(%q) = %v, table says %v", row.URL, got, row.Local)
		}
	}
}
