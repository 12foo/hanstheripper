// Package mapping holds the decisions of the analysis stage as pure
// functions: which title is the main feature, which title is which episode,
// which output path a title gets, and which audio tracks an encode produces.
//
// Nothing in this package starts a process or touches the database. The
// inputs are a parsed disc, stored metadata, and the configuration; the
// outputs are a plan or a reason why a human has to decide. That is what makes
// the recorded-disc fixtures useful as tests.
package mapping

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/ffmpeg"
	"hanstheripper/internal/lang"
	"hanstheripper/internal/naming"
	"hanstheripper/internal/selection"
)

// Assignment is what one title of a disc becomes.
type Assignment struct {
	SourceFileName string
	Role           domain.Role
	// Episode is zero unless Role is RoleEpisode.
	Episode int
	// EpisodeTitle is the optional episode name that reaches the path.
	EpisodeTitle string
	// OutPath is the final library path, computed before anything is ripped
	// so that the interface can show it and the unique index can catch two
	// titles mapped to the same file.
	OutPath string
	// Trim is set only on split rows.
	Trim *domain.Trim
}

// Plan is the result of mapping one disc.
//
// A plan with Reason == domain.ReasonNone is fully resolved and the disc can
// go to the rip stage. Any other reason means the disc goes to needs_info and
// the operator resolves it; the assignments are then a pre-filled suggestion
// and must not be acted on until they are confirmed.
type Plan struct {
	Assignments []Assignment
	Reason      domain.NeedsReason
	Notes       []string
}

// Warning is a non-fatal result of planning, recorded in the log or shown in
// the interface. A warning never blocks the pipeline.
type Warning struct {
	Title   string
	Message string
}

// Movie plans a movie disc: the longest title of the chosen angle is the main
// feature and every other title is ignored. The plan is resolved only when the
// disc confirms the metadata: the longest title must dominate the second
// longest and its duration must be close to the runtime TMDB reports.
// Otherwise the plan is a suggestion and the disc waits for the operator.
//
// angle is the angle to plan for and zero means the first one. The plan always
// covers every title of the disc, so the titles of the other angles come back
// as ignored.
func Movie(disc domain.DiscInfo, movie domain.Movie, cfg config.Config, angle int) (Plan, error) {
	if len(disc.Titles) == 0 {
		return Plan{}, fmt.Errorf("mapping: plan movie %q: the disc reported no titles", movie.Title)
	}
	if strings.TrimSpace(movie.Title) == "" {
		return Plan{}, fmt.Errorf("mapping: plan movie: the metadata has no title")
	}

	path, err := naming.MoviePath(cfg.MoviesRoot, movie)
	if err != nil {
		return Plan{}, fmt.Errorf("mapping: plan movie %q: %w", movie.Title, err)
	}

	ordered := sortedTitles(disc.Titles)
	// The main feature and the second longest are chosen within one angle, so
	// a second copy of the same film neither competes with it nor defeats the
	// dominance check. The plan still covers every title of the disc.
	preferred := withAngle(ordered, angle)
	main := longest(preferred)
	mainDuration, secondDuration := durations(preferred, main)

	plan := Plan{Assignments: make([]Assignment, 0, len(ordered))}
	for _, title := range ordered {
		assignment := Assignment{SourceFileName: title.SourceFileName, Role: domain.RoleIgnore}
		if title.SourceFileName == main {
			assignment.Role = domain.RoleMain
			assignment.OutPath = path
		}
		plan.Assignments = append(plan.Assignments, assignment)
	}

	if secondDuration > 0 && mainDuration*10 < secondDuration*13 {
		plan.Notes = append(plan.Notes, fmt.Sprintf(
			"the longest title is %s and the second longest is %s, so no title stands out as the main feature",
			mainDuration.Round(time.Second), secondDuration.Round(time.Second)))
	}
	if movie.Runtime <= 0 {
		plan.Notes = append(plan.Notes, "the metadata has no runtime, so the duration cannot confirm the main feature")
	} else if difference(mainDuration, movie.Runtime) > movie.Runtime/10 {
		plan.Notes = append(plan.Notes, fmt.Sprintf(
			"the longest title is %s but the metadata reports %s",
			mainDuration.Round(time.Second), movie.Runtime.Round(time.Second)))
	}

	if len(plan.Notes) == 0 {
		plan.Reason = domain.ReasonNone
	} else {
		plan.Reason = domain.ReasonMapping
	}
	return plan, nil
}

// TV plans a television disc. taken lists the episode numbers of this show
// and season that other discs have already assigned, so that a second disc of
// the same season continues with the episodes that are still free instead of
// mapping onto episodes that are already published.
//
// start is the episode number the operator says this disc starts at, and zero
// means no such hint. It is what makes a disc that is not the first of its
// season map correctly: without it the plan numbers the disc from the lowest
// free episode, which is wrong while the earlier discs are not known yet.
// Everything before start is out of reach, and the fallback numbering begins
// there. A start that lies on episodes another disc assigned is a conflict the
// plan reports rather than a window to shift.
//
// The candidates are the titles that are long enough after the play-alls and
// duplicates are removed, in the order the disc plays them: the play-all's
// order when the disc has one, source file name order otherwise. When the
// candidates fit one contiguous window of the free episodes in that order, the
// plan is resolved and carries the real episode numbers and titles: a disc
// plays its episodes in order, so the titles are compared with the episodes in
// order rather than each title with its closest episode. That is what lets a
// disc of equally long episodes map without a human. Otherwise the plan
// numbers the candidates in order after the highest assigned episode, or from
// start when the operator gave one, and waits for the operator.
func TV(disc domain.DiscInfo, show domain.Show, season domain.Season, cfg config.Config, angle int, taken []int, start int) (Plan, error) {
	if strings.TrimSpace(show.Name) == "" {
		return Plan{}, fmt.Errorf("mapping: plan season %d: the metadata has no show name", season.Number)
	}
	if season.Number < 0 {
		return Plan{}, fmt.Errorf("mapping: plan %q: season %d is not valid", show.Name, season.Number)
	}
	if start < 0 {
		return Plan{}, fmt.Errorf("mapping: plan %q: the starting episode %d is not valid", show.Name, start)
	}

	takenSet := make(map[int]bool, len(taken))
	highest := 0
	for _, number := range taken {
		if number <= 0 || takenSet[number] {
			continue
		}
		takenSet[number] = true
		if number > highest {
			highest = number
		}
	}

	candidates := episodeCandidates(disc.Titles, cfg.MinTitleSeconds, angle)

	// A start says which episode the first candidate becomes, so everything
	// before it is out of reach and the window is expected to begin there.
	// When the start lies on episodes another disc assigned, the plan names
	// the conflict instead of shifting the window over it, and the fallback
	// numbers the window the operator named so the conflict is visible.
	conflict := startConflict(season.Episodes, candidates, takenSet, start)
	after, base := highest, highest
	if start > 0 {
		after, base = start-1, start-1
		if len(conflict) == 0 && highest > base {
			base = highest
		}
	}

	available := make([]domain.Episode, 0, len(season.Episodes))
	for _, episode := range season.Episodes {
		if takenSet[episode.Number] {
			continue
		}
		if start > 0 && episode.Number < start {
			continue
		}
		available = append(available, episode)
	}
	sort.SliceStable(available, func(i, j int) bool {
		return available[i].Number < available[j].Number
	})

	matched, complete := matchEpisodes(candidates, available, after)
	if len(conflict) > 0 {
		complete = false
	}

	plan := Plan{Assignments: make([]Assignment, 0, len(disc.Titles))}
	byName := make(map[string]Assignment, len(candidates))

	number := base
	for _, title := range candidates {
		episode, ok := matched[title.SourceFileName]
		if complete && ok {
			number = episode.Number
		} else {
			number++
			episode = domain.Episode{Number: number}
			if stored := episodeAt(season.Episodes, number); stored != nil {
				episode.Title = stored.Title
			}
		}

		path, err := naming.EpisodePath(cfg.TVRoot, show, episode, season.Number)
		if err != nil {
			return Plan{}, fmt.Errorf("mapping: plan %q season %d: %w", show.Name, season.Number, err)
		}
		byName[title.SourceFileName] = Assignment{
			SourceFileName: title.SourceFileName,
			Role:           domain.RoleEpisode,
			Episode:        episode.Number,
			EpisodeTitle:   episode.Title,
			OutPath:        path,
		}
	}

	for _, title := range sortedTitles(disc.Titles) {
		if assignment, ok := byName[title.SourceFileName]; ok {
			plan.Assignments = append(plan.Assignments, assignment)
			continue
		}
		plan.Assignments = append(plan.Assignments, Assignment{
			SourceFileName: title.SourceFileName,
			Role:           domain.RoleIgnore,
		})
	}

	if !complete {
		plan.Reason = domain.ReasonMapping
		switch {
		case len(season.Episodes) == 0:
			plan.Notes = append(plan.Notes, "the metadata has no episode list for this season")
		case start > 0 && !hasEpisodeFrom(season.Episodes, start):
			plan.Notes = append(plan.Notes, fmt.Sprintf(
				"season %d has no episode %d or later", season.Number, start))
		case len(conflict) > 0:
			plan.Notes = append(plan.Notes, takenNote(conflict, season.Number))
		case len(available) == 0:
			plan.Notes = append(plan.Notes, fmt.Sprintf(
				"every episode of season %d is already assigned to another disc", season.Number))
		case len(candidates) == 0:
			plan.Notes = append(plan.Notes, "the disc has no title long enough to be an episode")
		case len(candidates) > len(available):
			plan.Notes = append(plan.Notes, fmt.Sprintf(
				"the disc has %d titles but season %d has only %d episodes left",
				len(candidates), season.Number, len(available)))
		default:
			plan.Notes = append(plan.Notes, "the title durations do not match the episode runtimes")
		}
		return plan, nil
	}

	plan.Reason = domain.ReasonNone
	return plan, nil
}

// startConflict lists the episodes another disc assigned inside the window the
// operator says this disc starts at. The window is as long as the candidate
// list, because that is what the disc would claim. A start of zero makes no
// claim, and a disc with no candidates claims no episodes.
func startConflict(episodes []domain.Episode, candidates []domain.TitleInfo, taken map[int]bool, start int) []int {
	if start <= 0 || len(candidates) == 0 {
		return nil
	}
	end := start + len(candidates)
	var conflict []int
	for _, episode := range episodes {
		if episode.Number >= start && episode.Number < end && taken[episode.Number] {
			conflict = append(conflict, episode.Number)
		}
	}
	return conflict
}

// hasEpisodeFrom reports whether the season has an episode at or after start.
func hasEpisodeFrom(episodes []domain.Episode, start int) bool {
	for _, episode := range episodes {
		if episode.Number >= start {
			return true
		}
	}
	return false
}

// takenNote names the episodes of the start window that another disc already
// assigned.
func takenNote(numbers []int, season int) string {
	if len(numbers) == 1 {
		return fmt.Sprintf("episode %d of season %d is already assigned to another disc", numbers[0], season)
	}
	return fmt.Sprintf("episodes %s of season %d are already assigned to another disc",
		joinNumbers(numbers), season)
}

// joinNumbers formats episode numbers for a note.
func joinNumbers(numbers []int) string {
	parts := make([]string, len(numbers))
	for i, number := range numbers {
		parts[i] = strconv.Itoa(number)
	}
	return strings.Join(parts, ", ")
}

// episodeCandidates returns the titles that can be an episode: the titles that
// are long enough, without the play-alls and without duplicates.
//
// The order is the order the disc plays them in. When the disc has a play-all,
// that order comes from the play-all's segment map, and the titles it does not
// contain are left out: they are extras, and the play-all is the disc saying
// what an episode is. Without a play-all the titles are numbered in source
// file name order, which is an authoring artifact and only a guess.
//
// angle selects the angle to number, and zero means the first one.
func episodeCandidates(titles []domain.TitleInfo, minSeconds int, angle int) []domain.TitleInfo {
	long := rippable(titles, minSeconds, angle)
	if playAll, ok := findPlayAll(long); ok {
		return playAll.Episodes
	}

	kept := make([]domain.TitleInfo, 0, len(long))
	for _, title := range long {
		if isPlayAll(title, long) {
			continue
		}
		if isDuplicate(title, kept) {
			continue
		}
		kept = append(kept, title)
	}
	return kept
}

// matchEpisodes pairs the candidates with the free episodes of the season and
// reports whether the pairing is complete and unambiguous.
//
// The disc's titles are compared with a contiguous window of the free
// episodes in order, because a disc plays its episodes in order. A window
// that starts right after the highest assigned episode wins a tie: discs are
// usually handled in the order of the set. When several windows fit and none
// continues the set, the disc waits rather than guessing which episodes it
// holds. When no window fits, each title is paired with its closest free
// episode, so a disc whose titles are not contiguous still maps.
func matchEpisodes(candidates []domain.TitleInfo, available []domain.Episode, after int) (map[string]domain.Episode, bool) {
	none := map[string]domain.Episode{}
	if len(candidates) == 0 || len(available) < len(candidates) {
		return none, false
	}

	var fits []int
	for start := 0; start+len(candidates) <= len(available); start++ {
		if windowFits(candidates, available[start:start+len(candidates)]) {
			fits = append(fits, start)
		}
	}

	switch len(fits) {
	case 1:
		return pairEpisodes(candidates, available[fits[0]:fits[0]+len(candidates)]), true
	case 0:
		return matchEpisodesByRuntime(candidates, available)
	default:
		for _, start := range fits {
			if available[start].Number == after+1 {
				return pairEpisodes(candidates, available[start:start+len(candidates)]), true
			}
		}
		return none, false
	}
}

// windowFits reports whether every candidate fits the episode at the same
// position. A runtime of zero fits nothing, because it would otherwise fit
// every title.
func windowFits(candidates []domain.TitleInfo, episodes []domain.Episode) bool {
	for i, candidate := range candidates {
		episode := episodes[i]
		if episode.Runtime <= 0 {
			return false
		}
		if difference(candidate.Duration, episode.Runtime) > episodeTolerance(episode.Runtime) {
			return false
		}
	}
	return true
}

// pairEpisodes pairs candidates with episodes at the same position.
func pairEpisodes(candidates []domain.TitleInfo, episodes []domain.Episode) map[string]domain.Episode {
	matched := make(map[string]domain.Episode, len(candidates))
	for i, candidate := range candidates {
		matched[candidate.SourceFileName] = episodes[i]
	}
	return matched
}

// matchEpisodesByRuntime pairs each candidate with the closest episode. It
// reports the pairings and whether every candidate matched exactly one episode
// and no episode matched twice. It is the fallback for a disc whose titles are
// not a contiguous run of the season.
func matchEpisodesByRuntime(candidates []domain.TitleInfo, episodes []domain.Episode) (map[string]domain.Episode, bool) {
	matched := make(map[string]domain.Episode, len(candidates))
	if len(candidates) == 0 || len(episodes) == 0 {
		return matched, false
	}

	used := make(map[int]bool, len(candidates))
	for _, candidate := range candidates {
		var (
			best      *domain.Episode
			bestDiff  time.Duration
			ambiguous bool
		)
		for i := range episodes {
			episode := &episodes[i]
			if episode.Runtime <= 0 {
				continue
			}
			diff := difference(candidate.Duration, episode.Runtime)
			if diff > episodeTolerance(episode.Runtime) {
				continue
			}
			switch {
			case best == nil || diff < bestDiff:
				best, bestDiff, ambiguous = episode, diff, false
			case diff == bestDiff:
				// Two episodes fit the title equally well; a guess would be
				// as likely wrong as right, so the plan waits.
				ambiguous = true
			}
		}
		if best == nil || ambiguous {
			return matched, false
		}
		if used[best.Number] {
			return matched, false
		}
		used[best.Number] = true
		matched[candidate.SourceFileName] = *best
	}
	return matched, true
}

// episodeTolerance is the allowance for a runtime comparison: three minutes
// or eight percent, whichever is larger.
func episodeTolerance(runtime time.Duration) time.Duration {
	tolerance := time.Duration(math.Round(float64(runtime) * 0.08))
	if constant := 3 * time.Minute; tolerance < constant {
		tolerance = constant
	}
	return tolerance
}

// durations returns the duration of the title with the given source file name
// and the next longest duration among the other titles.
func durations(titles []domain.TitleInfo, main string) (mainDuration, secondDuration time.Duration) {
	for _, title := range titles {
		if title.SourceFileName == main {
			mainDuration = title.Duration
			continue
		}
		if title.Duration > secondDuration {
			secondDuration = title.Duration
		}
	}
	return mainDuration, secondDuration
}

// difference returns the absolute difference between two durations.
func difference(a, b time.Duration) time.Duration {
	if a > b {
		return a - b
	}
	return b - a
}

// episodeAt returns the episode with one number, or nil when the season has
// no such episode.
func episodeAt(episodes []domain.Episode, number int) *domain.Episode {
	for i := range episodes {
		if episodes[i].Number == number {
			return &episodes[i]
		}
	}
	return nil
}

// StreamSelection decides, per track of one title, whether the MakeMKV
// selection rule keeps it.
//
// The rule is generated from the configuration, so the operator never chooses
// streams: a language the disc does not carry is simply not selected, and the
// rip proceeds with what the disc has. A title whose rule keeps no audio track
// at all is the one case that cannot proceed, because every encoded file must
// carry audio; it returns ReasonStreamSelection so the disc waits in review
// while the operator corrects the language list.
func StreamSelection(tracks []domain.Track, cfg config.Config) (kept []bool, reason domain.NeedsReason) {
	rule := selection.New(cfg.AudioLangs, cfg.SubtitleLangs)

	kept = make([]bool, len(tracks))
	audio := 0
	for i, track := range tracks {
		kept[i] = rule.Keeps(track)
		if kept[i] && track.Kind == domain.TrackAudio {
			audio++
		}
	}

	if audio == 0 {
		return kept, domain.ReasonStreamSelection
	}
	return kept, domain.ReasonNone
}

// Audio builds the audio tracks of one encode. For each kept language and
// each configured target it picks the best source track: a track whose
// channel count matches the target, otherwise the track with the most
// channels, preferring a lossless track on a tie.
//
// Only one output track is the default: the default target of the first
// language in langs that the ripped file carries. The same target in the other
// languages is copied without the default flag, because a file with two
// default audio tracks leaves the player no rule for which one to play. When
// the preferred language is missing from the rip, the next one takes its
// place.
func Audio(media domain.Media, langs []string, targets []config.AudioTarget) ([]ffmpeg.AudioTrack, []Warning, error) {
	if len(langs) == 0 {
		return nil, nil, fmt.Errorf("mapping: no audio languages are configured")
	}
	if len(targets) == 0 {
		return nil, nil, fmt.Errorf("mapping: no audio targets are configured")
	}

	sources := media.TracksOf(domain.TrackAudio)
	var tracks []ffmpeg.AudioTrack
	var warnings []Warning

	seen := make(map[string]bool, len(langs))
	preferred := true
	for _, code := range langs {
		language := lang.Canonical(code)
		if language == "" || seen[language] {
			continue
		}
		seen[language] = true

		var candidates []int
		for i, track := range sources {
			if lang.Canonical(track.Language) == language {
				candidates = append(candidates, i)
			}
		}
		if len(candidates) == 0 {
			warnings = append(warnings, Warning{
				Title:   language,
				Message: fmt.Sprintf("the ripped file has no %s audio track", language),
			})
			continue
		}

		for _, target := range targets {
			source := chooseAudioTrack(sources, candidates, target.Channels)
			channels := target.Channels
			if got := sources[source].Channels; got > 0 && got < channels {
				// Channels are never invented: a stereo source is not upmixed
				// into a surround track, it is kept at its own layout.
				channels = got
				warnings = append(warnings, Warning{
					Title: language,
					Message: fmt.Sprintf(
						"the %s source has %d channels but the target asks for %d; it is encoded at its own layout",
						language, got, target.Channels),
				})
			}

			tracks = append(tracks, ffmpeg.AudioTrack{
				Source:   source,
				Codec:    target.Codec,
				Channels: channels,
				Bitrate:  target.Bitrate,
				Language: language,
				Title:    target.Title,
				Default:  target.Default && preferred,
			})
		}
		preferred = false
	}

	// Every encoded file must carry audio. A configuration whose languages
	// do not cover the ripped file is a mistake that must be visible, not a
	// silent file without sound.
	if len(tracks) == 0 {
		return nil, warnings, fmt.Errorf("mapping: none of the languages %s has an audio track",
			strings.Join(langs, ", "))
	}
	return tracks, warnings, nil
}

// chooseAudioTrack picks the best source track for one target channel count.
// A track whose channel count equals the target's wins, because a native mix
// is generally better than a downmix. Otherwise the track with the most
// channels is taken, and a lossless track wins a tie.
func chooseAudioTrack(sources []domain.Track, candidates []int, channels int) int {
	best := candidates[0]
	bestExact := sources[best].Channels == channels
	for _, i := range candidates[1:] {
		track := sources[i]
		current := sources[best]
		exact := track.Channels == channels
		switch {
		case exact != bestExact:
			if exact {
				best, bestExact = i, true
			}
		case track.Channels != current.Channels:
			if track.Channels > current.Channels {
				best = i
			}
		case track.Lossless && !current.Lossless:
			best = i
		}
	}
	return best
}

// Split computes the trim ranges for a play-all title that is cut into
// episodes at chapter boundaries. Splitting is not implemented yet: the
// endpoints that would use it answer 501, so this reports that instead of
// guessing boundaries.
func Split(chapters []domain.Chapter, episodes int) ([]domain.Trim, error) {
	return nil, fmt.Errorf("mapping: split title into %d episodes is not implemented", episodes)
}
