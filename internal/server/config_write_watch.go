package server

import (
	"net/http"
	"os"
	"strings"

	"github.com/Higangssh/homebutler/internal/config"
)

// watchSettings is the watch section as the dashboard shows it and sends it
// back. notify_on is the only mode it speaks: on_incident and on_flapping are
// what notify_on replaced, and a form offering both would be offering two
// answers to one question.
type watchSettings struct {
	Notify    watchNotifySettings    `json:"notify"`
	Flapping  watchFlappingSettings  `json:"flapping"`
	Retention watchRetentionSettings `json:"retention"`
}

type watchNotifySettings struct {
	Enabled  bool   `json:"enabled"`
	NotifyOn string `json:"notify_on"`
	Cooldown string `json:"cooldown"`
}

type watchFlappingSettings struct {
	ShortWindow    string `json:"short_window"`
	ShortThreshold int    `json:"short_threshold"`
	LongWindow     string `json:"long_window"`
	LongThreshold  int    `json:"long_threshold"`
}

type watchRetentionSettings struct {
	// MaxIncidents is -1 when every incident is kept.
	MaxIncidents int `json:"max_incidents"`
}

func watchSettingsOf(cfg *config.Config) watchSettings {
	w := cfg.Watch
	return watchSettings{
		Notify: watchNotifySettings{
			Enabled:  w.Notify.Enabled,
			NotifyOn: w.Notify.NotifyOn,
			Cooldown: w.Notify.Cooldown,
		},
		Flapping: watchFlappingSettings{
			ShortWindow:    config.FormatDuration(w.Flapping.ShortWindow),
			ShortThreshold: w.Flapping.ShortThreshold,
			LongWindow:     config.FormatDuration(w.Flapping.LongWindow),
			LongThreshold:  w.Flapping.LongThreshold,
		},
		Retention: watchRetentionSettings{MaxIncidents: config.WatchRetentionSetting(w.Retention)},
	}
}

type watchRequest struct {
	Revision  string               `json:"revision"`
	Notify    *watchNotifyInput    `json:"notify,omitempty"`
	Flapping  *watchFlappingInput  `json:"flapping,omitempty"`
	Retention *watchRetentionInput `json:"retention,omitempty"`
}

type watchNotifyInput struct {
	Enabled  *bool   `json:"enabled,omitempty"`
	NotifyOn *string `json:"notify_on,omitempty"`
	Cooldown *string `json:"cooldown,omitempty"`
}

type watchFlappingInput struct {
	ShortWindow    *string `json:"short_window,omitempty"`
	ShortThreshold *int    `json:"short_threshold,omitempty"`
	LongWindow     *string `json:"long_window,omitempty"`
	LongThreshold  *int    `json:"long_threshold,omitempty"`
}

type watchRetentionInput struct {
	MaxIncidents *int `json:"max_incidents,omitempty"`
}

func (req watchRequest) patch() *config.WatchPatch {
	p := &config.WatchPatch{}
	if n := req.Notify; n != nil {
		p.Enabled, p.NotifyOn, p.Cooldown = n.Enabled, n.NotifyOn, n.Cooldown
	}
	if f := req.Flapping; f != nil {
		p.ShortWindow, p.ShortThreshold = f.ShortWindow, f.ShortThreshold
		p.LongWindow, p.LongThreshold = f.LongWindow, f.LongThreshold
	}
	if r := req.Retention; r != nil {
		p.MaxIncidents = r.MaxIncidents
	}
	return p
}

func (s *Server) handleSaveWatch(w http.ResponseWriter, r *http.Request) {
	var req watchRequest
	if !decodeSave(w, r, &req) {
		return
	}
	patch := config.Patch{Watch: req.patch()}
	if patch.IsEmpty() {
		writeError(w, http.StatusBadRequest, "nothing to change")
		return
	}

	// Read before the save so the answer can say what it rewrote. A file that
	// changes in between is refused as stale by the save itself.
	var notices []string
	if req.Notify != nil {
		if data, err := os.ReadFile(s.config().Path); err == nil {
			if legacy := config.LegacyWatchKeys(data); len(legacy) > 0 {
				notices = append(notices, "Replaced "+strings.Join(legacy, ", ")+" with a watch.notify block that sets notify_on, which is what they meant. watch acts on the same settings as before.")
			}
		}
	}

	// watch reads these when it starts.
	s.applySave(w, req.Revision, patch, []string{"watch"}, notices...)
}

func (s *Server) demoSaveWatch(w http.ResponseWriter, r *http.Request) {
	var req watchRequest
	if !decodeSave(w, r, &req) {
		return
	}
	if req.Revision != demoRevision {
		writeError(w, http.StatusConflict, "the config file changed on disk since this page loaded it; reload before saving")
		return
	}
	patch := config.Patch{Watch: req.patch()}
	if patch.IsEmpty() {
		writeError(w, http.StatusBadRequest, "nothing to change")
		return
	}
	// The demo has no file, but a value the real save would refuse is refused
	// here too, so the form's error path can be looked at.
	if err := patch.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, saveResponse{Saved: true, Revision: demoRevision, RestartNeeded: []string{"watch"}})
}
