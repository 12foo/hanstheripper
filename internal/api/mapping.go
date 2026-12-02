package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/event"
	"hanstheripper/internal/mapping"
	"hanstheripper/internal/selection"
	"hanstheripper/internal/store"
)

// decisionData is the mapping of one disc as the interface sends and receives
// it. The movie title and the show name share one field because a disc is one
// or the other, and the database stores them the same way.
type decisionData struct {
	Kind   string              `json:"kind"`
	Title  string              `json:"title"`
	Year   int                 `json:"year"`
	Season int                 `json:"season"`
	Titles []titleDecisionData `json:"titles"`
}

type titleDecisionData struct {
	SourceFileName string `json:"source_file_name"`
	Role           string `json:"role"`
	Episode        int    `json:"episode"`
	EpisodeTitle   string `json:"episode_title"`
}

// suggestionData is what the review form starts from: the prefill for both
// kinds, and the mapping that is already stored for this disc if there is one.
// The client picks "current" when it exists, so that reopening a disc that was
// mapped but held back shows the decisions that are in the database rather
// than a fresh suggestion.
type suggestionData struct {
	Movie   decisionData  `json:"movie"`
	TV      decisionData  `json:"tv"`
	Current *decisionData `json:"current"`
	// MinTitleSeconds is the length below which a title is never ripped. The
	// form folds those titles away, so that the operator sees the ones that
	// can become library files. The threshold is sent here instead of being
	// repeated in the client, because the prefill uses the same value.
	MinTitleSeconds int `json:"min_title_seconds"`
}

func decisionToData(decision mapping.Decision) decisionData {
	data := decisionData{
		Kind:   string(decision.Kind),
		Season: decision.Season,
		Titles: make([]titleDecisionData, 0, len(decision.Titles)),
	}
	if decision.Kind == domain.KindTV {
		data.Title = decision.Show.Name
		data.Year = decision.Show.Year
	} else {
		data.Title = decision.Movie.Title
		data.Year = decision.Movie.Year
	}
	for _, title := range decision.Titles {
		data.Titles = append(data.Titles, titleDecisionData{
			SourceFileName: title.SourceFileName,
			Role:           string(title.Role),
			Episode:        title.Episode,
			EpisodeTitle:   title.EpisodeTitle,
		})
	}
	return data
}

func (d decisionData) toDecision() mapping.Decision {
	decision := mapping.Decision{
		Kind:   domain.Kind(d.Kind),
		Season: d.Season,
	}
	if decision.Kind == domain.KindTV {
		decision.Show = domain.Show{Name: strings.TrimSpace(d.Title), Year: d.Year}
	} else {
		decision.Movie = domain.Movie{Title: strings.TrimSpace(d.Title), Year: d.Year}
	}
	for _, title := range d.Titles {
		decision.Titles = append(decision.Titles, mapping.TitleDecision{
			SourceFileName: title.SourceFileName,
			Role:           domain.Role(title.Role),
			Episode:        title.Episode,
			EpisodeTitle:   strings.TrimSpace(title.EpisodeTitle),
		})
	}
	return decision
}

// getDiscMapping returns the suggestions for the review form.
func (s *server) getDiscMapping(w http.ResponseWriter, r *http.Request) {
	db, ok := s.requireStore(w)
	if !ok {
		return
	}

	id := r.PathValue("id")
	disc, titles, ok := s.loadDisc(w, r, db, id)
	if !ok {
		return
	}
	// Opening the form starts a new editing session. A result selected in an
	// earlier session must not be attached to a mapping the operator builds
	// from scratch, so the remembered lookup is dropped here.
	s.forgetLookup(disc.ID)

	info := discInfoFrom(*disc, titles)
	cfg := s.currentConfig()
	angle, err := checkAngle(queryAngle(r), info.Titles)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	suggestions := suggestionData{
		Movie:           decisionToData(mapping.Prefill(info, domain.KindMovie, cfg, angle)),
		TV:              decisionToData(mapping.Prefill(info, domain.KindTV, cfg, angle)),
		MinTitleSeconds: cfg.MinTitleSeconds,
	}
	if current, ok := storedDecision(*disc, titles); ok {
		suggestions.Current = &current
	}
	writeJSON(w, http.StatusOK, suggestions)
}

// queryAngle is the angle the review form asked its suggestions for. A missing
// parameter means zero, which stands for the first angle.
func queryAngle(r *http.Request) int {
	raw := strings.TrimSpace(r.URL.Query().Get("angle"))
	if raw == "" {
		return 0
	}
	angle, err := strconv.Atoi(raw)
	if err != nil {
		// An unreadable value is reported as an angle the disc does not have.
		return -1
	}
	return angle
}

// checkAngle turns the angle a request asked for into the angle to map and
// rejects one the disc does not have. Zero means the first angle, which is the
// angle a player shows. A disc that reports no angle has exactly one.
func checkAngle(requested int, titles []domain.TitleInfo) (int, error) {
	if requested < 0 {
		return 0, fmt.Errorf("angle must be a positive number, got %d", requested)
	}
	if requested == 0 {
		requested = 1
	}

	angles := mapping.Angles(titles)
	if len(angles) == 0 {
		if requested != 1 {
			return 0, fmt.Errorf("the disc has no angle %d", requested)
		}
		return 1, nil
	}
	for _, known := range angles {
		if known == requested {
			return requested, nil
		}
	}
	names := make([]string, 0, len(angles))
	for _, known := range angles {
		names = append(names, strconv.Itoa(known))
	}
	return 0, fmt.Errorf("the disc has no angle %d, it has %s", requested, strings.Join(names, ", "))
}

// putDiscMapping applies the operator's mapping to one disc.
//
// The whole decision arrives at once. A mapping that is written field by field
// would leave the disc with a library path for one title and no decision for
// another, and the unique index on the output path cannot catch a collision
// that does not exist yet.
func (s *server) putDiscMapping(w http.ResponseWriter, r *http.Request) {
	db, ok := s.requireStore(w)
	if !ok {
		return
	}

	id := r.PathValue("id")
	disc, titles, ok := s.loadDisc(w, r, db, id)
	if !ok {
		return
	}

	var body decisionData
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":    "invalid request body",
			"problems": []string{err.Error()},
		})
		return
	}

	cfg := s.currentConfig()
	info := discInfoFrom(*disc, titles)

	plan, err := mapping.Manual(info, body.toDecision(), cfg)
	if err != nil {
		var invalid *mapping.InvalidError
		if errors.As(err, &invalid) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"error":    "the mapping is not valid",
				"problems": invalid.Problems,
			})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error":    "could not plan the mapping",
			"problems": []string{err.Error()},
		})
		return
	}

	// A mapping whose produced titles would be ripped without audio is stored
	// but does not resolve the disc: the operator corrects the language list
	// and applies the same form again.
	state, reason := domain.DiscReady, domain.ReasonNone
	if len(mappingProblems(*disc, titles, plan, cfg)) > 0 {
		state, reason = domain.DiscNeedsInfo, domain.ReasonStreamSelection
	}

	bySourceName := make(map[string]domain.Title, len(titles))
	for _, title := range titles {
		bySourceName[title.SourceFileName] = title
	}

	stored := store.DiscMapping{
		Kind:          domain.Kind(body.Kind),
		Title:         strings.TrimSpace(body.Title),
		Year:          body.Year,
		Season:        body.Season,
		SelectionRule: selection.New(cfg.AudioLangs, cfg.SubtitleLangs).String(),
		State:         state,
		Reason:        reason,
	}

	// A TMDB search result lives in memory between the lookup and this save.
	// It is applied only when the operator kept the kind and, for a series,
	// the season it was suggested for. A corrected season is a different
	// episode list, so the stale result is dropped instead of stored.
	usedLookup := false
	if match, ok := s.lookupFor(id); ok {
		applies := match.Kind == domain.Kind(body.Kind)
		if applies && match.Kind == domain.KindTV {
			applies = match.Season != nil && match.Season.Number == body.Season
		}
		switch {
		case !applies:
			s.forgetLookup(id)
		case match.Kind == domain.KindTV && (match.Show == nil || match.Season == nil):
			s.forgetLookup(id)
		default:
			stored.MetadataSet = true
			stored.TMDBID = match.TMDBID
			stored.TMDBJSON = match.TMDBJSON
			if match.Kind == domain.KindTV {
				stored.Show = match.Show
				stored.SeasonInfo = match.Season
			}
			usedLookup = true
		}
	}
	for _, assignment := range plan.Assignments {
		title, found := bySourceName[assignment.SourceFileName]
		if !found {
			// Manual built the plan from the titles it was given, so this
			// cannot happen. Report it rather than write a partial mapping.
			writeJSON(w, http.StatusInternalServerError, map[string]any{
				"error":    "the plan names a title that is not in the database",
				"problems": []string{assignment.SourceFileName},
			})
			return
		}
		stored.Titles = append(stored.Titles, store.TitleMapping{
			ID:           title.ID,
			Role:         assignment.Role,
			Episode:      assignment.Episode,
			EpisodeTitle: assignment.EpisodeTitle,
			OutPath:      assignment.OutPath,
		})
	}

	if err := db.SaveMapping(r.Context(), id, stored); err != nil {
		switch {
		case errors.Is(err, store.ErrMappingLocked):
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":    "the mapping cannot change because work has started on this disc",
				"problems": []string{err.Error()},
			})
		case store.IsNotFound(err):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown disc"})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]any{
				"error":    "could not save the mapping",
				"problems": []string{err.Error()},
			})
		}
		return
	}

	if usedLookup {
		s.forgetLookup(id)
	}

	if s.opts.App != nil {
		s.opts.App.Bus().Publish(event.Event{Type: event.DiscChanged, DiscID: id})
		s.opts.App.Wake()
	}

	updated, updatedTitles, ok := s.loadDisc(w, r, db, id)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.discPayload(*updated, updatedTitles))
}

// loadDisc reads one disc and its titles, answering 404 or 500 itself. The
// second return value is only meaningful when the first is true.
func (s *server) loadDisc(w http.ResponseWriter, r *http.Request, db *store.DB, id string) (*domain.Disc, []domain.Title, bool) {
	disc, err := db.Disc(r.Context(), id)
	if err != nil {
		if store.IsNotFound(err) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "unknown disc"})
			return nil, nil, false
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return nil, nil, false
	}

	titles, err := db.Titles(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return nil, nil, false
	}
	return disc, titles, true
}

// discPayload builds the interface representation of a disc, with the stream
// decision that the current configuration produces.
func (s *server) discPayload(disc domain.Disc, titles []domain.Title) discData {
	return discToData(disc, titles, s.currentConfig())
}

// discInfoFrom rebuilds the parsed disc from the stored rows, so that the
// mapping and prefill functions see the same value a scan produced.
func discInfoFrom(disc domain.Disc, titles []domain.Title) domain.DiscInfo {
	info := domain.DiscInfo{Name: disc.Label, Titles: make([]domain.TitleInfo, 0, len(titles))}
	for _, title := range titles {
		if title.Info != nil {
			info.Titles = append(info.Titles, *title.Info)
			continue
		}
		info.Titles = append(info.Titles, domain.TitleInfo{
			SourceFileName: title.SourceFileName,
			Duration:       title.Duration,
			SizeBytes:      title.SizeBytes,
		})
	}
	return info
}

// storedDecision returns the mapping that is already written for a disc. It
// reports false while every title is still unassigned, which is the state a
// scan leaves behind.
func storedDecision(disc domain.Disc, titles []domain.Title) (decisionData, bool) {
	mapped := false
	data := decisionData{
		Kind:   string(disc.Kind),
		Title:  disc.Title,
		Year:   disc.Year,
		Season: disc.Season,
		Titles: make([]titleDecisionData, 0, len(titles)),
	}
	if disc.Kind == "" || disc.Kind == domain.KindUnknown {
		return decisionData{}, false
	}
	for _, title := range titles {
		if title.Role != domain.RoleUnknown {
			mapped = true
		}
		data.Titles = append(data.Titles, titleDecisionData{
			SourceFileName: title.SourceFileName,
			Role:           string(title.Role),
			Episode:        title.Episode,
			EpisodeTitle:   title.EpisodeTitle,
		})
	}
	if !mapped {
		return decisionData{}, false
	}
	return data, true
}

// mappingProblems returns the reasons a mapping cannot rip as it stands. Only
// the titles that produce a file are checked: an ignored title is never ripped,
// so its streams do not matter.
func mappingProblems(disc domain.Disc, titles []domain.Title, plan mapping.Plan, cfg config.Config) []string {
	produces := make(map[string]bool, len(plan.Assignments))
	for _, assignment := range plan.Assignments {
		if assignment.Role != domain.RoleIgnore {
			produces[assignment.SourceFileName] = true
		}
	}

	var problems []string
	for _, title := range titles {
		if !produces[title.SourceFileName] {
			continue
		}
		_, reason := keptStreams(title, cfg)
		if reason == domain.ReasonNone {
			continue
		}
		problems = append(problems, audioProblem(title, cfg))
	}
	return problems
}

// audioProblem explains why a title would be ripped without audio, naming both
// what the disc carries and what the configuration asks for. The operator
// resolves it by correcting audio_langs, never by picking tracks.
func audioProblem(title domain.Title, cfg config.Config) string {
	var tracks []domain.Track
	if title.Info != nil {
		tracks = title.Info.Tracks
	}

	seen := map[string]struct{}{}
	var languages []string
	for _, track := range tracks {
		if track.Kind != domain.TrackAudio {
			continue
		}
		name := strings.TrimSpace(track.Language)
		if name == "" {
			name = "untagged"
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		languages = append(languages, name)
	}
	sort.Strings(languages)

	if len(languages) == 0 {
		return fmt.Sprintf("%s has no audio track", title.SourceFileName)
	}
	return fmt.Sprintf(
		"%s would be ripped without audio: the disc carries %s, the configured audio languages are %s",
		title.SourceFileName,
		strings.Join(languages, ", "),
		strings.Join(selection.New(cfg.AudioLangs, nil).AudioLangs(), ", "),
	)
}

// keptStreams returns, per track of one title, whether the rule keeps it, and
// the reason when the result is unusable.
func keptStreams(title domain.Title, cfg config.Config) ([]bool, domain.NeedsReason) {
	if title.Info == nil {
		return nil, domain.ReasonNone
	}
	kept, reason, err := mapping.StreamSelection(title.Info.Tracks, cfg)
	if err != nil {
		return nil, domain.ReasonNone
	}
	return kept, reason
}
