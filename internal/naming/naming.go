// Package naming builds Jellyfin library paths and sanitizes the parts that
// user data flows into.
//
// Every name that reaches a path goes through Sanitize. The function removes
// characters that are illegal on SMB shares, strips trailing dots and spaces,
// and enforces a length limit. It is a pure function with fixed expected
// output in its tests, because a change here renames files that already exist
// in the library.
//
// The paths always carry the year, for a movie and for the series folder of a
// television show. Jellyfin uses it to tell a remake from the original, and a
// template that sometimes emits a year would put one film in two places
// depending on what the operator typed. A movie or show without a year is
// therefore an error rather than a shorter path.
package naming

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"hanstheripper/internal/domain"
)

const (
	// MaxNameLength is the rune limit for one path component that the
	// sanitizer produces. It is well below the 255 bytes that common
	// filesystems allow, so a name built from several parts still fits.
	MaxNameLength = 120
	// maxFileStemBytes is the byte limit for a file name without its
	// extension. A television file name repeats the show name, the season and
	// episode numbers, and the episode title, so it is bounded separately.
	maxFileStemBytes = 200
	// placeholder is what a name sanitizes to when nothing is left. It is
	// never translated: it ends up in a file system, not in the interface.
	placeholder = "Untitled"
)

// illegalRunes are the characters that Windows and SMB shares do not accept in
// a file or directory name. They are removed rather than replaced, and the
// whitespace that a removal leaves behind is collapsed afterwards.
const illegalRunes = `\/:*?"<>|`

// MoviePath returns
// <moviesRoot>/<Title> (<Year>)/<Title> (<Year>).mkv.
func MoviePath(moviesRoot string, movie domain.Movie) (string, error) {
	stem, err := movieStem(movie)
	if err != nil {
		return "", err
	}
	if err := checkRoot("movies_root", moviesRoot); err != nil {
		return "", err
	}
	return filepath.Join(moviesRoot, stem, stem+".mkv"), nil
}

// EpisodePath returns
// <tvRoot>/<Show> (<Year>)/Season <NN>/<Show> - S<NN>E<NN> - <Title>.mkv.
//
// The episode title is optional. Without one the file name ends after the
// episode number, which is a name Jellyfin accepts and which is what a disc
// whose episodes are not named by any metadata produces.
func EpisodePath(tvRoot string, show domain.Show, episode domain.Episode, season int) (string, error) {
	if err := checkRoot("tv_root", tvRoot); err != nil {
		return "", err
	}
	if season < 0 {
		return "", fmt.Errorf("naming: season %d is not valid", season)
	}
	if episode.Number < 1 {
		return "", fmt.Errorf("naming: episode number %d is not valid", episode.Number)
	}

	showName, err := Sanitize(show.Name)
	if err != nil {
		return "", err
	}
	series, err := showStem(show)
	if err != nil {
		return "", err
	}

	stem := fmt.Sprintf("%s - S%02dE%02d", showName, season, episode.Number)
	if strings.TrimSpace(episode.Title) != "" {
		episodeTitle, err := Sanitize(episode.Title)
		if err != nil {
			return "", err
		}
		stem += " - " + episodeTitle
	}

	return filepath.Join(
		tvRoot,
		series,
		fmt.Sprintf("Season %02d", season),
		limitBytes(stem, maxFileStemBytes)+".mkv",
	), nil
}

// movieStem builds "<Title> (<Year>)".
func movieStem(movie domain.Movie) (string, error) {
	title, err := Sanitize(movie.Title)
	if err != nil {
		return "", err
	}
	if movie.Year <= 0 {
		return "", fmt.Errorf("naming: movie %q has no year", movie.Title)
	}
	return fmt.Sprintf("%s (%d)", title, movie.Year), nil
}

// showStem builds "<Show> (<Year>)".
func showStem(show domain.Show) (string, error) {
	name, err := Sanitize(show.Name)
	if err != nil {
		return "", err
	}
	if show.Year <= 0 {
		return "", fmt.Errorf("naming: show %q has no year", show.Name)
	}
	return fmt.Sprintf("%s (%d)", name, show.Year), nil
}

func checkRoot(what, root string) error {
	if strings.TrimSpace(root) == "" {
		return fmt.Errorf("naming: %s is empty", what)
	}
	return nil
}

// Sanitize returns name with the characters that are illegal on SMB shares
// removed, trailing dots and spaces stripped, and the length limited. It
// never returns an empty string: a name that sanitizes to nothing becomes a
// fixed placeholder.
//
// Leading dots are stripped as well. A leading dot hides the file on Unix and
// in Jellyfin's scanner, and a film whose title starts with one ("...And
// Justice for All") would otherwise land in a hidden directory.
func Sanitize(name string) (string, error) {
	return sanitize(name, MaxNameLength), nil
}

func sanitize(name string, limit int) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		switch {
		case r < 0x20 || r == 0x7f:
			// Control characters have no meaning in a name and confuse every
			// client that reads the directory. Whitespace is the exception:
			// it is kept and collapsed below, so that a tab or a newline
			// between two words does not glue them together.
			if unicode.IsSpace(r) {
				b.WriteRune(' ')
			}
			continue
		case strings.ContainsRune(illegalRunes, r):
			continue
		default:
			b.WriteRune(r)
		}
	}

	// Fields splits on any run of whitespace, which collapses the spaces a
	// removal left behind and trims both ends.
	s := strings.Join(strings.Fields(b.String()), " ")
	s = limitRunes(s, limit)
	s = strings.Trim(s, " .")
	if s == "" {
		return placeholder
	}
	return s
}

// limitRunes cuts s to at most limit runes, never in the middle of one, and
// removes whatever dots or spaces the cut exposed at the end.
func limitRunes(s string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(s) <= limit {
		return s
	}
	count := 0
	for index := range s {
		if count == limit {
			return strings.TrimRight(s[:index], " .")
		}
		count++
	}
	return s
}

// limitBytes cuts s to at most max bytes without splitting a rune. It is used
// for a file name that is assembled from several sanitized parts.
func limitBytes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return strings.TrimRight(s, " .")
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimRight(s[:cut], " .")
}
