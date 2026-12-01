package mapping

import (
	"errors"
	"strings"
	"testing"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
)

func testConfig() config.Config {
	cfg := config.Default()
	cfg.MoviesRoot = "/movies"
	cfg.TVRoot = "/tv"
	cfg.MinTitleSeconds = 600
	return cfg
}

func discInfo(names ...string) domain.DiscInfo {
	info := domain.DiscInfo{Name: "TESTDISC"}
	for i, name := range names {
		info.Titles = append(info.Titles, domain.TitleInfo{
			Index:          i,
			SourceFileName: name,
			Duration:       time.Hour,
		})
	}
	return info
}

// problems returns the problems of an InvalidError, or nil when err is
// something else.
func problems(err error) []string {
	var invalid *InvalidError
	if errors.As(err, &invalid) {
		return invalid.Problems
	}
	return nil
}

func TestManualMovie(t *testing.T) {
	plan, err := Manual(discInfo("C1", "C2", "C3"), Decision{
		Kind:  domain.KindMovie,
		Movie: domain.Movie{Title: "Star Trek: First Contact", Year: 1996},
		Titles: []TitleDecision{
			{SourceFileName: "C1", Role: domain.RoleIgnore},
			{SourceFileName: "C2", Role: domain.RoleMain},
			{SourceFileName: "C3", Role: domain.RoleIgnore},
		},
	}, testConfig())
	if err != nil {
		t.Fatalf("Manual: %v", err)
	}
	if plan.Reason != domain.ReasonNone {
		t.Errorf("reason = %q, want none", plan.Reason)
	}
	if len(plan.Assignments) != 3 {
		t.Fatalf("got %d assignments, want 3", len(plan.Assignments))
	}

	want := "/movies/Star Trek First Contact (1996)/Star Trek First Contact (1996).mkv"
	if got := plan.Assignments[1].OutPath; got != want {
		t.Errorf("main out path = %q, want %q", got, want)
	}
	if got := plan.Assignments[0].OutPath; got != "" {
		t.Errorf("ignored title got the path %q, want none", got)
	}
}

func TestManualMovieProblems(t *testing.T) {
	base := Decision{
		Kind:  domain.KindMovie,
		Movie: domain.Movie{Title: "Heat", Year: 1995},
		Titles: []TitleDecision{
			{SourceFileName: "C1", Role: domain.RoleMain},
			{SourceFileName: "C2", Role: domain.RoleIgnore},
		},
	}
	with := func(change func(*Decision)) Decision {
		decision := base
		decision.Titles = append([]TitleDecision(nil), base.Titles...)
		if change != nil {
			change(&decision)
		}
		return decision
	}

	tests := []struct {
		name   string
		disc   domain.DiscInfo
		change func(*Decision)
		expect string
	}{
		{
			name:   "two main features",
			change: func(d *Decision) { d.Titles[1].Role = domain.RoleMain },
			expect: "exactly one main feature, got 2",
		},
		{
			name:   "no main feature",
			change: func(d *Decision) { d.Titles[0].Role = domain.RoleIgnore },
			expect: "exactly one main feature, got 0",
		},
		{
			name:   "no title",
			change: func(d *Decision) { d.Movie.Title = "  " },
			expect: "a movie needs a title",
		},
		{
			name:   "no year",
			change: func(d *Decision) { d.Movie.Year = 0 },
			expect: "a movie needs a year",
		},
		{
			name:   "implausible year",
			change: func(d *Decision) { d.Movie.Year = 195 },
			expect: "a movie needs a year",
		},
		{
			name:   "episodes on a movie disc",
			change: func(d *Decision) { d.Titles[1].Role = domain.RoleEpisode; d.Titles[1].Episode = 1 },
			expect: "a movie disc cannot have episodes",
		},
		{
			name:   "a title without a decision",
			disc:   discInfo("C1", "C2", "C3"),
			change: nil,
			expect: "C3 is not assigned",
		},
		{
			name:   "a title that is not on the disc",
			change: func(d *Decision) { d.Titles[1].SourceFileName = "C9" },
			expect: "C9 is not on this disc",
		},
		{
			name:   "a title decided twice",
			change: func(d *Decision) { d.Titles[1].SourceFileName = "C1" },
			expect: "C1 is decided twice",
		},
		{
			name:   "an unknown role",
			change: func(d *Decision) { d.Titles[1].Role = domain.RoleUnknown },
			expect: `has the role "unknown"`,
		},
		{
			name:   "an episode number on a main feature",
			change: func(d *Decision) { d.Titles[0].Episode = 4 },
			expect: "cannot carry the episode number 4",
		},
		{
			name:   "no kind",
			change: func(d *Decision) { d.Kind = domain.KindUnknown },
			expect: "choose whether the disc holds a movie",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			decision := with(test.change)
			disc := test.disc
			if len(disc.Titles) == 0 {
				disc = discInfo("C1", "C2")
			}
			plan, err := Manual(disc, decision, testConfig())
			if err == nil {
				t.Fatalf("Manual returned %+v, want an error containing %q", plan, test.expect)
			}
			found := false
			for _, problem := range problems(err) {
				if strings.Contains(problem, test.expect) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("problems = %v, want one containing %q", problems(err), test.expect)
			}
		})
	}
}

func TestManualTV(t *testing.T) {
	plan, err := Manual(discInfo("C1", "C2", "C3"), Decision{
		Kind:   domain.KindTV,
		Show:   domain.Show{Name: "Breaking Bad", Year: 2008},
		Season: 2,
		Titles: []TitleDecision{
			{SourceFileName: "C1", Role: domain.RoleEpisode, Episode: 5, EpisodeTitle: "Breakage"},
			{SourceFileName: "C2", Role: domain.RoleEpisode, Episode: 6},
			{SourceFileName: "C3", Role: domain.RoleIgnore},
		},
	}, testConfig())
	if err != nil {
		t.Fatalf("Manual: %v", err)
	}

	want := "/tv/Breaking Bad (2008)/Season 02/Breaking Bad - S02E05 - Breakage.mkv"
	if got := plan.Assignments[0].OutPath; got != want {
		t.Errorf("out path = %q, want %q", got, want)
	}
	want = "/tv/Breaking Bad (2008)/Season 02/Breaking Bad - S02E06.mkv"
	if got := plan.Assignments[1].OutPath; got != want {
		t.Errorf("out path without an episode title = %q, want %q", got, want)
	}
	if got := plan.Assignments[1].EpisodeTitle; got != "" {
		t.Errorf("episode title = %q, want empty", got)
	}
}

func TestManualTVProblems(t *testing.T) {
	base := Decision{
		Kind:   domain.KindTV,
		Show:   domain.Show{Name: "Breaking Bad", Year: 2008},
		Season: 2,
		Titles: []TitleDecision{
			{SourceFileName: "C1", Role: domain.RoleEpisode, Episode: 1},
			{SourceFileName: "C2", Role: domain.RoleEpisode, Episode: 2},
		},
	}
	with := func(change func(*Decision)) Decision {
		decision := base
		decision.Titles = append([]TitleDecision(nil), base.Titles...)
		change(&decision)
		return decision
	}

	tests := []struct {
		name   string
		change func(*Decision)
		expect string
	}{
		{
			name:   "no show name",
			change: func(d *Decision) { d.Show.Name = "" },
			expect: "needs a show name",
		},
		{
			name:   "no show year",
			change: func(d *Decision) { d.Show.Year = 0 },
			expect: "needs a year",
		},
		{
			name:   "a negative season",
			change: func(d *Decision) { d.Season = -1 },
			expect: "season cannot be negative",
		},
		{
			name:   "a main feature",
			change: func(d *Decision) { d.Titles[0].Role = domain.RoleMain },
			expect: "no main feature",
		},
		{
			name: "no episodes",
			change: func(d *Decision) {
				d.Titles[0].Role = domain.RoleIgnore
				d.Titles[1].Role = domain.RoleIgnore
			},
			expect: "at least one episode",
		},
		{
			name:   "an episode without a number",
			change: func(d *Decision) { d.Titles[0].Episode = 0 },
			expect: "has no episode number",
		},
		{
			name:   "the same episode twice",
			change: func(d *Decision) { d.Titles[1].Episode = 1 },
			expect: "episode 1 is used by C1 and C2",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			plan, err := Manual(discInfo("C1", "C2"), with(test.change), testConfig())
			if err == nil {
				t.Fatalf("Manual returned %+v, want an error containing %q", plan, test.expect)
			}
			found := false
			for _, problem := range problems(err) {
				if strings.Contains(problem, test.expect) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("problems = %v, want one containing %q", problems(err), test.expect)
			}
		})
	}
}

// TestManualReportsEveryProblem checks that the operator sees the whole form
// as wrong at once instead of fixing one field per attempt.
func TestManualReportsEveryProblem(t *testing.T) {
	_, err := Manual(discInfo("C1", "C2"), Decision{
		Kind:   domain.KindTV,
		Season: -1,
		Titles: []TitleDecision{
			{SourceFileName: "C1", Role: domain.RoleMain},
			{SourceFileName: "C2", Role: domain.RoleIgnore},
		},
	}, testConfig())

	got := problems(err)
	if len(got) < 4 {
		t.Errorf("problems = %v, want several at once", got)
	}
}

// TestManualDetectsCollidingPaths uses a long multi-byte show name, which the
// sanitizer limits to 120 runes but which exceeds the 200-byte file name
// budget. Two episodes of that show truncate to the same file name, and the
// plan must report that instead of writing two titles to one path.
func TestManualDetectsCollidingPaths(t *testing.T) {
	show := domain.Show{Name: strings.Repeat("Ж", 120), Year: 2008}
	_, err := Manual(discInfo("C1", "C2"), Decision{
		Kind:   domain.KindTV,
		Show:   show,
		Season: 1,
		Titles: []TitleDecision{
			{SourceFileName: "C1", Role: domain.RoleEpisode, Episode: 1},
			{SourceFileName: "C2", Role: domain.RoleEpisode, Episode: 2},
		},
	}, testConfig())

	if err == nil {
		t.Fatalf("Manual accepted two titles with the same path")
	}
	found := false
	for _, problem := range problems(err) {
		if strings.Contains(problem, "mapped to the same file") {
			found = true
		}
	}
	if !found {
		t.Errorf("problems = %v, want a colliding path", problems(err))
	}
}
