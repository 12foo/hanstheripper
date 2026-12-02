package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/mapping"
	"hanstheripper/internal/store"
	"hanstheripper/internal/tmdb"
)

// tmdbSearchResultData is one movie or show search hit. The kind is part of
// the result because the interface searches both kinds at once.
type tmdbSearchResultData struct {
	Kind   string  `json:"kind"`
	TMDBID int     `json:"tmdb_id"`
	Title  string  `json:"title"`
	Year   int     `json:"year,omitempty"`
	Score  float64 `json:"score,omitempty"`
}

// tmdbLookupRequest selects one TMDB result for a disc. It is a suggestion
// request, not a save: the answer is a decision the operator can edit and then
// store through the mapping endpoint.
type tmdbLookupRequest struct {
	Kind   string `json:"kind"`
	TMDBID int    `json:"tmdb_id"`
	Season int    `json:"season"`
	// Angle selects which angle of a multi-angle disc to map. Zero means the
	// first one, which is the angle a player shows.
	Angle int `json:"angle"`
}

// tmdbLookupMatch is the selected metadata that may be stored with the next
// saved mapping. For a television disc it carries the show and the season so
// the mapping write can store them in one transaction; for a movie only the
// identity is needed.
type tmdbLookupMatch struct {
	Kind     domain.Kind
	TMDBID   int
	TMDBJSON string
	Show     *domain.Show
	Season   *domain.Season
}

// lookupSuggestion is the one selected lookup that the server remembers. Only
// one review form is open at a time, so one slot is enough. The next lookup
// replaces it, a successful save clears it, and a restart loses it.
type lookupSuggestion struct {
	discID string
	match  tmdbLookupMatch
}

func (s *server) rememberLookup(discID string, match tmdbLookupMatch) {
	s.lookupMu.Lock()
	s.lookup = &lookupSuggestion{discID: discID, match: match}
	s.lookupMu.Unlock()
}

func (s *server) lookupFor(discID string) (tmdbLookupMatch, bool) {
	s.lookupMu.Lock()
	defer s.lookupMu.Unlock()
	if s.lookup == nil || s.lookup.discID != discID {
		return tmdbLookupMatch{}, false
	}
	return s.lookup.match, true
}

func (s *server) forgetLookup(discID string) {
	s.lookupMu.Lock()
	if s.lookup != nil && s.lookup.discID == discID {
		s.lookup = nil
	}
	s.lookupMu.Unlock()
}

// searchTMDB returns movie and show hits for a query. It is read-only: a
// search is not stored, and it does not change the disc.
func (s *server) searchTMDB(w http.ResponseWriter, r *http.Request) {
	client := s.metadataClient()
	if client == nil || s.currentConfig().TMDBAPIKey == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "no TMDB API key is configured; set tmdb_api_key in the configuration",
		})
		return
	}

	query := strings.TrimSpace(r.URL.Query().Get("query"))
	if query == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "query must not be empty"})
		return
	}

	kind := domain.Kind(strings.ToLower(strings.TrimSpace(r.URL.Query().Get("kind"))))
	switch kind {
	case "", domain.KindMovie, domain.KindTV:
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "kind must be movie or tv"})
		return
	}

	year := 0
	if value := r.URL.Query().Get("year"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "year must be a positive number"})
			return
		}
		year = parsed
	}

	ctx, cancel := timeoutContext(r, s.currentConfig().InfoTimeout)
	defer cancel()

	var results []tmdbSearchResultData
	if kind == "" || kind == domain.KindMovie {
		hits, err := client.SearchMovie(ctx, query, year)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error":    "the TMDB movie search failed",
				"problems": []string{err.Error()},
			})
			return
		}
		for _, hit := range hits {
			results = append(results, tmdbSearchResultData{
				Kind: string(domain.KindMovie), TMDBID: hit.TMDBID, Title: hit.Title, Year: hit.Year, Score: hit.Score,
			})
		}
	}
	if kind == "" || kind == domain.KindTV {
		hits, err := client.SearchShow(ctx, query)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error":    "the TMDB show search failed",
				"problems": []string{err.Error()},
			})
			return
		}
		for _, hit := range hits {
			results = append(results, tmdbSearchResultData{
				Kind: string(domain.KindTV), TMDBID: hit.TMDBID, Title: hit.Name, Year: hit.Year, Score: hit.Score,
			})
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// lookupDiscTMDB turns one selected TMDB result into a mapping suggestion. It
// writes nothing: the search result lives only in this request, and the
// operator stores it through PUT /api/discs/{id}/mapping when the form is
// right. A disc that is already mapped is still allowed, because the endpoint
// only suggests.
func (s *server) lookupDiscTMDB(w http.ResponseWriter, r *http.Request) {
	db, ok := s.requireStore(w)
	if !ok {
		return
	}
	client := s.metadataClient()
	if client == nil || s.currentConfig().TMDBAPIKey == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "no TMDB API key is configured; set tmdb_api_key in the configuration",
		})
		return
	}

	id := r.PathValue("id")
	disc, titles, ok := s.loadDisc(w, r, db, id)
	if !ok {
		return
	}
	// A new selection replaces any earlier one for this disc, including one
	// whose mapping was never saved.
	s.forgetLookup(disc.ID)

	var body tmdbLookupRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":    "invalid request body",
			"problems": []string{err.Error()},
		})
		return
	}
	if body.TMDBID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "tmdb_id must be a positive number"})
		return
	}

	kind := domain.Kind(strings.ToLower(strings.TrimSpace(body.Kind)))
	if kind != domain.KindMovie && kind != domain.KindTV {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "kind must be movie or tv"})
		return
	}
	if body.Season < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "season must not be negative"})
		return
	}

	ctx, cancel := timeoutContext(r, s.currentConfig().InfoTimeout)
	defer cancel()

	info := discInfoFrom(*disc, titles)
	angle, angleErr := checkAngle(body.Angle, info.Titles)
	if angleErr != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": angleErr.Error()})
		return
	}
	cfg := s.currentConfig()

	var (
		plan   mapping.Plan
		title  string
		year   int
		season int
		err    error
		match  tmdbLookupMatch
	)

	switch kind {
	case domain.KindMovie:
		var movie domain.Movie
		movie, err = client.Movie(ctx, body.TMDBID)
		if err != nil {
			writeTMDBError(w, "the TMDB movie lookup failed", err)
			return
		}
		title, year = movie.Title, movie.Year
		plan, err = mapping.Movie(info, movie, cfg, angle)
		if err == nil {
			encoded, _ := json.Marshal(movie)
			match = tmdbLookupMatch{Kind: kind, TMDBID: movie.TMDBID, TMDBJSON: string(encoded)}
		}

	case domain.KindTV:
		var show domain.Show
		show, err = s.showForLookup(ctx, db, client, body.TMDBID)
		if err != nil {
			writeTMDBError(w, "the TMDB show lookup failed", err)
			return
		}
		title, year = show.Name, show.Year

		season = body.Season
		if season == 0 {
			season = 1
		}
		var episodes domain.Season
		episodes, err = s.seasonForLookup(ctx, db, client, show, season)
		if err != nil {
			writeTMDBError(w, "the TMDB season lookup failed", err)
			return
		}
		assigned, assignedErr := db.AssignedEpisodes(ctx, show.TMDBID, season, disc.ID)
		if assignedErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": assignedErr.Error()})
			return
		}
		plan, err = mapping.TV(info, show, episodes, cfg, angle, assigned)
		if err == nil {
			encoded, _ := json.Marshal(map[string]any{"show": show, "season": season})
			match = tmdbLookupMatch{
				Kind: kind, TMDBID: show.TMDBID, TMDBJSON: string(encoded),
				Show: &show, Season: &episodes,
			}
		}
	}

	if err != nil {
		var invalid *mapping.InvalidError
		if errors.As(err, &invalid) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"error":    "the selected metadata cannot be mapped",
				"problems": invalid.Problems,
			})
			return
		}
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":    "the selected metadata cannot be mapped",
			"problems": []string{err.Error()},
		})
		return
	}

	s.rememberLookup(disc.ID, match)

	writeJSON(w, http.StatusOK, map[string]any{
		"decision":  decisionFromPlan(kind, title, year, season, plan),
		"notes":     plan.Notes,
		"confirmed": plan.Reason == domain.ReasonNone,
	})
}

// metadataClient returns the TMDB client of the running pipeline, or nil when
// there is none. A nil App or a nil driver is answered by the handlers.
func (s *server) metadataClient() tmdb.Client {
	if s.opts.App == nil {
		return nil
	}
	return s.opts.App.Metadata()
}

// showForLookup reuses a stored show when one exists and otherwise asks TMDB.
// The stored row is only a read: the suggestion endpoint does not write.
func (s *server) showForLookup(ctx context.Context, db *store.DB, client tmdb.Client, tmdbID int) (domain.Show, error) {
	if show, found, err := db.ShowByTMDB(ctx, tmdbID); err != nil {
		return domain.Show{}, err
	} else if found {
		return show, nil
	}
	return client.Show(ctx, tmdbID)
}

// seasonForLookup reuses a cached season when one exists and otherwise asks
// TMDB. Like showForLookup, it does not store the fetched season.
func (s *server) seasonForLookup(ctx context.Context, db *store.DB, client tmdb.Client, show domain.Show, season int) (domain.Season, error) {
	if show.ID != 0 {
		if cached, found, err := db.Season(ctx, show.ID, season); err != nil {
			return domain.Season{}, err
		} else if found {
			return cached, nil
		}
	}
	return client.Season(ctx, show.TMDBID, season)
}

// writeTMDBError reports a failed TMDB request without pretending the disc is
// wrong. The upstream service is not this server's client, hence 502.
func writeTMDBError(w http.ResponseWriter, message string, err error) {
	writeJSON(w, http.StatusBadGateway, map[string]any{
		"error":    message,
		"problems": []string{err.Error()},
	})
}

// decisionFromPlan turns the assignments of a mapping plan into the shape the
// review form edits. It is used for a TMDB suggestion, which is never applied
// directly.
func decisionFromPlan(kind domain.Kind, title string, year, season int, plan mapping.Plan) decisionData {
	data := decisionData{
		Kind:   string(kind),
		Title:  title,
		Year:   year,
		Season: season,
		Titles: make([]titleDecisionData, 0, len(plan.Assignments)),
	}
	for _, assignment := range plan.Assignments {
		data.Titles = append(data.Titles, titleDecisionData{
			SourceFileName: assignment.SourceFileName,
			Role:           string(assignment.Role),
			Episode:        assignment.Episode,
			EpisodeTitle:   assignment.EpisodeTitle,
		})
	}
	return data
}
