package api

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/event"
	"hanstheripper/internal/pipeline"
	"hanstheripper/internal/store"
)

// saveScanWithTitles stores a scanned disc whose titles carry the given
// stream lists, so the mapping and stream tests can work on known streams.
func saveScanWithTitles(t *testing.T, db *store.DB, id string, titles []domain.Title) {
	t.Helper()

	for i := range titles {
		if titles[i].Info == nil {
			titles[i].Info = &domain.TitleInfo{
				Index:          i,
				SourceFileName: titles[i].SourceFileName,
				Duration:       titles[i].Duration,
				SizeBytes:      titles[i].SizeBytes,
			}
		}
		titles[i].Role = domain.RoleUnknown
		titles[i].Rip = domain.RipPending
		titles[i].Pub = domain.PubPending
	}

	disc := domain.Disc{
		ID:         id,
		Format:     domain.FormatDVD,
		Label:      "TESTDISC",
		State:      domain.DiscNeedsInfo,
		Reason:     domain.ReasonMapping,
		Kind:       domain.KindUnknown,
		LastSeenAt: time.Now().UTC(),
	}
	if _, err := db.SaveScan(context.Background(), disc, titles); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
}

// mappingTestServer returns a server whose configuration the test can change,
// because the stream check is derived from the running configuration.
func mappingTestServer(t *testing.T) (http.Handler, *store.DB, *config.Store) {
	t.Helper()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	cfg := config.Default()
	cfg.MoviesRoot = "/movies"
	cfg.TVRoot = "/tv"
	cfgStore := config.NewStore(cfg)

	app := pipeline.NewApp(pipeline.Deps{
		Config: cfgStore,
		Store:  db,
		Bus:    event.New(),
	})

	handler := New(Options{App: app, Config: cfgStore, Store: db})
	return handler, db, cfgStore
}

func germanDisc(t *testing.T, db *store.DB) {
	t.Helper()

	saveScanWithTitles(t, db, strings.Repeat("cd", 32), []domain.Title{
		{
			SourceFileName: "C1",
			Duration:       96 * time.Minute,
			SizeBytes:      4900000000,
			Info: &domain.TitleInfo{
				Index:          0,
				SourceFileName: "C1",
				Duration:       96 * time.Minute,
				Chapters:       12,
				SegmentMap:     []string{"1", "2"},
				Tracks: []domain.Track{
					{Kind: domain.TrackVideo, Codec: "V_MPEG2"},
					{Kind: domain.TrackAudio, Codec: "A_AC3", Language: "ger", Channels: 2, Default: true},
					{Kind: domain.TrackSubtitle, Language: "eng", Forced: true},
					{Kind: domain.TrackSubtitle, Language: "fre"},
				},
			},
		},
		{
			SourceFileName: "A1",
			Duration:       90 * time.Second,
			SizeBytes:      70000000,
			Info: &domain.TitleInfo{
				Index:          1,
				SourceFileName: "A1",
				Duration:       90 * time.Second,
				SegmentMap:     []string{"3"},
				Tracks: []domain.Track{
					{Kind: domain.TrackVideo, Codec: "V_MPEG2"},
					{Kind: domain.TrackAudio, Codec: "A_AC3", Language: "ger", Channels: 2},
				},
			},
		},
	})
}

func movieBody(main string, ignore ...string) map[string]any {
	body := map[string]any{
		"kind":  "movie",
		"title": "Star Trek: First Contact",
		"year":  1996,
		"titles": []map[string]any{
			{"source_file_name": main, "role": "main"},
		},
	}
	for _, name := range ignore {
		body["titles"] = append(body["titles"].([]map[string]any), map[string]any{
			"source_file_name": name, "role": "ignore",
		})
	}
	return body
}

// TestGetMappingSuggestionsForOneAngle covers a multi-angle disc. The form asks
// for one angle and gets suggestions for that angle, and an angle the disc does
// not have is refused instead of silently mapping another copy of the program.
func TestGetMappingSuggestionsForOneAngle(t *testing.T) {
	handler, db, _ := mappingTestServer(t)
	id := strings.Repeat("ab", 32)
	saveScanWithTitles(t, db, id, []domain.Title{
		{SourceFileName: "D1#1", Duration: 45 * time.Minute, SizeBytes: 1000, Info: &domain.TitleInfo{
			Index: 0, SourceFileName: "D1#1", Duration: 45 * time.Minute,
			Angle: 1, SegmentMap: []string{"1", "2"},
		}},
		{SourceFileName: "D1#2", Duration: 45 * time.Minute, SizeBytes: 1001, Info: &domain.TitleInfo{
			Index: 1, SourceFileName: "D1#2", Duration: 45 * time.Minute,
			Angle: 2, SegmentMap: []string{"1", "3"},
		}},
	})

	rec, body := do(t, handler, http.MethodGet, "/api/discs/"+id+"/mapping?angle=2", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, body)
	}
	var suggestions suggestionData
	if err := json.Unmarshal(rec.Body.Bytes(), &suggestions); err != nil {
		t.Fatalf("decode: %v", err)
	}
	assertDecision(t, suggestions.Movie, "D1#2", "main", 0)
	assertDecision(t, suggestions.Movie, "D1#1", "ignore", 0)
	assertDecision(t, suggestions.TV, "D1#2", "episode", 1)
	assertDecision(t, suggestions.TV, "D1#1", "ignore", 0)

	rec, body = do(t, handler, http.MethodGet, "/api/discs/"+id+"/mapping?angle=9", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s, want the unknown angle refused", rec.Code, body)
	}
	if message, _ := body["error"].(string); !strings.Contains(message, "angle") {
		t.Errorf("error = %q, want it to name the angle", message)
	}
}

func TestGetMappingSuggestions(t *testing.T) {
	handler, db, _ := mappingTestServer(t)
	germanDisc(t, db)

	rec, body := do(t, handler, http.MethodGet, "/api/discs/"+strings.Repeat("cd", 32)+"/mapping", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, body)
	}

	var suggestions suggestionData
	if err := json.Unmarshal(rec.Body.Bytes(), &suggestions); err != nil {
		t.Fatalf("decode: %v", err)
	}

	// C1 is the long title, so the movie suggestion makes it the main feature.
	if suggestions.Movie.Kind != "movie" || suggestions.Movie.Title != "" {
		t.Errorf("movie suggestion = %+v, want the kind set and no title yet", suggestions.Movie)
	}
	assertDecision(t, suggestions.Movie, "C1", "main", 0)
	assertDecision(t, suggestions.Movie, "A1", "ignore", 0)

	// The television suggestion numbers the long title as episode one. The
	// titles are in source file name order, which is the order the design
	// uses for episode numbering.
	if suggestions.TV.Season != 1 {
		t.Errorf("tv season = %d, want 1", suggestions.TV.Season)
	}
	assertDecision(t, suggestions.TV, "C1", "episode", 1)
	assertDecision(t, suggestions.TV, "A1", "ignore", 0)
	if suggestions.TV.Titles[0].SourceFileName != "A1" {
		t.Errorf("titles are in the order %+v, want source file name order", suggestions.TV.Titles)
	}

	if suggestions.Current != nil {
		t.Errorf("current = %+v, want none before the disc is mapped", suggestions.Current)
	}
	// The form folds the titles this length keeps out of the rip, so the
	// threshold has to travel with the suggestion.
	if suggestions.MinTitleSeconds != config.Default().MinTitleSeconds {
		t.Errorf("min_title_seconds = %d, want %d", suggestions.MinTitleSeconds, config.Default().MinTitleSeconds)
	}
}

func assertDecision(t *testing.T, decision decisionData, sourceName, role string, episode int) {
	t.Helper()

	for _, title := range decision.Titles {
		if title.SourceFileName != sourceName {
			continue
		}
		if title.Role != role || title.Episode != episode {
			t.Errorf("%s = role %q episode %d, want role %q episode %d",
				sourceName, title.Role, title.Episode, role, episode)
		}
		return
	}
	t.Errorf("%s is not in %+v", sourceName, decision.Titles)
}

func TestPutDiscMappingMovie(t *testing.T) {
	handler, db, _ := mappingTestServer(t)
	germanDisc(t, db)

	rec, body := do(t, handler, http.MethodPut,
		"/api/discs/"+strings.Repeat("cd", 32)+"/mapping", movieBody("C1", "A1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, body)
	}

	var disc discData
	if err := json.Unmarshal(rec.Body.Bytes(), &disc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if disc.State != "ready" {
		t.Errorf("state = %q, want ready", disc.State)
	}
	if disc.Kind != "movie" || disc.Title != "Star Trek: First Contact" || disc.Year != 1996 {
		t.Errorf("disc = %+v, want the movie fields", disc)
	}
	if disc.Problems != nil {
		t.Errorf("problems = %v, want none", disc.Problems)
	}

	want := "/movies/Star Trek First Contact (1996)/Star Trek First Contact (1996).mkv"
	if disc.Titles[0].OutPath != want {
		t.Errorf("out path = %q, want %q", disc.Titles[0].OutPath, want)
	}
	if disc.Titles[1].Role != "ignore" || disc.Titles[1].OutPath != "" {
		t.Errorf("extra = %+v, want it ignored without a path", disc.Titles[1])
	}

	// The track list carries the rule's decision, which is what replaces the
	// question the operator would otherwise have to answer.
	assertKept(t, disc.Titles[0].Tracks, "subtitle-fre", false)
	assertKept(t, disc.Titles[0].Tracks, "subtitle-eng", true)
	assertKept(t, disc.Titles[0].Tracks, "audio-ger", true)

	// The stored mapping is served as the form's starting point.
	rec, body = do(t, handler, http.MethodGet, "/api/discs/"+strings.Repeat("cd", 32)+"/mapping", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, body)
	}
	var suggestions suggestionData
	if err := json.Unmarshal(rec.Body.Bytes(), &suggestions); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if suggestions.Current == nil {
		t.Fatal("current = nil, want the stored mapping")
	}
	if suggestions.Current.Kind != "movie" || suggestions.Current.Year != 1996 {
		t.Errorf("current = %+v, want the stored movie", suggestions.Current)
	}
	if suggestions.Current.Titles[0].Role != "main" {
		t.Errorf("current titles = %+v, want C1 as main", suggestions.Current.Titles)
	}
}

func assertKept(t *testing.T, tracks []trackData, label string, want bool) {
	t.Helper()

	for _, track := range tracks {
		if track.Kind == "audio" && strings.HasPrefix(label, "audio") && track.Language == strings.TrimPrefix(label, "audio-") ||
			track.Kind == "subtitle" && track.Language == strings.TrimPrefix(label, "subtitle-") {
			if track.Kept != want {
				t.Errorf("%s kept = %v, want %v", label, track.Kept, want)
			}
			return
		}
	}
	t.Errorf("no track %s in %+v", label, tracks)
}

func TestPutDiscMappingTV(t *testing.T) {
	handler, db, _ := mappingTestServer(t)
	germanDisc(t, db)

	body := map[string]any{
		"kind":   "tv",
		"title":  "Breaking Bad",
		"year":   2008,
		"season": 2,
		"titles": []map[string]any{
			{"source_file_name": "C1", "role": "episode", "episode": 5, "episode_title": "Breakage"},
			{"source_file_name": "A1", "role": "ignore"},
		},
	}

	rec, response := do(t, handler, http.MethodPut,
		"/api/discs/"+strings.Repeat("cd", 32)+"/mapping", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, response)
	}

	var disc discData
	if err := json.Unmarshal(rec.Body.Bytes(), &disc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := "/tv/Breaking Bad (2008)/Season 02/Breaking Bad - S02E05 - Breakage.mkv"
	if disc.Titles[0].OutPath != want {
		t.Errorf("out path = %q, want %q", disc.Titles[0].OutPath, want)
	}
	if disc.Titles[0].Episode != 5 || disc.Titles[0].EpisodeTitle != "Breakage" {
		t.Errorf("title = %+v, want the episode fields", disc.Titles[0])
	}
}

func TestPutDiscMappingValidation(t *testing.T) {
	handler, db, _ := mappingTestServer(t)
	germanDisc(t, db)

	body := map[string]any{
		"kind":  "movie",
		"title": "Heat",
		"year":  1995,
		"titles": []map[string]any{
			{"source_file_name": "C1", "role": "main"},
			{"source_file_name": "A1", "role": "main"},
		},
	}

	rec, response := do(t, handler, http.MethodPut,
		"/api/discs/"+strings.Repeat("cd", 32)+"/mapping", body)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, body = %s", rec.Code, response)
	}

	var result struct {
		Error    string   `json:"error"`
		Problems []string `json:"problems"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(result.Problems) == 0 {
		t.Fatalf("problems = %v, want the reason", result.Problems)
	}
	if !strings.Contains(strings.Join(result.Problems, " "), "exactly one main feature") {
		t.Errorf("problems = %v, want the main-feature rule", result.Problems)
	}

	// Nothing was written: the disc is still waiting for a mapping.
	disc, err := db.Disc(context.Background(), strings.Repeat("cd", 32))
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscNeedsInfo || disc.Reason != domain.ReasonMapping {
		t.Errorf("disc = %q/%q, want it untouched", disc.State, disc.Reason)
	}
}

// TestPutDiscMappingWithoutAudio covers a disc whose only audio is a language
// the configuration does not list. The mapping is stored so the operator does
// not retype it, but the disc stays in review until the language list covers
// the disc.
func TestPutDiscMappingWithoutAudio(t *testing.T) {
	handler, db, cfgStore := mappingTestServer(t)
	saveScanWithTitles(t, db, strings.Repeat("ef", 32), []domain.Title{
		{
			SourceFileName: "C1",
			Duration:       96 * time.Minute,
			Info: &domain.TitleInfo{
				Index:          0,
				SourceFileName: "C1",
				Duration:       96 * time.Minute,
				Tracks: []domain.Track{
					{Kind: domain.TrackVideo, Codec: "V_MPEG2"},
					{Kind: domain.TrackAudio, Codec: "A_AC3", Language: "ita", Channels: 2},
				},
			},
		},
	})

	rec, response := do(t, handler, http.MethodPut,
		"/api/discs/"+strings.Repeat("ef", 32)+"/mapping", movieBody("C1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, response)
	}

	var disc discData
	if err := json.Unmarshal(rec.Body.Bytes(), &disc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if disc.State != "needs_info" || disc.Reason != "stream_selection" {
		t.Errorf("disc = %q/%q, want needs_info/stream_selection", disc.State, disc.Reason)
	}
	if len(disc.Problems) != 1 {
		t.Fatalf("problems = %v, want one", disc.Problems)
	}
	problem := disc.Problems[0]
	for _, want := range []string{"C1", "without audio", "ita", "eng, ger"} {
		if !strings.Contains(problem, want) {
			t.Errorf("problem %q does not mention %q", problem, want)
		}
	}
	if disc.Titles[0].OutPath == "" {
		t.Error("the stored mapping lost its output path")
	}

	// Widening the language list clears the problem without touching the
	// mapping: the derived check follows the configuration.
	wider := cfgStore.Current()
	wider.AudioLangs = append(wider.AudioLangs, "ita")
	cfgStore.Set(wider)

	rec, response = do(t, handler, http.MethodGet, "/api/discs/"+strings.Repeat("ef", 32), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, response)
	}
	var reloaded discData
	if err := json.Unmarshal(rec.Body.Bytes(), &reloaded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(reloaded.Problems) != 0 {
		t.Errorf("problems = %v, want none after the language was configured", reloaded.Problems)
	}
}

// TestPutDiscMappingUnknownDisc covers the two ways the identifier can be
// wrong.
func TestPutDiscMappingUnknownDisc(t *testing.T) {
	handler, _, _ := mappingTestServer(t)

	rec, _ := do(t, handler, http.MethodPut, "/api/discs/nope/mapping", movieBody("C1"))
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}

	rec, _ = do(t, handler, http.MethodGet, "/api/discs/nope/mapping", nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}
