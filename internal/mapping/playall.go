package mapping

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"hanstheripper/internal/domain"
)

// PlayAll is a title that plays several other titles of the same disc one
// after another. A television disc offers one as "play all", and it is the
// most reliable statement a disc makes about its own structure.
type PlayAll struct {
	// SourceFileName is the play-all title.
	SourceFileName string
	// Episodes are the titles the play-all contains, in the order it plays
	// them.
	Episodes []domain.TitleInfo
}

// FindPlayAll reports the play-all of a disc, if it has one. minSeconds is the
// minimum length the rest of the pipeline uses, so a title too short to be an
// episode is never part of a play-all either.
//
// The test is exact: the play-all's segments must be the concatenation of the
// segments of two or more other rippable titles, each used once, and the
// titles' durations must add up to the play-all's duration. Exactness has two
// consequences that a subset test does not have. The order of the episodes
// comes from the disc instead of from playlist or PGC numbering, which is only
// an authoring artifact. And a title that merely shares a segment with another
// one is not mistaken for a play-all: on a disc with branching, two episodes
// can differ in a single segment, and the shorter of them is not a play-all of
// the longer.
//
// A disc that carries no segment maps, or whose play-all references a segment
// that no single title has, gets no answer here. The callers keep the subset
// test for dropping such a play-all, but they have to number the titles in
// source file name order.
//
// The play-all is searched among the titles of the first angle, which is the
// angle a player shows; each angle has its own play-all in any case.
func FindPlayAll(titles []domain.TitleInfo, minSeconds int) (PlayAll, bool) {
	return findPlayAll(rippable(titles, minSeconds, 0))
}

// findPlayAll looks for a play-all among the titles that are already filtered
// by length.
func findPlayAll(pool []domain.TitleInfo) (PlayAll, bool) {
	// A play-all is one title plus at least two titles it plays.
	if len(pool) < 3 {
		return PlayAll{}, false
	}

	var (
		best       PlayAll
		bestLength time.Duration
	)
	for _, candidate := range pool {
		sequence := segmentSequence(candidate)
		if len(sequence) < 2 {
			continue
		}
		others := make([]domain.TitleInfo, 0, len(pool)-1)
		for _, title := range pool {
			if title.SourceFileName == candidate.SourceFileName {
				continue
			}
			others = append(others, title)
		}
		episodes, ok := tile(sequence, candidate.Duration, others)
		if !ok {
			continue
		}

		// The tiling with the most episodes wins, because the play-all is the
		// coarsest title of the disc and its parts are the finest. Ties go to
		// the longer play-all and then to the lower source file name, so the
		// answer does not depend on MakeMKV's title order.
		switch {
		case best.SourceFileName == "":
		case len(episodes) > len(best.Episodes):
		case len(episodes) < len(best.Episodes):
			continue
		case candidate.Duration > bestLength:
		case candidate.Duration < bestLength:
			continue
		case candidate.SourceFileName >= best.SourceFileName:
			continue
		}
		best = PlayAll{SourceFileName: candidate.SourceFileName, Episodes: episodes}
		bestLength = candidate.Duration
	}
	if best.SourceFileName == "" {
		return PlayAll{}, false
	}
	return best, true
}

// tileBudget bounds the search for a tiling. A truncated search can only lose
// a play-all, never invent one, and a disc whose titles share a long prefix
// makes the search wander; the budget keeps one malformed report from stalling
// a scan.
const tileBudget = 20000

// tile returns the titles whose segments tile target exactly, in target order,
// or false when no set of titles does. Each title is used at most once.
//
// A tiling is only accepted when its durations add up to total. The parts are
// the same segments as the whole, so their durations have to add up to the
// whole's duration, and that check rejects a tiling built from segment numbers
// that only look alike. On a DVD the segment map is a list of cells within a
// title set, so two title sets can use the same cell numbers for different
// content.
func tile(target []string, total time.Duration, pool []domain.TitleInfo) ([]domain.TitleInfo, bool) {
	type block struct {
		title    domain.TitleInfo
		segments []string
	}

	blocks := make([]block, 0, len(pool))
	for _, title := range pool {
		segments := segmentSequence(title)
		if len(segments) == 0 || len(segments) >= len(target) {
			continue
		}
		blocks = append(blocks, block{title: title, segments: segments})
	}
	// Longest first, so the search meets the coarse tilings before the fine
	// ones. The coarse ones are the ones that tend to fail the duration check.
	sort.SliceStable(blocks, func(i, j int) bool {
		return len(blocks[i].segments) > len(blocks[j].segments)
	})

	// The durations of the parts are rounded to the second per title, so a
	// tiling may add up to a little less or more than the whole. A tiling with
	// more parts than there are segments cannot exist, so this bound never
	// cuts off a tiling the exact check below would accept.
	slack := time.Duration(len(target)+2) * time.Second

	var (
		used   = make([]bool, len(blocks))
		picks  = make([]int, 0, len(blocks))
		best   []int
		budget = tileBudget
	)

	var walk func(position int, elapsed time.Duration)
	walk = func(position int, elapsed time.Duration) {
		if budget <= 0 {
			return
		}
		if position == len(target) {
			// Only a tiling whose durations add up is a candidate. Checking it
			// here rather than on the best tiling afterwards keeps a coarse
			// tiling that happens to be found first from hiding a finer one.
			if difference(elapsed, total) > time.Duration(len(picks)+2)*time.Second {
				return
			}
			if len(picks) > len(best) {
				best = append([]int(nil), picks...)
			}
			return
		}
		if elapsed-total > slack {
			return
		}
		for i := range blocks {
			budget--
			if budget <= 0 {
				return
			}
			if used[i] || !hasPrefix(target[position:], blocks[i].segments) {
				continue
			}
			used[i] = true
			picks = append(picks, i)
			walk(position+len(blocks[i].segments), elapsed+blocks[i].title.Duration)
			picks = picks[:len(picks)-1]
			used[i] = false
		}
	}
	walk(0, 0)

	if len(best) < 2 {
		return nil, false
	}

	episodes := make([]domain.TitleInfo, 0, len(best))
	for _, i := range best {
		episodes = append(episodes, blocks[i].title)
	}
	return episodes, true
}

// hasPrefix reports whether sequence starts with prefix.
func hasPrefix(sequence, prefix []string) bool {
	if len(prefix) > len(sequence) {
		return false
	}
	for i, segment := range prefix {
		if sequence[i] != segment {
			return false
		}
	}
	return true
}

// rippable returns the titles that can be an episode or a main feature, in
// source file name order: long enough, and part of the chosen angle.
func rippable(titles []domain.TitleInfo, minSeconds int, angle int) []domain.TitleInfo {
	minimum := int64(0)
	if minSeconds > 0 {
		minimum = int64(minSeconds) * 1000
	}

	ordered := sortedTitles(withAngle(titles, angle))
	long := make([]domain.TitleInfo, 0, len(ordered))
	for _, title := range ordered {
		if title.Duration.Milliseconds() < minimum {
			continue
		}
		long = append(long, title)
	}
	return long
}

// maxCellSpan is the largest DVD cell range that is expanded. A longer range
// is treated as one segment name, because a malformed report must not turn
// into a long sequence.
const maxCellSpan = 4096

// segmentSequence returns the segments a title references, in the order it
// references them, with a DVD cell range such as "1-5" expanded into the cells
// it covers. The order and the repeats matter: a play-all repeats a segment
// that several episodes share, and a set would hide both.
func segmentSequence(title domain.TitleInfo) []string {
	if len(title.SegmentMap) == 0 {
		return nil
	}

	sequence := make([]string, 0, len(title.SegmentMap))
	for _, segment := range title.SegmentMap {
		if segment = strings.TrimSpace(segment); segment == "" {
			continue
		}
		first, last, ok := cellRange(segment)
		if !ok {
			sequence = append(sequence, segment)
			continue
		}
		for cell := first; cell <= last; cell++ {
			sequence = append(sequence, strconv.Itoa(cell))
		}
	}
	return sequence
}

// cellRange reports whether segment names a DVD cell range such as "1-5" and
// returns its bounds. A Blu-ray segment is a file name and never takes this
// form.
func cellRange(segment string) (int, int, bool) {
	first, last, ok := strings.Cut(segment, "-")
	if !ok {
		return 0, 0, false
	}
	start, err := strconv.Atoi(strings.TrimSpace(first))
	if err != nil {
		return 0, 0, false
	}
	end, err := strconv.Atoi(strings.TrimSpace(last))
	if err != nil || start < 0 || end < start || end-start > maxCellSpan {
		return 0, 0, false
	}
	return start, end, true
}
