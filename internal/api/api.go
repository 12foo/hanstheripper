// Package api is the HTTP interface. The embedded frontend is served from
// here as well, so the binary has no external asset files.
package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"

	"hanstheripper/frontend"
	"hanstheripper/internal/config"
	"hanstheripper/internal/pipeline"
	"hanstheripper/internal/store"
	"hanstheripper/internal/sysstat"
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
	// Store is the database the disc endpoints read.
	Store *store.DB
	// System reads the host readouts for the dashboard. A nil value reads
	// the live host, which is what the server wants; tests point it at
	// fixtures.
	System *sysstat.Reader
	// Shutdown is closed when the process is winding down. Handlers that hold
	// a connection open for as long as the client keeps it, such as the event
	// stream, return when it fires. http.Server.Shutdown does not cancel the
	// context of a request that is already running, so without this signal an
	// open stream makes the shutdown wait for its deadline. A nil channel
	// never fires, which is what the tests use.
	Shutdown <-chan struct{}
}

type server struct {
	opts Options

	// lookup holds the TMDB result the operator selected in the review view.
	// It lives in memory until the mapping is saved, so a search that is
	// abandoned or a result that is corrected leaves nothing in the database.
	lookupMu sync.Mutex
	lookup   *lookupSuggestion
}

// New returns the HTTP handler.
func New(opts Options) http.Handler {
	if opts.System == nil {
		opts.System = sysstat.New(sysstat.Options{})
	}
	s := &server{opts: opts}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /api/config", s.getConfig)
	mux.HandleFunc("PUT /api/config", s.putConfig)
	mux.HandleFunc("GET /api/config/check-video-format", s.checkVideoFormat)
	mux.HandleFunc("GET /api/language", s.getLanguage)

	mux.HandleFunc("GET /api/discs", s.listDiscs)
	mux.HandleFunc("GET /api/discs/{id}", s.getDisc)
	mux.HandleFunc("GET /api/discs/{id}/log", s.getDiscLog)
	mux.HandleFunc("GET /api/titles/{id}/log", s.getTitleLog)
	mux.HandleFunc("GET /api/discs/{id}/mapping", s.getDiscMapping)
	mux.HandleFunc("PUT /api/discs/{id}/mapping", s.putDiscMapping)
	mux.HandleFunc("POST /api/discs/{id}/mapping/lookup", s.lookupDiscTMDB)
	mux.HandleFunc("GET /api/tmdb/search", s.searchTMDB)
	mux.HandleFunc("POST /api/discs/scan", s.scanDisc)
	mux.HandleFunc("POST /api/hook/disc-inserted", s.scanDisc)
	mux.HandleFunc("GET /api/drive", s.getDrive)
	mux.HandleFunc("GET /api/system", s.getSystem)
	mux.HandleFunc("GET /api/events", s.streamEvents)
	mux.HandleFunc("POST /api/titles/{id}/retry", s.retryTitle)
	mux.HandleFunc("POST /api/discs/{id}/retry", s.retryDisc)
	mux.HandleFunc("POST /api/discs/{id}/reset", s.resetDisc)
	mux.HandleFunc("DELETE /api/discs/{id}", s.deleteDisc)

	notImplemented := func(w http.ResponseWriter, r *http.Request) {
		slog.Default().Debug("endpoint not implemented", "method", r.Method, "path", r.URL.Path)
		writeJSON(w, http.StatusNotImplemented, map[string]string{
			"error": "not implemented",
		})
	}

	for _, route := range []string{
		"PATCH /api/discs/{id}",
		"POST /api/discs/{id}/remap",
		"POST /api/discs/{id}/eject",
		"PATCH /api/titles/{id}",
		"POST /api/titles/{id}/split",
		"POST /api/dev/simulate-disc",
	} {
		mux.HandleFunc(route, notImplemented)
	}

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "unknown endpoint")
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

// writeError answers with the shape every failing endpoint uses: one message
// for the operator. Endpoints that report several problems use writeJSON with
// an explicit "problems" list instead.
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		// A client that closed the response, such as a browser tab leaving the
		// event stream, is not a server fault.
		slog.Default().Warn("write response", "error", err)
	}
}
