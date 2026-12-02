package api

import (
	"context"
	"fmt"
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
	"hanstheripper/internal/tmdb"
)

// fakeTMDBClient answers the API tests with fixed search results and records.
// It fails the test when a call names no language, because every lookup path is
// expected to resolve one before it reaches the client.
type fakeTMDBClient struct {
	movieHits []tmdb.MovieHit
	showHits  []tmdb.ShowHit
	movie     domain.Movie
	show      domain.Show
	season    domain.Season
	// languages records the language of every call.
	languages *[]string
}

func (f fakeTMDBClient) record(language string) {
	if f.languages != nil {
		*f.languages = append(*f.languages, language)
	}
}

func (f fakeTMDBClient) SearchMovie(_ context.Context, _ string, _ int, language string) ([]tmdb.MovieHit, error) {
	f.record(language)
	return f.movieHits, nil
}

func (f fakeTMDBClient) Movie(_ context.Context, _ int, language string) (domain.Movie, error) {
	f.record(language)
	return f.movie, nil
}

func (f fakeTMDBClient) SearchShow(_ context.Context, _ string, language string) ([]tmdb.ShowHit, error) {
	f.record(language)
	return f.showHits, nil
}

func (f fakeTMDBClient) Show(_ context.Context, _ int, language string) (domain.Show, error) {
	f.record(language)
	return f.show, nil
}

func (f fakeTMDBClient) Season(_ context.Context, _, _ int, language string) (domain.Season, error) {
	f.record(language)
	season := f.season
	season.Language = language
	return season, nil
}

func tmdbTestServer(t *testing.T, client tmdb.Client) (http.Handler, *store.DB) {
	t.Helper()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	cfg := config.Default()
	cfg.MoviesRoot = "/movies"
	cfg.TVRoot = "/tv"
	cfg.TMDBAPIKey = "key"
	cfgStore := config.NewStore(cfg)

	app := pipeline.NewApp(pipeline.Deps{
		Config:  cfgStore,
		Store:   db,
		Bus:     event.New(),
		Drivers: pipeline.Drivers{Metadata: client},
	})

	return New(Options{App: app, Config: cfgStore, Store: db}), db
}

func assertNoShowStored(t *testing.T, db *store.DB, tmdbID int) {
	t.Helper()

	if _, found, err := db.ShowByTMDB(context.Background(), tmdbID); err != nil {
		t.Fatalf("ShowByTMDB: %v", err)
	} else if found {
		t.Errorf("the lookup stored TMDB show %d", tmdbID)
	}
}

func TestTMDBSearchReturnsBothKinds(t *testing.T) {
	client := fakeTMDBClient{
		movieHits: []tmdb.MovieHit{{TMDBID: 603, Title: "The Matrix", Year: 1999, Score: 42}},
		showHits:  []tmdb.ShowHit{{TMDBID: 1399, Name: "A Show", Year: 2011, Score: 30}},
	}
	handler, _ := tmdbTestServer(t, client)

	rec, body := do(t, handler, http.MethodGet, "/api/tmdb/search?query=matrix", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %v", rec.Code, body)
	}
	results, _ := body["results"].([]any)
	if len(results) != 2 {
		t.Fatalf("got %d results: %v", len(results), results)
	}
	first := results[0].(map[string]any)
	if first["kind"] != "movie" || first["tmdb_id"] != float64(603) {
		t.Errorf("first result = %v", first)
	}
	second := results[1].(map[string]any)
	if second["kind"] != "tv" || second["title"] != "A Show" {
		t.Errorf("second result = %v", second)
	}
}

func TestTMDBSearchAsksForTheLanguageOfTheInterface(t *testing.T) {
	var languages []string
	client := fakeTMDBClient{
		movieHits: []tmdb.MovieHit{{TMDBID: 603, Title: "Die Matrix", Year: 1999}},
		languages: &languages,
	}
	handler, _ := tmdbTestServer(t, client)

	rec, body := do(t, handler, http.MethodGet, "/api/tmdb/search?kind=movie&query=matrix&language=de-DE", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %v", rec.Code, body)
	}
	if len(languages) != 1 || languages[0] != "de-DE" {
		t.Fatalf("languages = %v, want de-DE", languages)
	}
	results, _ := body["results"].([]any)
	if len(results) != 1 {
		t.Fatalf("results = %v", results)
	}
	if title := results[0].(map[string]any)["title"]; title != "Die Matrix" {
		t.Errorf("result title = %v, want the name in the requested language", title)
	}
}

// A request that names no language, as a script or an older page would, gets
// the configured one instead of failing.
func TestTMDBSearchFallsBackToTheConfiguredLanguage(t *testing.T) {
	var languages []string
	client := fakeTMDBClient{
		movieHits: []tmdb.MovieHit{{TMDBID: 603, Title: "The Matrix", Year: 1999}},
		languages: &languages,
	}
	handler, _ := tmdbTestServer(t, client)

	rec, body := do(t, handler, http.MethodGet, "/api/tmdb/search?kind=movie&query=matrix", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %v", rec.Code, body)
	}
	if len(languages) != 1 || languages[0] != config.Default().DefaultLanguage {
		t.Fatalf("languages = %v, want the configured %q", languages, config.Default().DefaultLanguage)
	}
}

func TestTMDBSearchRejectsALanguageThatIsNotATag(t *testing.T) {
	handler, _ := tmdbTestServer(t, fakeTMDBClient{})

	rec, body := do(t, handler, http.MethodGet, "/api/tmdb/search?query=matrix&language=german", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %v", rec.Code, body)
	}
	message, _ := body["error"].(string)
	if !strings.Contains(message, "language tag") {
		t.Errorf("error = %q, want it to name the problem", message)
	}
}

// The lookup asks for the interface language too, so the titles the operator
// picks and the paths stored from them are in the language they are reading.
func TestTMDBLookupAsksForTheLanguageOfTheInterface(t *testing.T) {
	var languages []string
	client := fakeTMDBClient{
		movie:     domain.Movie{TMDBID: 603, Title: "Die Matrix", Year: 1999, Runtime: 121 * time.Minute},
		languages: &languages,
	}
	handler, db := tmdbTestServer(t, client)

	discID := strings.Repeat("ef", 32)
	saveScanWithTitles(t, db, discID, []domain.Title{
		{SourceFileName: "00001.mpls", Duration: 120 * time.Minute, Info: &domain.TitleInfo{
			SourceFileName: "00001.mpls", Duration: 120 * time.Minute,
			Tracks: []domain.Track{{Kind: domain.TrackAudio, Language: "eng", Channels: 2}},
		}},
	})

	rec, body := do(t, handler, http.MethodPost, "/api/discs/"+discID+"/mapping/lookup", map[string]any{
		"kind": "movie", "tmdb_id": 603, "language": "de-DE",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("lookup status = %d, body = %v", rec.Code, body)
	}
	if len(languages) != 1 || languages[0] != "de-DE" {
		t.Fatalf("languages = %v, want de-DE", languages)
	}
	decision, _ := body["decision"].(map[string]any)
	if decision["title"] != "Die Matrix" {
		t.Errorf("decision = %v, want the name in the requested language", decision)
	}
}

func TestTMDBMovieLookupIsEphemeralUntilTheMappingIsSaved(t *testing.T) {
	client := fakeTMDBClient{
		movie: domain.Movie{TMDBID: 603, Title: "The Matrix", Year: 1999, Runtime: 121 * time.Minute},
	}
	handler, db := tmdbTestServer(t, client)

	discID := strings.Repeat("ab", 32)
	saveScanWithTitles(t, db, discID, []domain.Title{
		{SourceFileName: "00001.mpls", Duration: 120 * time.Minute, Info: &domain.TitleInfo{
			SourceFileName: "00001.mpls", Duration: 120 * time.Minute,
			Tracks: []domain.Track{{Kind: domain.TrackAudio, Language: "eng", Channels: 2}},
		}},
		{SourceFileName: "00002.mpls", Duration: 8 * time.Minute, Info: &domain.TitleInfo{
			SourceFileName: "00002.mpls", Duration: 8 * time.Minute,
			Tracks: []domain.Track{{Kind: domain.TrackAudio, Language: "eng", Channels: 2}},
		}},
	})

	rec, body := do(t, handler, http.MethodPost, "/api/discs/"+discID+"/mapping/lookup", map[string]any{
		"kind": "movie", "tmdb_id": 603,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("lookup status = %d, body = %v", rec.Code, body)
	}
	decision, _ := body["decision"].(map[string]any)
	if decision["title"] != "The Matrix" || decision["year"] != float64(1999) {
		t.Fatalf("decision = %v", decision)
	}
	if body["confirmed"] != true {
		t.Errorf("confirmed = %v, want true", body["confirmed"])
	}

	disc, err := db.Disc(context.Background(), discID)
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.Kind != domain.KindUnknown || disc.State != domain.DiscNeedsInfo {
		t.Errorf("the lookup changed the disc: %+v", disc)
	}
	titles, err := db.Titles(context.Background(), discID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	for _, title := range titles {
		if title.Role != domain.RoleUnknown {
			t.Errorf("the lookup stored a role: %+v", title)
		}
	}
	assertNoShowStored(t, db, 603)

	// Saving the returned decision is what writes the mapping.
	rec, saved := do(t, handler, http.MethodPut, "/api/discs/"+discID+"/mapping", decision)
	if rec.Code != http.StatusOK {
		t.Fatalf("save status = %d, body = %v", rec.Code, saved)
	}
	disc, err = db.Disc(context.Background(), discID)
	if err != nil {
		t.Fatalf("Disc after save: %v", err)
	}
	if disc.State != domain.DiscReady || disc.Kind != domain.KindMovie || disc.Title != "The Matrix" {
		t.Errorf("disc after save = %+v", disc)
	}
	if disc.TMDBID != 603 {
		t.Errorf("disc TMDB id = %d, want the selected result", disc.TMDBID)
	}
}

func TestTMDBShowLookupSuggestsEpisodesWithoutStoringTheSeason(t *testing.T) {
	client := fakeTMDBClient{
		show: domain.Show{TMDBID: 100, Name: "A Show", Year: 2011},
		season: domain.Season{Number: 2, Episodes: []domain.Episode{
			{Number: 1, Title: "Pilot", Runtime: 45 * time.Minute},
			{Number: 2, Title: "Second", Runtime: 44 * time.Minute},
		}},
	}
	handler, db := tmdbTestServer(t, client)

	discID := strings.Repeat("cd", 32)
	saveScanWithTitles(t, db, discID, []domain.Title{
		{SourceFileName: "00001.mpls", Duration: 45 * time.Minute, Info: &domain.TitleInfo{
			SourceFileName: "00001.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"1"},
		}},
		{SourceFileName: "00002.mpls", Duration: 44 * time.Minute, Info: &domain.TitleInfo{
			SourceFileName: "00002.mpls", Duration: 44 * time.Minute, SegmentMap: []string{"2"},
		}},
	})

	rec, body := do(t, handler, http.MethodPost, "/api/discs/"+discID+"/mapping/lookup", map[string]any{
		"kind": "tv", "tmdb_id": 100, "season": 2,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("lookup status = %d, body = %v", rec.Code, body)
	}
	decision, _ := body["decision"].(map[string]any)
	if decision["title"] != "A Show" || decision["season"] != float64(2) {
		t.Fatalf("decision = %v", decision)
	}
	titles, _ := decision["titles"].([]any)
	if len(titles) != 2 {
		t.Fatalf("decision titles = %v", titles)
	}
	first := titles[0].(map[string]any)
	if first["role"] != "episode" || first["episode"] != float64(1) || first["episode_title"] != "Pilot" {
		t.Errorf("first title = %v", first)
	}

	// The season list goes along so the form can name episode numbers the
	// operator typed, which the plan may have numbered differently.
	episodes, _ := body["episodes"].([]any)
	if len(episodes) != 2 {
		t.Fatalf("episodes = %v, want the season list", body["episodes"])
	}
	episode := episodes[0].(map[string]any)
	if episode["number"] != float64(1) || episode["title"] != "Pilot" {
		t.Errorf("episode = %v", episode)
	}
	assertNoShowStored(t, db, 100)

	// The save turns the ephemeral suggestion into the show, the season, and
	// the disc's show reference.
	rec, saved := do(t, handler, http.MethodPut, "/api/discs/"+discID+"/mapping", decision)
	if rec.Code != http.StatusOK {
		t.Fatalf("save status = %d, body = %v", rec.Code, saved)
	}
	show, found, err := db.ShowByTMDB(context.Background(), 100)
	if err != nil || !found {
		t.Fatalf("the show was not stored: found=%v err=%v", found, err)
	}
	season, cached, err := db.Season(context.Background(), show.ID, 2, "en-US")
	if err != nil || !cached {
		t.Fatalf("the season was not stored: cached=%v err=%v", cached, err)
	}
	if len(season.Episodes) != 2 {
		t.Errorf("cached season has %d episodes", len(season.Episodes))
	}
	disc, err := db.Disc(context.Background(), discID)
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.ShowID != show.ID || disc.TMDBID != 100 {
		t.Errorf("disc metadata = %+v, want show %d", disc, show.ID)
	}
}

// TestTMDBShowLookupStartsAtTheEpisodeTheFormNames covers a disc that is not
// the first of its season: the operator numbered the form 9 to 12, and the
// lookup starts there instead of numbering the disc from one.
func TestTMDBShowLookupStartsAtTheEpisodeTheFormNames(t *testing.T) {
	episodes := make([]domain.Episode, 0, 12)
	for number := 1; number <= 12; number++ {
		episodes = append(episodes, domain.Episode{
			Number: number, Title: fmt.Sprintf("Episode %d", number), Runtime: 45 * time.Minute,
		})
	}
	client := fakeTMDBClient{
		show:   domain.Show{TMDBID: 200, Name: "A Show", Year: 2011},
		season: domain.Season{Number: 2, Episodes: episodes},
	}
	handler, db := tmdbTestServer(t, client)

	discID := strings.Repeat("12", 32)
	titles := make([]domain.Title, 0, 4)
	for number := 1; number <= 4; number++ {
		name := fmt.Sprintf("0000%d.mpls", number)
		titles = append(titles, domain.Title{SourceFileName: name, Duration: 45 * time.Minute, Info: &domain.TitleInfo{
			SourceFileName: name, Duration: 45 * time.Minute,
			SegmentMap: []string{fmt.Sprintf("%d", number)},
		}})
	}
	saveScanWithTitles(t, db, discID, titles)

	rec, body := do(t, handler, http.MethodPost, "/api/discs/"+discID+"/mapping/lookup", map[string]any{
		"kind": "tv", "tmdb_id": 200, "season": 2, "start_episode": 9,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("lookup status = %d, body = %v", rec.Code, body)
	}
	decision, _ := body["decision"].(map[string]any)
	decisionTitles, _ := decision["titles"].([]any)
	if len(decisionTitles) != 4 {
		t.Fatalf("decision titles = %v", decisionTitles)
	}
	for i, raw := range decisionTitles {
		title := raw.(map[string]any)
		want := 9 + i
		if title["episode"] != float64(want) {
			t.Errorf("title %d episode = %v, want %d", i, title["episode"], want)
		}
		if title["episode_title"] != fmt.Sprintf("Episode %d", want) {
			t.Errorf("title %d episode title = %v, want Episode %d", i, title["episode_title"], want)
		}
	}
}
