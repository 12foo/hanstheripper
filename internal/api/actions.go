package api

import (
	"errors"
	"net/http"
	"strconv"

	"hanstheripper/internal/pipeline"
	"hanstheripper/internal/store"
)

// retryTitle resets one failed title so its stage runs again.
func (s *server) retryTitle(w http.ResponseWriter, r *http.Request) {
	if s.opts.App == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "no pipeline is running"})
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid title id"})
		return
	}

	if err := s.opts.App.RetryTitle(r.Context(), id); err != nil {
		writeActionError(w, err, "unknown title")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"retried": 1})
}

// retryDisc retries every failed title of one disc.
func (s *server) retryDisc(w http.ResponseWriter, r *http.Request) {
	if s.opts.App == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "no pipeline is running"})
		return
	}

	count, err := s.opts.App.RetryDisc(r.Context(), r.PathValue("id"))
	if err != nil {
		writeActionError(w, err, "unknown disc")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"retried": count})
}

// resetDisc stops the work on a mapped disc, removes its staging files, and
// puts it back into review without a mapping. Published files in the library
// are not touched.
func (s *server) resetDisc(w http.ResponseWriter, r *http.Request) {
	if s.opts.App == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "no pipeline is running"})
		return
	}

	if err := s.opts.App.ResetDisc(r.Context(), r.PathValue("id")); err != nil {
		writeActionError(w, err, "unknown disc")
		return
	}
	// A TMDB result the operator selected for this disc describes the mapping
	// that was just cleared, so it must not be applied to the next one.
	s.forgetLookup(r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// deleteDisc removes a disc, its titles, and its working files. Published
// files in the library are not touched.
func (s *server) deleteDisc(w http.ResponseWriter, r *http.Request) {
	if s.opts.App == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "no pipeline is running"})
		return
	}

	if err := s.opts.App.DeleteDisc(r.Context(), r.PathValue("id")); err != nil {
		writeActionError(w, err, "unknown disc")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeActionError maps the action errors to status codes: a missing row is a
// 404, a state that cannot be acted on is a 409, and everything else is a
// server problem.
func writeActionError(w http.ResponseWriter, err error, notFound string) {
	switch {
	case store.IsNotFound(err):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": notFound})
	case errors.Is(err, pipeline.ErrNotRetryable), errors.Is(err, store.ErrDiscBusy),
		errors.Is(err, pipeline.ErrNotResettable):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
}
