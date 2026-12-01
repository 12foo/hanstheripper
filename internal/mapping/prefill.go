package mapping

import (
	"sort"
	"strings"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
)

// Prefill returns the decision the pipeline suggests for one disc of a given
// kind. It is a suggestion only: the operator can change every part of it, and
// the reasons below exist for the interface to explain what it proposes.
//
// For a movie the longest title is the main feature and everything else is
// ignored. For a television disc the titles that are long enough are numbered
// in source file name order, after the play-alls and duplicates are dropped:
//
//   - A play-all is a title whose segment set is a strict superset of another
//     title's segment set. It contains several episodes in sequence and is
//     never published.
//   - Duplicates are titles with identical segment sets. The first one in
//     source file name order is kept.
//
// Nothing here reads a segment map that a scan did not record. A disc whose
// report carries no segment maps for a title gets no play-all or duplicate
// elimination for that title, because an empty map would look like a subset of
// everything.
//
// Season numbering starts at one in this suggestion. The automatic mapping
// continues the numbering from the episode list and the episodes already
// assigned to the show and season, which is why the form shows the numbers
// rather than applying them silently.
func Prefill(disc domain.DiscInfo, kind domain.Kind, cfg config.Config) Decision {
	decision := Decision{Kind: kind}
	if kind == domain.KindTV {
		decision.Season = 1
	}

	ordered := sortedTitles(disc.Titles)
	decision.Titles = make([]TitleDecision, 0, len(ordered))

	switch kind {
	case domain.KindMovie:
		main := longest(ordered)
		for _, title := range ordered {
			role := domain.RoleIgnore
			if title.SourceFileName == main {
				role = domain.RoleMain
			}
			decision.Titles = append(decision.Titles, TitleDecision{
				SourceFileName: title.SourceFileName,
				Role:           role,
			})
		}

	case domain.KindTV:
		episodes := assignEpisodes(ordered, cfg.MinTitleSeconds)
		for _, title := range ordered {
			number := episodes[title.SourceFileName]
			role := domain.RoleIgnore
			if number > 0 {
				role = domain.RoleEpisode
			}
			decision.Titles = append(decision.Titles, TitleDecision{
				SourceFileName: title.SourceFileName,
				Role:           role,
				Episode:        number,
			})
		}
	}

	return decision
}

// assignEpisodes returns the episode number for every title that should become
// one, keyed by source file name. Titles that are not in the map are suggested
// as ignored.
func assignEpisodes(titles []domain.TitleInfo, minSeconds int) map[string]int {
	minimum := int64(0)
	if minSeconds > 0 {
		minimum = int64(minSeconds) * 1000
	}

	var candidates []domain.TitleInfo
	for _, title := range titles {
		if title.Duration.Milliseconds() < minimum {
			continue
		}
		candidates = append(candidates, title)
	}

	kept := make([]domain.TitleInfo, 0, len(candidates))
	for _, title := range candidates {
		if isPlayAll(title, candidates) {
			continue
		}
		if isDuplicate(title, kept) {
			continue
		}
		kept = append(kept, title)
	}

	numbers := make(map[string]int, len(kept))
	for i, title := range kept {
		numbers[title.SourceFileName] = i + 1
	}
	return numbers
}

// sortedTitles returns the titles ordered by source file name. That is the
// order the design uses for episode numbering, and it is stable for a disc
// because the source file name does not depend on the MakeMKV version.
func sortedTitles(titles []domain.TitleInfo) []domain.TitleInfo {
	ordered := make([]domain.TitleInfo, len(titles))
	copy(ordered, titles)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].SourceFileName < ordered[j].SourceFileName
	})
	return ordered
}

// longest returns the source file name of the longest title. Ties go to the
// first title in the given (source name) order, so the suggestion does not
// change between two scans of the same disc.
func longest(titles []domain.TitleInfo) string {
	var (
		best     string
		duration int64
	)
	for _, title := range titles {
		if title.Duration.Milliseconds() > duration {
			best = title.SourceFileName
			duration = title.Duration.Milliseconds()
		}
	}
	return best
}

// isPlayAll reports whether title contains every segment of another candidate
// and at least one more.
func isPlayAll(title domain.TitleInfo, candidates []domain.TitleInfo) bool {
	set := segmentSet(title)
	if len(set) == 0 {
		return false
	}
	for _, other := range candidates {
		if other.SourceFileName == title.SourceFileName {
			continue
		}
		subset := segmentSet(other)
		if len(subset) == 0 || len(subset) >= len(set) {
			continue
		}
		contained := true
		for segment := range subset {
			if _, ok := set[segment]; !ok {
				contained = false
				break
			}
		}
		if contained {
			return true
		}
	}
	return false
}

// isDuplicate reports whether a title earlier in the order already has the same
// segment set. A title without a segment map is never a duplicate: two empty
// maps say nothing about the content.
func isDuplicate(title domain.TitleInfo, kept []domain.TitleInfo) bool {
	key := segmentKey(title)
	if key == "" {
		return false
	}
	for _, other := range kept {
		if segmentKey(other) == key {
			return true
		}
	}
	return false
}

// segmentSet returns the segments a title references as a set.
func segmentSet(title domain.TitleInfo) map[string]struct{} {
	if len(title.SegmentMap) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(title.SegmentMap))
	for _, segment := range title.SegmentMap {
		if segment = strings.TrimSpace(segment); segment != "" {
			set[segment] = struct{}{}
		}
	}
	return set
}

// segmentKey returns a comparable form of the segment set, or an empty string
// when the title reports no segments.
func segmentKey(title domain.TitleInfo) string {
	set := segmentSet(title)
	if len(set) == 0 {
		return ""
	}
	segments := make([]string, 0, len(set))
	for segment := range set {
		segments = append(segments, segment)
	}
	sort.Strings(segments)
	return strings.Join(segments, ",")
}
