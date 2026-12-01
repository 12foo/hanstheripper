// Package tmdb is the metadata client.
//
// The client is only called during analysis: once per disc for a movie or a
// show, and once per (show, season). Results are stored in the database, so a
// metadata problem never affects an encode or a publish that is already
// running.
package tmdb

import (
	"context"
	"fmt"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/stub"
)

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
type Client interface {
	SearchMovie(ctx context.Context, title string, year int) ([]MovieHit, error)
	Movie(ctx context.Context, id int) (domain.Movie, error)
	SearchShow(ctx context.Context, name string) ([]ShowHit, error)
	Season(ctx context.Context, showID, season int) (domain.Season, error)
}

// New returns a Client for the given API key.
func New(apiKey string) Client {
	return &client{apiKey: apiKey}
}

type client struct {
	apiKey string
}

var _ Client = (*client)(nil)

func (c *client) SearchMovie(ctx context.Context, title string, year int) ([]MovieHit, error) {
	return nil, fmt.Errorf("tmdb: search movie %q: %w", title, stub.ErrNotImplemented)
}

func (c *client) Movie(ctx context.Context, id int) (domain.Movie, error) {
	return domain.Movie{}, fmt.Errorf("tmdb: movie %d: %w", id, stub.ErrNotImplemented)
}

func (c *client) SearchShow(ctx context.Context, name string) ([]ShowHit, error) {
	return nil, fmt.Errorf("tmdb: search show %q: %w", name, stub.ErrNotImplemented)
}

func (c *client) Season(ctx context.Context, showID, season int) (domain.Season, error) {
	return domain.Season{}, fmt.Errorf("tmdb: season %d of show %d: %w", season, showID, stub.ErrNotImplemented)
}
