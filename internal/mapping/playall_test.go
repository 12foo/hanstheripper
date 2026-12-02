package mapping

import (
	"slices"
	"testing"

	"hanstheripper/internal/domain"
)

// names returns the source file names of the episodes of a play-all.
func names(playAll PlayAll) []string {
	out := make([]string, 0, len(playAll.Episodes))
	for _, episode := range playAll.Episodes {
		out = append(out, episode.SourceFileName)
	}
	return out
}

// The play-all is the disc saying which titles are episodes and in what
// order. The source file name order here is deliberately wrong, because that
// order is what the fallback uses and what the play-all is meant to replace.
func TestFindPlayAllOrdersEpisodesByThePlayAll(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C1", 20, "3", "4"),
		title("C2", 21, "1", "2"),
		title("C9", 41, "1", "2", "3", "4"),
	}}

	playAll, ok := FindPlayAll(disc.Titles, 600)
	if !ok {
		t.Fatal("the play-all was not found")
	}
	if playAll.SourceFileName != "C9" {
		t.Errorf("play-all = %q, want C9", playAll.SourceFileName)
	}
	if want := []string{"C2", "C1"}; !slices.Equal(names(playAll), want) {
		t.Errorf("episodes = %v, want %v", names(playAll), want)
	}
}

// A segment that several episodes share appears once per episode in the
// play-all. A set would collapse those repeats and lose the boundary between
// the episodes.
func TestFindPlayAllKeepsRepeatedSegments(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C1", 20, "9", "1"),
		title("C2", 20, "9", "2"),
		title("C9", 40, "9", "1", "9", "2"),
	}}

	playAll, ok := FindPlayAll(disc.Titles, 600)
	if !ok {
		t.Fatal("the play-all was not found")
	}
	if want := []string{"C1", "C2"}; !slices.Equal(names(playAll), want) {
		t.Errorf("episodes = %v, want %v", names(playAll), want)
	}
}

// A coarse tiling is found before a fine one because the search starts with
// the longest segments. It must not hide the finer tiling, which is the one
// that names the episodes.
func TestFindPlayAllPrefersTheFinestTiling(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("A1", 40, "1", "2", "3", "4"), // half of the play-all
		title("C1", 20, "1", "2"),
		title("C2", 20, "3", "4"),
		title("C3", 20, "5", "6"),
		title("C9", 60, "1", "2", "3", "4", "5", "6"),
	}}

	playAll, ok := FindPlayAll(disc.Titles, 600)
	if !ok {
		t.Fatal("the play-all was not found")
	}
	if want := []string{"C1", "C2", "C3"}; !slices.Equal(names(playAll), want) {
		t.Errorf("episodes = %v, want %v", names(playAll), want)
	}
}

// On a DVD the segment map is a list of cell numbers within a title set, so
// two title sets can use the same numbers for different content. The durations
// are what tells them apart.
func TestFindPlayAllNeedsTheDurationsToAddUp(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C1", 50, "1", "2"),
		title("C2", 20, "3", "4"),
		title("C9", 100, "1", "2", "3", "4"),
	}}

	if playAll, ok := FindPlayAll(disc.Titles, 600); ok {
		t.Errorf("the titles do not add up to the play-all, but %v was returned", names(playAll))
	}
}

// A DVD reports a run of cells as a range. The same content is sometimes
// reported as the cells themselves.
func TestFindPlayAllExpandsCellRanges(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C1", 20, "1-2"),
		title("C2", 21, "3", "4"),
		title("C9", 41, "1-4"),
	}}

	playAll, ok := FindPlayAll(disc.Titles, 600)
	if !ok {
		t.Fatal("the play-all was not found")
	}
	if want := []string{"C1", "C2"}; !slices.Equal(names(playAll), want) {
		t.Errorf("episodes = %v, want %v", names(playAll), want)
	}
}

// A bonus feature can be longer than an episode. The play-all is still the
// title to find, and the bonus is not one of its parts.
func TestFindPlayAllIgnoresALongExtra(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("BONUS", 70, "20", "21", "22", "23"),
		title("C1", 20, "1", "2"),
		title("C2", 20, "3", "4"),
		title("C9", 40, "1", "2", "3", "4"),
	}}

	playAll, ok := FindPlayAll(disc.Titles, 600)
	if !ok {
		t.Fatal("the play-all was not found")
	}
	if want := []string{"C1", "C2"}; !slices.Equal(names(playAll), want) {
		t.Errorf("episodes = %v, want %v", names(playAll), want)
	}
}

func TestFindPlayAllIgnoresShortTitles(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C1", 20, "1", "2"),
		title("C2", 20, "3", "4"),
		title("TRAILER", 5, "5"),
		title("C9", 40, "1", "2", "3", "4", "5"),
	}}

	// The trailer is part of the play-all, so the two cannot be matched
	// exactly, and the shorter titles are not candidates anyway.
	if playAll, ok := FindPlayAll(disc.Titles, 600); ok {
		t.Errorf("the trailer is not rippable, but %v was returned", names(playAll))
	}
}

// A two-angle disc carries every program twice. Only the first angle is what
// a player shows, so the play-all of the first angle has to win even though
// the second angle tiles just as well.
func TestFindPlayAllIgnoresTheSecondAngle(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		angledTitle("C1#1", 40, 1, "1", "2", "3", "4"),
		angledTitle("C1#2", 40, 2, "1", "2", "3", "4"),
		angledTitle("D1#1", 20, 1, "1", "2"),
		angledTitle("D1#2", 20, 2, "1", "2"),
		angledTitle("D2#1", 20, 1, "3", "4"),
		angledTitle("D2#2", 20, 2, "3", "4"),
	}}

	playAll, ok := FindPlayAll(disc.Titles, 600)
	if !ok {
		t.Fatal("the play-all was not found")
	}
	if playAll.SourceFileName != "C1#1" {
		t.Errorf("play-all = %q, want the first angle C1#1", playAll.SourceFileName)
	}
	if want := []string{"D1#1", "D2#1"}; !slices.Equal(names(playAll), want) {
		t.Errorf("episodes = %v, want %v", names(playAll), want)
	}
}

func TestFindPlayAllWithoutSegmentMaps(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C1", 20),
		title("C2", 20),
		title("C9", 40),
	}}

	if playAll, ok := FindPlayAll(disc.Titles, 600); ok {
		t.Errorf("titles without a segment map cannot tile, but %v was returned", names(playAll))
	}
}

// A disc whose only play-all is a duplicate of one of its parts is not a
// television disc.
func TestFindPlayAllNeedsTwoParts(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		title("C1", 40, "1", "2"),
		title("C2", 40, "1", "2"),
		title("C3", 40, "1", "2"),
	}}

	if playAll, ok := FindPlayAll(disc.Titles, 600); ok {
		t.Errorf("a play-all needs two parts, but %v was returned", names(playAll))
	}
}
