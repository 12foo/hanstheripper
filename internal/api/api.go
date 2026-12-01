// Package api is the HTTP interface. The embedded frontend is served from
// here as well, so the binary has no external asset files.
package api

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"hanstheripper/frontend"
	"hanstheripper/internal/config"
	"hanstheripper/internal/pipeline"
)

// Options is what the handler needs from the running server.
type Options struct {
	// App is the pipeline that applies a saved configuration at runtime.
	App *pipeline.App
	// Config is the configuration currently in force. It is shared with the
	// pipeline, so both always see the same values.
	Config *config.Store
	// ConfigPath is the TOML file that the configuration editor reads and
	// writes.
	ConfigPath string
}

type server struct {
	opts Options
}

// New returns the HTTP handler.
func New(opts Options) http.Handler {
	s := &server{opts: opts}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /api/config", s.getConfig)
	mux.HandleFunc("PUT /api/config", s.putConfig)
	mux.HandleFunc("GET /api/config/check-video-format", s.checkVideoFormat)

	notImplemented := func(w http.ResponseWriter, r *http.Request) {
		slog.Default().Debug("endpoint not implemented", "method", r.Method, "path", r.URL.Path)
		writeJSON(w, http.StatusNotImplemented, map[string]string{
			"error": "not implemented",
		})
	}

	for _, route := range []string{
		"POST /api/hook/disc-inserted",
		"POST /api/discs/scan",
		"GET /api/discs",
		"GET /api/discs/{id}",
		"PATCH /api/discs/{id}",
		"GET /api/discs/{id}/log",
		"POST /api/discs/{id}/remap",
		"POST /api/discs/{id}/eject",
		"DELETE /api/discs/{id}",
		"PATCH /api/titles/{id}",
		"POST /api/titles/{id}/split",
		"POST /api/titles/{id}/retry",
		"GET /api/events",
		"POST /api/dev/simulate-disc",
	} {
		mux.HandleFunc(route, notImplemented)
	}

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown endpoint"})
	})
	mux.Handle("/", staticHandler())

	return mux
}

// staticHandler serves the frontend. A frontend directory next to the
// executable takes precedence over the embedded copy, which makes it possible
// to change the interface without rebuilding. Assets are not content-hashed,
// so the browser must revalidate them.
func staticHandler() http.Handler {
	source := frontend.NewSource()
	if source.DiskDir != "" {
		slog.Default().Info("serving frontend from disk", "dir", source.DiskDir)
	}

	files := http.FileServerFS(source.Files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.Default().Error("write response", "error", err)
	}
}
