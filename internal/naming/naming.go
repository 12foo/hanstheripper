// Package naming builds Jellyfin library paths and sanitizes the parts that
// user data flows into.
//
// Every name that reaches a path goes through Sanitize. The function removes
// characters that are illegal on SMB shares, strips trailing dots and spaces,
// and enforces a length limit. It is a pure function with fixed expected
// output in its tests, because a change here renames files that already exist
// in the library.
package naming

import (
	"fmt"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/stub"
)

// MoviePath returns
// <moviesRoot>/<Title> (<Year>)/<Title> (<Year>).mkv.
func MoviePath(moviesRoot string, movie domain.Movie) (string, error) {
	return "", fmt.Errorf("naming: movie path for %q: %w", movie.Title, stub.ErrNotImplemented)
}

// EpisodePath returns
// <tvRoot>/<Show> (<Year>)/Season <NN>/<Show> - S<NN>E<NN> - <Title>.mkv.
func EpisodePath(tvRoot string, show domain.Show, episode domain.Episode, season int) (string, error) {
	return "", fmt.Errorf("naming: episode path for %q S%dE%d: %w", show.Name, season, episode.Number, stub.ErrNotImplemented)
}

// Sanitize returns name with the characters that are illegal on SMB shares
// removed, trailing dots and spaces stripped, and the length limited. It
// never returns an empty string: a name that sanitizes to nothing becomes a
// fixed placeholder.
func Sanitize(name string) (string, error) {
	return "", fmt.Errorf("naming: sanitize %q: %w", name, stub.ErrNotImplemented)
}
