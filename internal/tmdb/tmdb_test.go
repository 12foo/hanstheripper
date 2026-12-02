package tmdb

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testClient(t *testing.T, handler http.HandlerFunc) *client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return newClient("test-key", server.URL, server.Client())
}

func TestSearchMovieBuildsTheQueryAndParsesHits(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search/movie" {
			t.Errorf("path = %q, want /search/movie", r.URL.Path)
		}
		query := r.URL.Query()
		if got := query.Get("query"); got != "The Matrix" {
			t.Errorf("query = %q", got)
		}
		if got := query.Get("year"); got != "1999" {
			t.Errorf("year = %q", got)
		}
		if got := query.Get("api_key"); got != "test-key" {
			t.Errorf("api_key = %q", got)
		}
		if got := query.Get("language"); got != "de-DE" {
			t.Errorf("language = %q, want the language of the call", got)
		}
		fmt.Fprint(w, `{"results":[
			{"id":603,"title":"The Matrix","release_date":"1999-03-30","popularity":42.5},
			{"id":604,"title":"The Matrix Reloaded","release_date":"2003-05-15","popularity":20}
		]}`)
	})

	hits, err := client.SearchMovie(context.Background(), "The Matrix", 1999, "de-DE")
	if err != nil {
		t.Fatalf("SearchMovie: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("got %d hits, want 2", len(hits))
	}
	if hits[0].TMDBID != 603 || hits[0].Title != "The Matrix" || hits[0].Year != 1999 || hits[0].Score != 42.5 {
		t.Errorf("first hit = %+v", hits[0])
	}
}

func TestMovieParsesTheRuntime(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/movie/603" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("language"); got != DefaultLanguage {
			t.Errorf("language = %q, want the default %q", got, DefaultLanguage)
		}
		fmt.Fprint(w, `{"id":603,"title":"The Matrix","release_date":"1999-03-30","runtime":136}`)
	})

	movie, err := client.Movie(context.Background(), 603, "")
	if err != nil {
		t.Fatalf("Movie: %v", err)
	}
	if movie.TMDBID != 603 || movie.Title != "The Matrix" || movie.Year != 1999 {
		t.Errorf("movie = %+v", movie)
	}
	if movie.Runtime != 136*time.Minute {
		t.Errorf("runtime = %v, want 136m", movie.Runtime)
	}
}

func TestShowParsesTheNameAndStartYear(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tv/1399" {
			t.Errorf("path = %q", r.URL.Path)
		}
		fmt.Fprint(w, `{"id":1399,"name":"Game of Thrones","first_air_date":"2011-04-17"}`)
	})

	show, err := client.Show(context.Background(), 1399, "en-US")
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if show.TMDBID != 1399 || show.Name != "Game of Thrones" || show.Year != 2011 {
		t.Errorf("show = %+v", show)
	}
}

func TestSearchShowAndSeason(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/tv":
			fmt.Fprint(w, `{"results":[{"id":1399,"name":"Game of Thrones","first_air_date":"2011-04-17","popularity":100}]}`)
		case "/tv/1399/season/1":
			fmt.Fprint(w, `{"season_number":1,"episodes":[
				{"episode_number":1,"name":"Winter Is Coming","runtime":62},
				{"episode_number":2,"name":"The Kingsroad","runtime":null}
			]}`)
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	})

	hits, err := client.SearchShow(context.Background(), "Game of Thrones", "en-US")
	if err != nil {
		t.Fatalf("SearchShow: %v", err)
	}
	if len(hits) != 1 || hits[0].TMDBID != 1399 || hits[0].Year != 2011 {
		t.Fatalf("hits = %+v", hits)
	}

	season, err := client.Season(context.Background(), 1399, 1, "de-DE")
	if err != nil {
		t.Fatalf("Season: %v", err)
	}
	if season.Number != 1 || len(season.Episodes) != 2 {
		t.Fatalf("season = %+v", season)
	}
	if season.Language != "de-DE" {
		t.Errorf("season language = %q, want the language of the call", season.Language)
	}
	if season.Episodes[0].Title != "Winter Is Coming" || season.Episodes[0].Runtime != 62*time.Minute {
		t.Errorf("first episode = %+v", season.Episodes[0])
	}
	if season.Episodes[1].Runtime != 0 {
		t.Errorf("missing runtime = %v, want zero", season.Episodes[1].Runtime)
	}
}

func TestErrorResponseNamesTheMessage(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"status_message":"Invalid API key: You must be granted a valid key."}`)
	})

	_, err := client.SearchMovie(context.Background(), "The Matrix", 1999, "en-US")
	if err == nil {
		t.Fatal("SearchMovie reported no error")
	}
	if want := "Invalid API key"; !strings.Contains(err.Error(), want) {
		t.Errorf("error = %q, want it to contain %q", err, want)
	}
}

func TestAnEmptyKeyDoesNotReachTheNetwork(t *testing.T) {
	client := newClient("", "http://127.0.0.1:1", nil)
	if _, err := client.SearchMovie(context.Background(), "The Matrix", 1999, "en-US"); err == nil {
		t.Fatal("SearchMovie with no key reported no error")
	}
}
