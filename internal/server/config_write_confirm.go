package server

import (
	"crypto/hmac"
	"net/http"
	"os"
	"strings"

	"github.com/Higangssh/homebutler/internal/config"
	"gopkg.in/yaml.v3"
)

// confirmAgainstDisk decides whether a save needs confirm=true, judged
// against the config file as it is on disk rather than the copy serve holds.
//
// serve's copy is the file as it was when serve last read it, and a page can
// have been built from a newer one: GET /api/config hands out the revision of
// the file on disk. A check against the copy could call a change "already
// there" that the file does not have. The file is read once, its revision
// has to be the one the request carries, and the check reads those same
// bytes; config.Save refuses to write if the file moves after that.
//
// reasons are what needed confirming, for the answer's notices. ok is false
// when an error has already been written.
func (s *Server) confirmAgainstDisk(w http.ResponseWriter, revision string, confirm bool, check func(onDisk *config.Config) []string) (reasons []string, ok bool) {
	if revision == "" {
		writeError(w, http.StatusBadRequest, "the request did not carry the revision it was made against")
		return nil, false
	}
	path := s.config().Path
	before, _ := config.ReadRevision(path)
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		writeError(w, http.StatusInternalServerError, "the config file could not be read")
		return nil, false
	}
	after, _ := config.ReadRevision(path)
	if before != after || !hmac.Equal([]byte(s.revisionToken(after)), []byte(revision)) {
		writeError(w, http.StatusConflict, "the config file changed on disk since this page loaded it; reload before saving")
		return nil, false
	}
	var onDisk config.Config
	if err := yaml.Unmarshal(data, &onDisk); err != nil {
		writeError(w, http.StatusBadRequest, "failed to parse config: "+err.Error())
		return nil, false
	}
	reasons = check(&onDisk)
	if len(reasons) > 0 && !confirm {
		writeError(w, http.StatusBadRequest, strings.Join(reasons, "; ")+". Send confirm=true to say that is what you meant")
		return nil, false
	}
	return reasons, true
}
