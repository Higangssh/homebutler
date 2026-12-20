package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// The refusal carries its reasons as a list as well as a sentence. The
// sentence joins them with "; ", and a reason can quote a path or a URL with
// "; " in it, so a page splitting the sentence would show one reason as two.
func TestConfirmRefusalListsItsReasons(t *testing.T) {
	srv, _ := chatServer(t, "test-token")
	w := putChat(t, srv, `"allowed_users":[111,222],"model":{"provider":"openai","api_key":{"value":"sk-openai"}}`)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d %s", w.Code, w.Body)
	}
	var body struct {
		Error   string   `json:"error"`
		Reasons []string `json:"confirm_reasons"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Reasons) < 2 {
		t.Fatalf("expected each reason listed, got %q", body.Reasons)
	}
	if body.Error != strings.Join(body.Reasons, "; ")+". Send confirm=true to say that is what you meant" {
		t.Fatalf("the sentence and the list disagree: %q vs %q", body.Error, body.Reasons)
	}
}
