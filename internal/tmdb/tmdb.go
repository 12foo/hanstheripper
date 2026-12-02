// Package tmdb is the metadata client.
//
// The client is called during analysis, once per disc for a movie or a show
// and once per (show, season), and from the manual search in the review view.
// A confirmed result is stored in the database. A manual search result lives
// only in the response until the operator saves the mapping, so a metadata
// problem never affects an encode or a publish that is already running.
//
// The client speaks the public version 3 API with an API key. It is kept
// deliberately small: it searches and it reads one record, and every decision
// about what a result means belongs to the mapping package.
package tmdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hanstheripper/internal/domain"
)

// DefaultBaseURL is the public API root. The tests replace it with a local
// server so that they can describe the response instead of reaching TMDB.
const DefaultBaseURL = "https://api.themoviedb.org/3"

// DefaultLanguage is the language a request asks for when the caller names
// none. A configuration that carries no usable tag still has to be able to
// look a disc up.
const DefaultLanguage = "en-US"

// MovieHit is one result of a movie search.
type MovieHit struct {
	TMDBID int
	Title  string
	Year   int
	Score  float64
}

// ShowHit is one result of a show search.
type ShowHit struct {
	TMDBID int
	Name   string
	Year   int
	Score  float64
}

// Client is the part of TMDB the pipeline uses.
//
// Every method takes the language of the answer. It chooses the translation of
// the fields that TMDB translates, which is the title of a movie or a show,
// the name of an episode, and the overview. A search matches original and
// translated titles either way, so the query is the same in every language;
// only the names that come back differ. An empty language asks for
// DefaultLanguage.
//
// A language is passed through as it arrives, and a season keeps the tag it was
// fetched with, so callers pass the canonical form: a lower-case language and
// an upper-case region, as config.NormalizeLanguageTag produces. Two spellings
// of the same language would otherwise miss each other in the season cache.
type Client interface {
	SearchMovie(ctx context.Context, title string, year int, language string) ([]MovieHit, error)
	Movie(ctx context.Context, id int, language string) (domain.Movie, error)
	SearchShow(ctx context.Context, name string, language string) ([]ShowHit, error)
	Show(ctx context.Context, id int, language string) (domain.Show, error)
	Season(ctx context.Context, showID, season int, language string) (domain.Season, error)
}

// New returns a Client for the given API key.
func New(apiKey string) Client {
	return newClient(apiKey, DefaultBaseURL, nil)
}

// newClient builds a client for one base URL. A nil HTTP client gets a
// timeout, so a metadata request cannot keep the analyzer waiting forever
// even when the caller forgot a deadline.
func newClient(apiKey, baseURL string, httpClient *http.Client) *client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &client{
		apiKey:  strings.TrimSpace(apiKey),
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    httpClient,
	}
}

type client struct {
	apiKey  string
	baseURL string
	http    *http.Client
}

var _ Client = (*client)(nil)

func (c *client) SearchMovie(ctx context.Context, title string, year int, language string) ([]MovieHit, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, errors.New("tmdb: search movie: the title is empty")
	}

	query := url.Values{}
	query.Set("query", title)
	query.Set("include_adult", "false")
	if year > 0 {
		query.Set("year", strconv.Itoa(year))
	}

	var response struct {
		Results []struct {
			ID          int     `json:"id"`
			Title       string  `json:"title"`
			ReleaseDate string  `json:"release_date"`
			Popularity  float64 `json:"popularity"`
		} `json:"results"`
	}
	if err := c.get(ctx, "/search/movie", query, language, &response); err != nil {
		return nil, fmt.Errorf("tmdb: search movie %q: %w", title, err)
	}

	hits := make([]MovieHit, 0, len(response.Results))
	for _, result := range response.Results {
		if result.ID == 0 {
			continue
		}
		hits = append(hits, MovieHit{
			TMDBID: result.ID,
			Title:  result.Title,
			Year:   yearOf(result.ReleaseDate),
			Score:  result.Popularity,
		})
	}
	return hits, nil
}

func (c *client) Movie(ctx context.Context, id int, language string) (domain.Movie, error) {
	if id <= 0 {
		return domain.Movie{}, fmt.Errorf("tmdb: movie id %d is not valid", id)
	}

	var response struct {
		ID          int    `json:"id"`
		Title       string `json:"title"`
		ReleaseDate string `json:"release_date"`
		Runtime     int    `json:"runtime"`
	}
	if err := c.get(ctx, "/movie/"+strconv.Itoa(id), nil, language, &response); err != nil {
		return domain.Movie{}, fmt.Errorf("tmdb: movie %d: %w", id, err)
	}

	return domain.Movie{
		TMDBID:  response.ID,
		Title:   response.Title,
		Year:    yearOf(response.ReleaseDate),
		Runtime: time.Duration(response.Runtime) * time.Minute,
	}, nil
}

func (c *client) SearchShow(ctx context.Context, name string, language string) ([]ShowHit, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("tmdb: search show: the name is empty")
	}

	query := url.Values{}
	query.Set("query", name)
	query.Set("include_adult", "false")

	var response struct {
		Results []struct {
			ID           int     `json:"id"`
			Name         string  `json:"name"`
			FirstAirDate string  `json:"first_air_date"`
			Popularity   float64 `json:"popularity"`
		} `json:"results"`
	}
	if err := c.get(ctx, "/search/tv", query, language, &response); err != nil {
		return nil, fmt.Errorf("tmdb: search show %q: %w", name, err)
	}

	hits := make([]ShowHit, 0, len(response.Results))
	for _, result := range response.Results {
		if result.ID == 0 {
			continue
		}
		hits = append(hits, ShowHit{
			TMDBID: result.ID,
			Name:   result.Name,
			Year:   yearOf(result.FirstAirDate),
			Score:  result.Popularity,
		})
	}
	return hits, nil
}

func (c *client) Show(ctx context.Context, id int, language string) (domain.Show, error) {
	if id <= 0 {
		return domain.Show{}, fmt.Errorf("tmdb: show id %d is not valid", id)
	}

	var response struct {
		ID           int    `json:"id"`
		Name         string `json:"name"`
		FirstAirDate string `json:"first_air_date"`
	}
	if err := c.get(ctx, "/tv/"+strconv.Itoa(id), nil, language, &response); err != nil {
		return domain.Show{}, fmt.Errorf("tmdb: show %d: %w", id, err)
	}

	return domain.Show{
		TMDBID: response.ID,
		Name:   response.Name,
		Year:   yearOf(response.FirstAirDate),
	}, nil
}

func (c *client) Season(ctx context.Context, showID, season int, language string) (domain.Season, error) {
	if showID <= 0 {
		return domain.Season{}, fmt.Errorf("tmdb: show id %d is not valid", showID)
	}
	if season < 0 {
		return domain.Season{}, fmt.Errorf("tmdb: season %d is not valid", season)
	}

	var response struct {
		SeasonNumber int `json:"season_number"`
		Episodes     []struct {
			EpisodeNumber int    `json:"episode_number"`
			Name          string `json:"name"`
			Runtime       *int   `json:"runtime"`
		} `json:"episodes"`
	}
	path := "/tv/" + strconv.Itoa(showID) + "/season/" + strconv.Itoa(season)
	if err := c.get(ctx, path, nil, language, &response); err != nil {
		return domain.Season{}, fmt.Errorf("tmdb: season %d of show %d: %w", season, showID, err)
	}

	number := response.SeasonNumber
	if number == 0 {
		number = season
	}

	episodes := make([]domain.Episode, 0, len(response.Episodes))
	for _, episode := range response.Episodes {
		if episode.EpisodeNumber < 1 {
			continue
		}
		var runtime time.Duration
		if episode.Runtime != nil && *episode.Runtime > 0 {
			runtime = time.Duration(*episode.Runtime) * time.Minute
		}
		episodes = append(episodes, domain.Episode{
			Number:  episode.EpisodeNumber,
			Title:   episode.Name,
			Runtime: runtime,
		})
	}
	return domain.Season{Number: number, Language: languageOrDefault(language), Episodes: episodes}, nil
}

// get performs one request and decodes a JSON response. The API key and the
// language are added here so that no caller can forget either.
func (c *client) get(ctx context.Context, path string, query url.Values, language string, target any) error {
	if c.apiKey == "" {
		return errors.New("the TMDB API key is not configured")
	}

	values := url.Values{}
	for key, list := range query {
		for _, value := range list {
			values.Add(key, value)
		}
	}
	values.Set("api_key", c.apiKey)
	values.Set("language", languageOrDefault(language))

	endpoint := c.baseURL + path + "?" + values.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "hanstheripper")

	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		message := readErrorMessage(response)
		if message == "" {
			return fmt.Errorf("%s returned %s", path, response.Status)
		}
		return fmt.Errorf("%s returned %s: %s", path, response.Status, message)
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(body, target); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

// readErrorMessage extracts the message TMDB puts in a failed response. The
// body is small and is only read when the status was not OK.
func readErrorMessage(response *http.Response) string {
	var body struct {
		StatusMessage string `json:"status_message"`
	}
	content, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		return ""
	}
	if err := json.Unmarshal(content, &body); err != nil {
		return ""
	}
	return strings.TrimSpace(body.StatusMessage)
}

// languageOrDefault returns the tag a request asks TMDB for. An empty tag is a
// caller saying nothing about a language, which is not an error: the pipeline
// still has to be able to look a disc up when no metadata language is set.
func languageOrDefault(tag string) string {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return DefaultLanguage
	}
	return tag
}

// yearOf returns the year from a TMDB date, which is an ISO date or an empty
// string. A malformed date is treated as unknown rather than as an error: the
// mapping stage can work without a year, it just cannot use it as a
// confirmation.
func yearOf(date string) int {
	if len(date) < 4 {
		return 0
	}
	year, err := strconv.Atoi(date[:4])
	if err != nil || year <= 0 {
		return 0
	}
	return year
}
