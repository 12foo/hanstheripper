package mapping

import (
	"fmt"
	"strings"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/naming"
)

// Decision is the operator's mapping of one disc. It is the whole decision for
// the disc rather than a field at a time, so that a disc can never be stored
// with a path for one title and none for another.
type Decision struct {
	Kind domain.Kind
	// Movie is used when Kind is KindMovie.
	Movie domain.Movie
	// Show and Season are used when Kind is KindTV. The show lives on the disc
	// record for now: there is no metadata lookup, so there is no show record
	// to share between the discs of a season.
	Show   domain.Show
	Season int
	// Titles has one entry per title of the disc.
	Titles []TitleDecision
}

// TitleDecision is what one title becomes.
type TitleDecision struct {
	SourceFileName string
	Role           domain.Role
	// Episode is zero unless Role is RoleEpisode.
	Episode int
	// EpisodeTitle is the optional name of the episode. It only reaches the
	// library path; nothing looks it up.
	EpisodeTitle string
}

// InvalidError reports every problem with a decision. The interface shows the
// list under the form instead of failing on the first one, so the operator
// fixes the whole form in one pass.
type InvalidError struct {
	Problems []string
}

func (e *InvalidError) Error() string {
	return "mapping: " + strings.Join(e.Problems, "; ")
}

// firstYear is the earliest year a library entry may carry. It is the year of
// the earliest surviving film, and it exists to catch a typo such as 195
// instead of 1950 before it becomes a directory name.
const firstYear = 1888

// Manual plans a disc from the operator's decision: every title gets a role,
// the produced titles get a library path, and the result is either a fully
// resolved plan or an InvalidError that names everything wrong with it.
//
// The decision must cover every title of the disc. A title that is left out
// would otherwise keep the role unknown, which no later stage acts on, and the
// disc would look resolved while one of its titles was still undecided.
func Manual(disc domain.DiscInfo, d Decision, cfg config.Config) (Plan, error) {
	if len(disc.Titles) == 0 {
		return Plan{}, &InvalidError{Problems: []string{"the disc reported no titles"}}
	}

	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, fmt.Sprintf(format, args...))
	}

	decisions := make(map[string]TitleDecision, len(d.Titles))
	for _, entry := range d.Titles {
		if entry.SourceFileName == "" {
			add("a title decision has no source file name")
			continue
		}
		if _, dup := decisions[entry.SourceFileName]; dup {
			add("%s is decided twice", entry.SourceFileName)
			continue
		}
		decisions[entry.SourceFileName] = entry
	}

	known := make(map[string]struct{}, len(disc.Titles))
	for _, title := range disc.Titles {
		known[title.SourceFileName] = struct{}{}
		if _, ok := decisions[title.SourceFileName]; !ok {
			add("%s is not assigned", title.SourceFileName)
		}
	}
	for name := range decisions {
		if _, ok := known[name]; !ok {
			add("%s is not on this disc", name)
		}
	}

	counts := map[domain.Role]int{}
	for _, title := range disc.Titles {
		entry, ok := decisions[title.SourceFileName]
		if !ok {
			continue
		}
		switch entry.Role {
		case domain.RoleMain, domain.RoleEpisode, domain.RoleIgnore:
			counts[entry.Role]++
		default:
			add("%s has the role %q, which is not main, episode, or ignore", title.SourceFileName, entry.Role)
			continue
		}
		if entry.Role != domain.RoleEpisode && entry.Episode != 0 {
			add("%s is not an episode and cannot carry the episode number %d", title.SourceFileName, entry.Episode)
		}
		if entry.Role != domain.RoleEpisode && entry.EpisodeTitle != "" {
			add("%s is not an episode and cannot carry an episode title", title.SourceFileName)
		}
	}

	switch d.Kind {
	case domain.KindMovie:
		if strings.TrimSpace(d.Movie.Title) == "" {
			add("a movie needs a title")
		}
		if !validYear(d.Movie.Year) {
			add("a movie needs a year between %d and %d, got %d", firstYear, nextYear(), d.Movie.Year)
		}
		if counts[domain.RoleMain] != 1 {
			add("a movie needs exactly one main feature, got %d", counts[domain.RoleMain])
		}
		if counts[domain.RoleEpisode] > 0 {
			add("a movie disc cannot have episodes")
		}

	case domain.KindTV:
		if strings.TrimSpace(d.Show.Name) == "" {
			add("a television disc needs a show name")
		}
		if !validYear(d.Show.Year) {
			add("a television disc needs a year between %d and %d, got %d", firstYear, nextYear(), d.Show.Year)
		}
		if d.Season < 0 {
			add("a season cannot be negative, got %d", d.Season)
		}
		if counts[domain.RoleMain] > 0 {
			add("a television disc has no main feature")
		}
		if counts[domain.RoleEpisode] == 0 {
			add("a television disc needs at least one episode")
		}

		seen := map[int]string{}
		for _, title := range disc.Titles {
			entry, ok := decisions[title.SourceFileName]
			if !ok || entry.Role != domain.RoleEpisode {
				continue
			}
			if entry.Episode < 1 {
				add("%s is an episode but has no episode number", title.SourceFileName)
				continue
			}
			if other, dup := seen[entry.Episode]; dup {
				add("episode %d is used by %s and %s", entry.Episode, other, title.SourceFileName)
				continue
			}
			seen[entry.Episode] = title.SourceFileName
		}

	case domain.KindUnknown:
		add("choose whether the disc holds a movie or a television season")
	default:
		add("the kind %q is not movie or tv", d.Kind)
	}

	if len(problems) > 0 {
		return Plan{}, &InvalidError{Problems: problems}
	}

	// The decision has the right shape, so the paths can be built. Their
	// errors are reported the same way, because a problem the operator can fix
	// belongs in the form either way.
	plan := Plan{Assignments: make([]Assignment, 0, len(disc.Titles))}
	paths := map[string]string{}

	for _, title := range disc.Titles {
		entry := decisions[title.SourceFileName]
		assignment := Assignment{
			SourceFileName: title.SourceFileName,
			Role:           entry.Role,
			Episode:        entry.Episode,
			EpisodeTitle:   entry.EpisodeTitle,
		}

		switch entry.Role {
		case domain.RoleMain:
			path, err := naming.MoviePath(cfg.MoviesRoot, d.Movie)
			if err != nil {
				add("%v", err)
				break
			}
			assignment.OutPath = path

		case domain.RoleEpisode:
			episode := domain.Episode{Number: entry.Episode, Title: entry.EpisodeTitle}
			path, err := naming.EpisodePath(cfg.TVRoot, d.Show, episode, d.Season)
			if err != nil {
				add("%v", err)
				break
			}
			assignment.OutPath = path
		}

		if assignment.OutPath != "" {
			if other, dup := paths[assignment.OutPath]; dup {
				add("%s and %s are mapped to the same file %s", other, title.SourceFileName, assignment.OutPath)
			} else {
				paths[assignment.OutPath] = title.SourceFileName
			}
		}
		plan.Assignments = append(plan.Assignments, assignment)
	}

	if len(problems) > 0 {
		return Plan{}, &InvalidError{Problems: problems}
	}
	return plan, nil
}

// validYear reports whether year can name a library entry.
func validYear(year int) bool {
	return year >= firstYear && year <= nextYear()
}

func nextYear() int { return time.Now().Year() + 1 }
