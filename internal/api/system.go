package api

import (
	"log/slog"
	"net/http"
)

// getSystem answers the host readouts the dashboard shows. The interface polls
// it every few seconds, so it stays a plain request per poll: one poll reads a
// few small files under /proc and /sys and runs one statfs, which is noise
// next to a rip or an encode. A missing sensor or staging directory is an
// absent value in the response, not an error.
func (s *server) getSystem(w http.ResponseWriter, r *http.Request) {
	// The staging directory follows the configuration in force, so a change
	// in the editor moves the readout without a restart.
	var stagingDir string
	if s.opts.Config != nil {
		stagingDir = s.opts.Config.Current().StagingDir
	}

	snapshot, err := s.opts.System.Sample(stagingDir)
	if err != nil {
		slog.Default().Error("read system statistics", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": "the system statistics could not be read",
		})
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}
