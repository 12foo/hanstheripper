package naming

import (
	"path/filepath"
	"strings"
	"testing"

	"hanstheripper/internal/domain"
)

func TestSanitize(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "Heat", "Heat"},
		{"colon is removed, whitespace stays single", "Star Trek: Discovery", "Star Trek Discovery"},
		{"colon without space joins the words", "Kill Bill: Vol. 1", "Kill Bill Vol. 1"},
		{"question mark is removed", "What If?", "What If"},
		{"all illegal characters", `a\b/c:d*e?f"g<h>i|j`, "abcdefghij"},
		{"control characters are removed", "A\x00B\x1fC", "ABC"},
		{"trailing dot and spaces are stripped", "Heat. ", "Heat"},
		{"leading dot is stripped", "...And Justice for All", "And Justice for All"},
		{"surrounding spaces are trimmed", "   Heat   ", "Heat"},
		{"inner whitespace is collapsed", "A   B\tC", "A B C"},
		{"umlauts survive", "Die Blechtrommel – Teil 2", "Die Blechtrommel – Teil 2"},
		{"empty becomes the placeholder", "", placeholder},
		{"only illegal characters become the placeholder", ":::", placeholder},
		{"only a dot becomes the placeholder", ".", placeholder},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := Sanitize(test.in)
			if err != nil {
				t.Fatalf("Sanitize(%q): %v", test.in, err)
			}
			if got != test.want {
				t.Errorf("Sanitize(%q) = %q, want %q", test.in, got, test.want)
			}
		})
	}
}

func TestSanitizeLength(t *testing.T) {
	long := strings.Repeat("a", MaxNameLength+50)
	got, err := Sanitize(long)
	if err != nil {
		t.Fatalf("Sanitize: %v", err)
	}
	if len(got) != MaxNameLength {
		t.Errorf("len(Sanitize(long)) = %d, want %d", len(got), MaxNameLength)
	}

	// A cut that lands on a dot must not leave the dot behind.
	dotted := strings.Repeat("a", MaxNameLength-1) + ".b"
	got, err = Sanitize(dotted)
	if err != nil {
		t.Fatalf("Sanitize: %v", err)
	}
	if strings.HasSuffix(got, ".") {
		t.Errorf("Sanitize(%q) = %q ends with a dot", "a….b", got)
	}

	// A multi-byte rune must not be cut in half.
	umlauts := strings.Repeat("ä", MaxNameLength+10)
	got, err = Sanitize(umlauts)
	if err != nil {
		t.Fatalf("Sanitize: %v", err)
	}
	if !strings.HasPrefix(umlauts, got) {
		t.Errorf("Sanitize cut inside a rune: %q", got)
	}
	if len([]rune(got)) != MaxNameLength {
		t.Errorf("rune count = %d, want %d", len([]rune(got)), MaxNameLength)
	}
}

func TestMoviePath(t *testing.T) {
	got, err := MoviePath("/movies", domain.Movie{Title: "Star Trek: First Contact", Year: 1996})
	if err != nil {
		t.Fatalf("MoviePath: %v", err)
	}
	want := filepath.Join("/movies", "Star Trek First Contact (1996)", "Star Trek First Contact (1996).mkv")
	if got != want {
		t.Errorf("MoviePath = %q, want %q", got, want)
	}
}

func TestMoviePathErrors(t *testing.T) {
	tests := []struct {
		name   string
		root   string
		movie  domain.Movie
		expect string
	}{
		{"no year", "/movies", domain.Movie{Title: "Heat"}, "has no year"},
		{"no title", "/movies", domain.Movie{Year: 1995}, "Untitled"},
		{"no root", "", domain.Movie{Title: "Heat", Year: 1995}, "movies_root is empty"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := MoviePath(test.root, test.movie)
			if test.expect == "Untitled" {
				// An empty title is not an error: the sanitizer supplies a
				// placeholder, which is deliberate so that a path always
				// exists once the year is known.
				if err != nil {
					t.Fatalf("MoviePath: %v", err)
				}
				if !strings.Contains(got, "Untitled (1995)") {
					t.Errorf("MoviePath = %q, want the placeholder in the path", got)
				}
				return
			}
			if err == nil {
				t.Fatalf("MoviePath = %q, want an error containing %q", got, test.expect)
			}
			if !strings.Contains(err.Error(), test.expect) {
				t.Errorf("error = %v, want it to contain %q", err, test.expect)
			}
		})
	}
}

func TestEpisodePath(t *testing.T) {
	show := domain.Show{Name: "Breaking Bad", Year: 2008}

	got, err := EpisodePath("/tv", show, domain.Episode{Number: 7, Title: "No Más"}, 2)
	if err != nil {
		t.Fatalf("EpisodePath: %v", err)
	}
	want := filepath.Join("/tv", "Breaking Bad (2008)", "Season 02", "Breaking Bad - S02E07 - No Más.mkv")
	if got != want {
		t.Errorf("EpisodePath = %q, want %q", got, want)
	}

	// Without an episode title the name ends after the episode number.
	got, err = EpisodePath("/tv", show, domain.Episode{Number: 7}, 2)
	if err != nil {
		t.Fatalf("EpisodePath: %v", err)
	}
	want = filepath.Join("/tv", "Breaking Bad (2008)", "Season 02", "Breaking Bad - S02E07.mkv")
	if got != want {
		t.Errorf("EpisodePath = %q, want %q", got, want)
	}
}

func TestEpisodePathErrors(t *testing.T) {
	show := domain.Show{Name: "Breaking Bad", Year: 2008}

	tests := []struct {
		name    string
		root    string
		show    domain.Show
		episode domain.Episode
		season  int
		expect  string
	}{
		{"no season year", "/tv", domain.Show{Name: "Breaking Bad"}, domain.Episode{Number: 1}, 1, "has no year"},
		{"no episode number", "/tv", show, domain.Episode{}, 1, "episode number 0"},
		{"no root", "", show, domain.Episode{Number: 1}, 1, "tv_root is empty"},
		{"negative season", "/tv", show, domain.Episode{Number: 1}, -1, "season -1"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := EpisodePath(test.root, test.show, test.episode, test.season)
			if err == nil {
				t.Fatalf("EpisodePath = %q, want an error containing %q", got, test.expect)
			}
			if !strings.Contains(err.Error(), test.expect) {
				t.Errorf("error = %v, want it to contain %q", err, test.expect)
			}
		})
	}
}

func TestEpisodePathLimitsTheFileName(t *testing.T) {
	show := domain.Show{Name: strings.Repeat("Show ", 40), Year: 2008}
	episode := domain.Episode{Number: 1, Title: strings.Repeat("Titel ", 40)}

	got, err := EpisodePath("/tv", show, episode, 1)
	if err != nil {
		t.Fatalf("EpisodePath: %v", err)
	}
	base := filepath.Base(got)
	if len(base) > maxFileStemBytes+len(".mkv") {
		t.Errorf("file name is %d bytes, want at most %d", len(base), maxFileStemBytes+len(".mkv"))
	}
	if !strings.HasSuffix(base, ".mkv") {
		t.Errorf("file name %q lost its extension", base)
	}
}
