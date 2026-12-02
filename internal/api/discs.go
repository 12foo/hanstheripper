package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/event"
	"hanstheripper/internal/pipeline"
	"hanstheripper/internal/store"
)

// discData is one disc as the interface sees it. The titles are included in
// the list response too: a scan records a handful of titles, and one request
// per disc would mean the interface has to stitch several responses together
// for no gain.
type discData struct {
	ID     string `json:"id"`
	Format string `json:"format"`
	Label  string `json:"label,omitempty"`
	State  string `json:"state"`
	Reason string `json:"state_reason,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Title  string `json:"title,omitempty"`
	Year   int    `json:"year,omitempty"`
	Season int    `json:"season,omitempty"`
	// TMDBID identifies the movie or show that was stored for this disc. The
	// review view needs it to continue the show of an earlier disc without
	// searching for that show again.
	TMDBID         int         `json:"tmdb_id,omitempty"`
	SelectionRule  string      `json:"selection_rule,omitempty"`
	LastSeenAt     string      `json:"last_seen_at,omitempty"`
	AnalyzeError   string      `json:"analyze_error,omitempty"`
	AnalyzeLogPath string      `json:"analyze_log_path,omitempty"`
	Notes          string      `json:"notes,omitempty"`
	CreatedAt      string      `json:"created_at,omitempty"`
	Titles         []titleData `json:"titles"`
	// Problems explains why a mapped disc cannot be ripped as it stands, for
	// example a title that the language rule would rip without audio. It is
	// derived from the stored stream list and the running configuration on
	// every request, so it follows a configuration change instead of going
	// stale in the database.
	Problems []string `json:"problems,omitempty"`
}

type titleData struct {
	ID             int64       `json:"id"`
	SourceFileName string      `json:"source_file_name"`
	DurationMS     int64       `json:"duration_ms"`
	SizeBytes      int64       `json:"size_bytes"`
	Chapters       int         `json:"chapters"`
	SegmentMap     []string    `json:"segment_map,omitempty"`
	Role           string      `json:"role"`
	Episode        int         `json:"episode,omitempty"`
	EpisodeTitle   string      `json:"episode_title,omitempty"`
	RipState       string      `json:"rip_state"`
	RipError       string      `json:"rip_error,omitempty"`
	RipLogPath     string      `json:"rip_log_path,omitempty"`
	PubState       string      `json:"pub_state"`
	PubError       string      `json:"pub_error,omitempty"`
	PubLogPath     string      `json:"pub_log_path,omitempty"`
	OutPath        string      `json:"out_path,omitempty"`
	PublishedPath  string      `json:"published_path,omitempty"`
	Tracks         []trackData `json:"tracks"`
	// Angle is the angle of a multi-angle DVD program, counting from one,
	// and absent for a title that has none. The form shows it so that the
	// operator can tell two copies of one episode apart.
	Angle int `json:"angle,omitempty"`
}

type trackData struct {
	Kind     string `json:"kind"`
	Codec    string `json:"codec,omitempty"`
	Language string `json:"language,omitempty"`
	Title    string `json:"title,omitempty"`
	Channels int    `json:"channels,omitempty"`
	Lossless bool   `json:"lossless,omitempty"`
	Forced   bool   `json:"forced,omitempty"`
	Default  bool   `json:"default,omitempty"`
	// Kept says whether the selection rule keeps this track. It is derived
	// from the stream list and the configuration, not stored, and it is what
	// the operator sees instead of choosing streams.
	Kept bool `json:"kept"`
}

// driveData is the state of the drive and of the scan the analyzer runs.
type driveData struct {
	Device       string              `json:"device"`
	Present      bool                `json:"present"`
	PresentError string              `json:"present_error,omitempty"`
	Scan         pipeline.ScanStatus `json:"scan"`
}

func discToData(disc domain.Disc, titles []domain.Title, cfg config.Config) discData {
	data := discData{
		ID:             disc.ID,
		Format:         string(disc.Format),
		Label:          disc.Label,
		State:          string(disc.State),
		Reason:         string(disc.Reason),
		Kind:           string(disc.Kind),
		Title:          disc.Title,
		Year:           disc.Year,
		Season:         disc.Season,
		TMDBID:         disc.TMDBID,
		SelectionRule:  disc.SelectionRule,
		LastSeenAt:     formatTime(disc.LastSeenAt),
		AnalyzeError:   disc.AnalyzeError,
		AnalyzeLogPath: disc.AnalyzeLogPath,
		Notes:          disc.Notes,
		CreatedAt:      formatTime(disc.CreatedAt),
		Titles:         make([]titleData, 0, len(titles)),
	}
	for _, title := range titles {
		data.Titles = append(data.Titles, titleToData(title, cfg))
		if title.Role == domain.RoleMain || title.Role == domain.RoleEpisode {
			if _, reason := keptStreams(title, cfg); reason != domain.ReasonNone {
				data.Problems = append(data.Problems, audioProblem(title, cfg))
			}
		}
	}
	return data
}

func titleToData(title domain.Title, cfg config.Config) titleData {
	data := titleData{
		ID:             title.ID,
		SourceFileName: title.SourceFileName,
		DurationMS:     title.Duration.Milliseconds(),
		SizeBytes:      title.SizeBytes,
		Role:           string(title.Role),
		Episode:        title.Episode,
		EpisodeTitle:   title.EpisodeTitle,
		RipState:       string(title.Rip),
		RipError:       title.RipError,
		RipLogPath:     title.RipLogPath,
		PubState:       string(title.Pub),
		PubError:       title.PubError,
		PubLogPath:     title.PubLogPath,
		OutPath:        title.OutPath,
		PublishedPath:  title.PublishedPath,
		Tracks:         []trackData{},
	}
	if title.Info != nil {
		data.Chapters = title.Info.Chapters
		data.SegmentMap = title.Info.SegmentMap
		data.Angle = title.Info.Angle
		kept, _ := keptStreams(title, cfg)
		for i, track := range title.Info.Tracks {
			data.Tracks = append(data.Tracks, trackData{
				Kind:     string(track.Kind),
				Codec:    track.Codec,
				Language: track.Language,
				Title:    track.Title,
				Channels: track.Channels,
				Lossless: track.Lossless,
				Forced:   track.Forced,
				Default:  track.Default,
				Kept:     i < len(kept) && kept[i],
			})
		}
	}
	return data
}

func formatTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func (s *server) requireStore(w http.ResponseWriter) (*store.DB, bool) {
	if s.opts.Store == nil {
		writeError(w, http.StatusInternalServerError, "no database is configured")
		return nil, false
	}
	return s.opts.Store, true
}

// listDiscs returns the discs, most recently seen first, optionally filtered
// by state.
func (s *server) listDiscs(w http.ResponseWriter, r *http.Request) {
	db, ok := s.requireStore(w)
	if !ok {
		return
	}

	state := domain.DiscState(r.URL.Query().Get("state"))
	discs, err := db.ListDiscs(r.Context(), state)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	result := make([]discData, 0, len(discs))
	for _, disc := range discs {
		titles, err := db.Titles(r.Context(), disc.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		result = append(result, s.discPayload(disc, titles))
	}
	writeJSON(w, http.StatusOK, map[string]any{"discs": result})
}

// getDisc returns one disc with its titles.
func (s *server) getDisc(w http.ResponseWriter, r *http.Request) {
	db, ok := s.requireStore(w)
	if !ok {
		return
	}

	id := r.PathValue("id")
	disc, err := db.Disc(r.Context(), id)
	if err != nil {
		if store.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "unknown disc")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	titles, err := db.Titles(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.discPayload(*disc, titles))
}

// getDiscLog returns the raw analysis log of one disc as plain text.
func (s *server) getDiscLog(w http.ResponseWriter, r *http.Request) {
	db, ok := s.requireStore(w)
	if !ok {
		return
	}

	disc, err := db.Disc(r.Context(), r.PathValue("id"))
	if err != nil {
		if store.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "unknown disc")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if disc.AnalyzeLogPath == "" {
		writeError(w, http.StatusNotFound, "no analysis log for this disc")
		return
	}

	content, err := os.ReadFile(disc.AnalyzeLogPath)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write(content)
}

// getTitleLog returns the raw log of the stage that failed for one title.
func (s *server) getTitleLog(w http.ResponseWriter, r *http.Request) {
	db, ok := s.requireStore(w)
	if !ok {
		return
	}

	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid title id")
		return
	}
	title, err := db.Title(r.Context(), id)
	if err != nil {
		if store.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "unknown title")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	path := ""
	switch {
	case title.Pub == domain.PubFailed:
		path = title.PubLogPath
	case title.Rip == domain.RipFailed:
		path = title.RipLogPath
	}
	if path == "" {
		writeError(w, http.StatusNotFound, "no failed log for this title")
		return
	}

	content, err := os.ReadFile(path)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write(content)
}

// scanDisc asks the analyzer to look at the disc that is in the drive. The
// request returns immediately: a scan takes as long as MakeMKV needs to read
// the title list, and the interface follows it over the event stream.
func (s *server) scanDisc(w http.ResponseWriter, r *http.Request) {
	if s.opts.App == nil {
		writeError(w, http.StatusInternalServerError, "no pipeline is running")
		return
	}
	s.opts.App.RequestScan()
	writeJSON(w, http.StatusAccepted, map[string]any{
		"scanning": true,
		"scan":     s.opts.App.ScanStatus(),
	})
}

// getDrive reports whether a disc is present and where the scan stands.
func (s *server) getDrive(w http.ResponseWriter, r *http.Request) {
	if s.opts.App == nil {
		writeError(w, http.StatusInternalServerError, "no pipeline is running")
		return
	}

	result := driveData{Scan: s.opts.App.ScanStatus()}
	drv := s.opts.App.Drive()
	if drv == nil {
		result.PresentError = "no drive is configured"
		writeJSON(w, http.StatusOK, result)
		return
	}

	result.Device = drv.Device()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	// Media, not Present: opening the device makes many drives load the tray,
	// which would pull a disc that was just ejected back in.
	present, err := drv.Media(ctx)
	if err != nil {
		result.PresentError = err.Error()
	}
	result.Present = present
	writeJSON(w, http.StatusOK, result)
}

// streamEvents is the server-sent event stream. Events are hints: the client
// re-reads the affected state after each one.
func (s *server) streamEvents(w http.ResponseWriter, r *http.Request) {
	if s.opts.App == nil {
		writeError(w, http.StatusInternalServerError, "no pipeline is running")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming is not supported")
		return
	}

	header := w.Header()
	header.Set("Content-Type", "text/event-stream")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	events, release := s.opts.App.Bus().Subscribe(r.Context())
	defer release()

	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.opts.Shutdown:
			// The server is winding down. Returning here is what lets shutdown
			// finish: it waits for running requests, and an event stream has no
			// reason of its own to end.
			return
		case event, open := <-events:
			if !open {
				return
			}
			payload, err := json.Marshal(eventPayload(event))
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, payload)
			flusher.Flush()
		case <-heartbeat.C:
			fmt.Fprint(w, ": heartbeat\n\n")
			flusher.Flush()
		}
	}
}

func eventPayload(event event.Event) map[string]any {
	payload := map[string]any{
		"type": event.Type,
		"at":   formatTime(event.At),
	}
	if event.DiscID != "" {
		payload["disc_id"] = event.DiscID
	}
	if event.TitleID != 0 {
		payload["title_id"] = event.TitleID
	}
	if event.Stage != "" {
		payload["stage"] = event.Stage
	}
	if event.Progress != nil {
		payload["progress"] = map[string]any{
			"done_ms":  event.Progress.Done.Milliseconds(),
			"total_ms": event.Progress.Total.Milliseconds(),
			"fraction": event.Progress.Fraction(),
		}
	}
	return payload
}
