//go:build live

// The live test reaches the real TMDB API. It is excluded from the normal
// test run because it needs the network and an API key. Run it with
//
//	TMDB_API_KEY=... go test -tags live ./internal/tmdb -run TestLive -v
package tmdb

import (
	"context"
	"os"
	"testing"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/mapping"
)

func TestLiveSearch(t *testing.T) {
	key := os.Getenv("TMDB_API_KEY")
	if key == "" {
		t.Skip("TMDB_API_KEY is not set")
	}

	client := New(key)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	movies, err := client.SearchMovie(ctx, "The Matrix", 1999, DefaultLanguage)
	if err != nil {
		t.Fatalf("SearchMovie: %v", err)
	}
	if len(movies) == 0 {
		t.Fatal("SearchMovie returned no hits")
	}
	if movies[0].TMDBID != 603 {
		t.Errorf("first movie hit = %d (%q), want 603", movies[0].TMDBID, movies[0].Title)
	}

	movie, err := client.Movie(ctx, movies[0].TMDBID, DefaultLanguage)
	if err != nil {
		t.Fatalf("Movie: %v", err)
	}
	if movie.Runtime <= 0 {
		t.Errorf("movie runtime = %v, want a positive value", movie.Runtime)
	}

	cfg := config.Default()
	cfg.MoviesRoot = "/tmp/hanstheripper-dev/live/movies"
	cfg.TVRoot = "/tmp/hanstheripper-dev/live/tv"
	cfg.MinTitleSeconds = 600
	moviePlan, err := mapping.Movie(domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "00001.mpls", Duration: movie.Runtime + 4*time.Minute},
		{SourceFileName: "00002.mpls", Duration: 8 * time.Minute},
	}}, movie, cfg)
	if err != nil {
		t.Fatalf("mapping.Movie: %v", err)
	}
	if moviePlan.Reason != domain.ReasonNone {
		t.Errorf("movie plan = %q (%v), want a resolved plan", moviePlan.Reason, moviePlan.Notes)
	}

	shows, err := client.SearchShow(ctx, "Game of Thrones", DefaultLanguage)
	if err != nil {
		t.Fatalf("SearchShow: %v", err)
	}
	if len(shows) == 0 {
		t.Fatal("SearchShow returned no hits")
	}
	if shows[0].TMDBID != 1399 {
		t.Errorf("first show hit = %d (%q), want 1399", shows[0].TMDBID, shows[0].Name)
	}

	showDetail, err := client.Show(ctx, shows[0].TMDBID, DefaultLanguage)
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if showDetail.Name != "Game of Thrones" || showDetail.Year != 2011 {
		t.Errorf("show detail = %+v", showDetail)
	}

	season, err := client.Season(ctx, shows[0].TMDBID, 1, DefaultLanguage)
	if err != nil {
		t.Fatalf("Season: %v", err)
	}
	if len(season.Episodes) != 10 {
		t.Errorf("season 1 has %d episodes, want 10", len(season.Episodes))
	}
	if season.Episodes[0].Title == "" || season.Episodes[0].Runtime <= 0 {
		t.Errorf("first episode = %+v, want a title and a runtime", season.Episodes[0])
	}

	show := domain.Show{TMDBID: shows[0].TMDBID, Name: shows[0].Name, Year: shows[0].Year}
	// Season 1 has two episodes with a runtime of 56 minutes, so those
	// cannot identify a title. Use two episodes whose runtimes are unique.
	tvPlan, err := mapping.TV(domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "00001.mpls", Duration: season.Episodes[0].Runtime},
		{SourceFileName: "00002.mpls", Duration: season.Episodes[4].Runtime},
	}}, show, season, cfg, 0, nil, 0)
	if err != nil {
		t.Fatalf("mapping.TV: %v", err)
	}
	if tvPlan.Reason != domain.ReasonNone {
		t.Errorf("television plan = %q (%v), want a resolved plan", tvPlan.Reason, tvPlan.Notes)
	}
}
