package mapping

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
)

func planConfig() config.Config {
	cfg := config.Default()
	cfg.MoviesRoot = "/library/movies"
	cfg.TVRoot = "/library/tv"
	cfg.MinTitleSeconds = 600
	return cfg
}

func TestMoviePlanConfirmsTheMainFeature(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "00001.mpls", Duration: 120 * time.Minute},
		{SourceFileName: "00002.mpls", Duration: 8 * time.Minute},
	}}
	movie := domain.Movie{TMDBID: 603, Title: "The Matrix", Year: 1999, Runtime: 121 * time.Minute}

	plan, err := Movie(disc, movie, planConfig(), 0)
	if err != nil {
		t.Fatalf("Movie: %v", err)
	}
	if plan.Reason != domain.ReasonNone {
		t.Fatalf("reason = %q, notes = %v", plan.Reason, plan.Notes)
	}
	if len(plan.Assignments) != 2 {
		t.Fatalf("got %d assignments", len(plan.Assignments))
	}
	if plan.Assignments[0].Role != domain.RoleMain {
		t.Errorf("first role = %q, want main", plan.Assignments[0].Role)
	}
	if !strings.HasSuffix(plan.Assignments[0].OutPath, "The Matrix (1999)/The Matrix (1999).mkv") {
		t.Errorf("out path = %q", plan.Assignments[0].OutPath)
	}
	if plan.Assignments[1].Role != domain.RoleIgnore {
		t.Errorf("second role = %q, want ignore", plan.Assignments[1].Role)
	}
}

func TestMoviePlanWaitsWhenTheRuntimeDoesNotFit(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "00001.mpls", Duration: 120 * time.Minute},
		{SourceFileName: "00002.mpls", Duration: 8 * time.Minute},
	}}
	movie := domain.Movie{TMDBID: 1, Title: "Something Else", Year: 1999, Runtime: 90 * time.Minute}

	plan, err := Movie(disc, movie, planConfig(), 0)
	if err != nil {
		t.Fatalf("Movie: %v", err)
	}
	if plan.Reason != domain.ReasonMapping {
		t.Fatalf("reason = %q, want mapping", plan.Reason)
	}
	if len(plan.Notes) == 0 {
		t.Error("the plan does not explain why it waits")
	}
}

func TestMoviePlanWaitsWhenNoTitleDominates(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "00001.mpls", Duration: 120 * time.Minute},
		{SourceFileName: "00002.mpls", Duration: 110 * time.Minute},
	}}
	movie := domain.Movie{TMDBID: 1, Title: "A Film", Year: 1999, Runtime: 120 * time.Minute}

	plan, err := Movie(disc, movie, planConfig(), 0)
	if err != nil {
		t.Fatalf("Movie: %v", err)
	}
	if plan.Reason != domain.ReasonMapping {
		t.Fatalf("reason = %q, want mapping", plan.Reason)
	}
}

func TestTVPlanMapsEpisodesByRuntime(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "00001.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"1"}},
		{SourceFileName: "00002.mpls", Duration: 44 * time.Minute, SegmentMap: []string{"2"}},
		// A play-all of both episodes, and an extra.
		{SourceFileName: "00003.mpls", Duration: 89 * time.Minute, SegmentMap: []string{"1", "2"}},
		{SourceFileName: "00004.mpls", Duration: 5 * time.Minute, SegmentMap: []string{"3"}},
	}}
	show := domain.Show{TMDBID: 1, Name: "A Show", Year: 2011}
	season := domain.Season{Number: 1, Episodes: []domain.Episode{
		{Number: 1, Title: "Pilot", Runtime: 45 * time.Minute},
		{Number: 2, Title: "Second", Runtime: 44 * time.Minute},
	}}

	plan, err := TV(disc, show, season, planConfig(), 0, nil, 0)
	if err != nil {
		t.Fatalf("TV: %v", err)
	}
	if plan.Reason != domain.ReasonNone {
		t.Fatalf("reason = %q, notes = %v", plan.Reason, plan.Notes)
	}

	byName := map[string]Assignment{}
	for _, assignment := range plan.Assignments {
		byName[assignment.SourceFileName] = assignment
	}
	if got := byName["00001.mpls"]; got.Role != domain.RoleEpisode || got.Episode != 1 || got.EpisodeTitle != "Pilot" {
		t.Errorf("00001 = %+v", got)
	}
	if got := byName["00002.mpls"]; got.Role != domain.RoleEpisode || got.Episode != 2 || got.EpisodeTitle != "Second" {
		t.Errorf("00002 = %+v", got)
	}
	if got := byName["00003.mpls"]; got.Role != domain.RoleIgnore {
		t.Errorf("the play-all was not ignored: %+v", got)
	}
	if got := byName["00004.mpls"]; got.Role != domain.RoleIgnore {
		t.Errorf("the short extra was not ignored: %+v", got)
	}
}

func TestTVPlanFallsBackToContinuingNumbers(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "00001.mpls", Duration: 30 * time.Minute},
		{SourceFileName: "00002.mpls", Duration: 31 * time.Minute},
	}}
	show := domain.Show{TMDBID: 1, Name: "A Show", Year: 2011}
	season := domain.Season{Number: 2, Episodes: []domain.Episode{
		{Number: 1, Title: "Pilot", Runtime: 45 * time.Minute},
		{Number: 2, Title: "Second", Runtime: 44 * time.Minute},
	}}

	plan, err := TV(disc, show, season, planConfig(), 0, []int{1, 2, 3, 4, 5}, 0)
	if err != nil {
		t.Fatalf("TV: %v", err)
	}
	if plan.Reason != domain.ReasonMapping {
		t.Fatalf("reason = %q, want mapping", plan.Reason)
	}
	if plan.Assignments[0].Episode != 6 || plan.Assignments[1].Episode != 7 {
		t.Errorf("episode numbers = %d, %d, want 6, 7",
			plan.Assignments[0].Episode, plan.Assignments[1].Episode)
	}
	if !strings.Contains(plan.Assignments[0].OutPath, "Season 02") {
		t.Errorf("out path = %q", plan.Assignments[0].OutPath)
	}
}

// TestTVPlanConfirmsEquallyLongEpisodesInOrder is the case that used to force
// manual mapping: two episodes of the same length cannot be told apart by
// runtime, but the disc plays them in order.
func TestTVPlanConfirmsEquallyLongEpisodesInOrder(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "C1", Duration: 55*time.Minute + 12*time.Second, SegmentMap: []string{"1"}},
		{SourceFileName: "C2", Duration: 55*time.Minute + 10*time.Second, SegmentMap: []string{"2"}},
	}}
	show := domain.Show{TMDBID: 1, Name: "A Show", Year: 2011}
	season := domain.Season{Number: 1, Episodes: []domain.Episode{
		{Number: 1, Title: "One", Runtime: 55 * time.Minute},
		{Number: 2, Title: "Two", Runtime: 55 * time.Minute},
	}}

	plan, err := TV(disc, show, season, planConfig(), 0, nil, 0)
	if err != nil {
		t.Fatalf("TV: %v", err)
	}
	if plan.Reason != domain.ReasonNone {
		t.Fatalf("reason = %q, notes = %v", plan.Reason, plan.Notes)
	}
	byName := map[string]Assignment{}
	for _, assignment := range plan.Assignments {
		byName[assignment.SourceFileName] = assignment
	}
	if got := byName["C1"]; got.Episode != 1 || got.EpisodeTitle != "One" {
		t.Errorf("C1 = %+v, want episode 1", got)
	}
	if got := byName["C2"]; got.Episode != 2 || got.EpisodeTitle != "Two" {
		t.Errorf("C2 = %+v, want episode 2", got)
	}
}

// TestTVPlanIgnoresTheSecondAngle covers a two-angle disc: every episode
// exists twice, and only the first angle is the copy a player shows. The plan
// maps the first angle and leaves the second as an ignored extra instead of
// numbering it as a second copy of the same episode.
func TestTVPlanIgnoresTheSecondAngle(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "D1#1", Angle: 1, Duration: 45 * time.Minute, SegmentMap: []string{"1", "2"}},
		{SourceFileName: "D1#2", Angle: 2, Duration: 45 * time.Minute, SegmentMap: []string{"1", "3"}},
		{SourceFileName: "D2#1", Angle: 1, Duration: 44 * time.Minute, SegmentMap: []string{"4", "5"}},
		{SourceFileName: "D2#2", Angle: 2, Duration: 44 * time.Minute, SegmentMap: []string{"4", "6"}},
	}}
	show := domain.Show{TMDBID: 1, Name: "A Show", Year: 2011}
	season := domain.Season{Number: 1, Episodes: []domain.Episode{
		{Number: 1, Title: "Pilot", Runtime: 45 * time.Minute},
		{Number: 2, Title: "Second", Runtime: 44 * time.Minute},
	}}

	plan, err := TV(disc, show, season, planConfig(), 0, nil, 0)
	if err != nil {
		t.Fatalf("TV: %v", err)
	}
	if plan.Reason != domain.ReasonNone {
		t.Fatalf("reason = %q, notes = %v", plan.Reason, plan.Notes)
	}

	byName := map[string]Assignment{}
	for _, assignment := range plan.Assignments {
		byName[assignment.SourceFileName] = assignment
	}
	if len(byName) != 4 {
		t.Errorf("the plan covers %d of 4 titles", len(byName))
	}
	if got := byName["D1#1"]; got.Episode != 1 || got.EpisodeTitle != "Pilot" {
		t.Errorf("D1#1 = %+v, want episode 1", got)
	}
	if got := byName["D2#1"]; got.Episode != 2 || got.EpisodeTitle != "Second" {
		t.Errorf("D2#1 = %+v, want episode 2", got)
	}
	for _, name := range []string{"D1#2", "D2#2"} {
		if got := byName[name]; got.Role != domain.RoleIgnore {
			t.Errorf("%s = %+v, want it ignored", name, got)
		}
	}
}

// TestMoviePlanCountsOnlyTheFirstAngle covers a film that a disc carries once
// per angle. The second angle is the same film, so it must not take the place
// of the second longest title and defeat the dominance check.
func TestMoviePlanCountsOnlyTheFirstAngle(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "M#1", Angle: 1, Duration: 120 * time.Minute},
		{SourceFileName: "M#2", Angle: 2, Duration: 120 * time.Minute},
		{SourceFileName: "A1", Duration: 5 * time.Minute},
	}}
	movie := domain.Movie{TMDBID: 603, Title: "The Matrix", Year: 1999, Runtime: 120 * time.Minute}

	plan, err := Movie(disc, movie, planConfig(), 0)
	if err != nil {
		t.Fatalf("Movie: %v", err)
	}
	if plan.Reason != domain.ReasonNone {
		t.Fatalf("reason = %q, notes = %v", plan.Reason, plan.Notes)
	}

	byName := map[string]Assignment{}
	for _, assignment := range plan.Assignments {
		byName[assignment.SourceFileName] = assignment
	}
	if len(byName) != 3 {
		t.Errorf("the plan covers %d of 3 titles", len(byName))
	}
	if got := byName["M#1"]; got.Role != domain.RoleMain {
		t.Errorf("M#1 = %+v, want the main feature", got)
	}
	if got := byName["M#2"]; got.Role != domain.RoleIgnore {
		t.Errorf("M#2 = %+v, want it ignored", got)
	}
}

// TestMoviePlanUsesTheChosenAngle covers the angle switch for a film: the main
// feature is the copy of the chosen angle.
func TestMoviePlanUsesTheChosenAngle(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "M#1", Angle: 1, Duration: 120 * time.Minute},
		{SourceFileName: "M#2", Angle: 2, Duration: 120 * time.Minute},
	}}
	movie := domain.Movie{TMDBID: 603, Title: "The Matrix", Year: 1999, Runtime: 120 * time.Minute}

	plan, err := Movie(disc, movie, planConfig(), 2)
	if err != nil {
		t.Fatalf("Movie: %v", err)
	}
	if plan.Reason != domain.ReasonNone {
		t.Fatalf("reason = %q, notes = %v", plan.Reason, plan.Notes)
	}

	byName := map[string]Assignment{}
	for _, assignment := range plan.Assignments {
		byName[assignment.SourceFileName] = assignment
	}
	if got := byName["M#2"]; got.Role != domain.RoleMain {
		t.Errorf("M#2 = %+v, want the main feature", got)
	}
	if got := byName["M#1"]; got.Role != domain.RoleIgnore {
		t.Errorf("M#1 = %+v, want it ignored", got)
	}
}

// TestTVPlanContinuesAfterTheEpisodesOfAnotherDisc covers the second disc of a
// season: it continues after the episodes the first disc assigned instead of
// mapping onto them again.
func TestTVPlanContinuesAfterTheEpisodesOfAnotherDisc(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "C1", Duration: 45 * time.Minute, SegmentMap: []string{"1"}},
		{SourceFileName: "C2", Duration: 44*time.Minute + 30*time.Second, SegmentMap: []string{"2"}},
	}}
	show := domain.Show{TMDBID: 1, Name: "A Show", Year: 2011}
	episodes := make([]domain.Episode, 0, 6)
	for number := 1; number <= 6; number++ {
		episodes = append(episodes, domain.Episode{Number: number, Runtime: 45 * time.Minute})
	}
	season := domain.Season{Number: 1, Episodes: episodes}

	plan, err := TV(disc, show, season, planConfig(), 0, []int{1, 2}, 0)
	if err != nil {
		t.Fatalf("TV: %v", err)
	}
	if plan.Reason != domain.ReasonNone {
		t.Fatalf("reason = %q, notes = %v", plan.Reason, plan.Notes)
	}
	byName := map[string]Assignment{}
	for _, assignment := range plan.Assignments {
		byName[assignment.SourceFileName] = assignment
	}
	if got := byName["C1"]; got.Episode != 3 {
		t.Errorf("C1 = %+v, want episode 3", got)
	}
	if got := byName["C2"]; got.Episode != 4 {
		t.Errorf("C2 = %+v, want episode 4", got)
	}
}

// TestTVPlanStartsAtTheEpisodeTheOperatorNames covers a disc that is not the
// first of its season. The operator sets the starting episode, and the plan
// uses it instead of numbering the disc from one.
func TestTVPlanStartsAtTheEpisodeTheOperatorNames(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "00001.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"1"}},
		{SourceFileName: "00002.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"2"}},
		{SourceFileName: "00003.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"3"}},
		{SourceFileName: "00004.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"4"}},
	}}
	show := domain.Show{TMDBID: 1, Name: "A Show", Year: 2011}
	episodes := make([]domain.Episode, 0, 12)
	for number := 1; number <= 12; number++ {
		episodes = append(episodes, domain.Episode{
			Number: number, Title: fmt.Sprintf("Episode %d", number), Runtime: 45 * time.Minute,
		})
	}
	season := domain.Season{Number: 1, Episodes: episodes}

	plan, err := TV(disc, show, season, planConfig(), 0, nil, 9)
	if err != nil {
		t.Fatalf("TV: %v", err)
	}
	if plan.Reason != domain.ReasonNone {
		t.Fatalf("reason = %q, notes = %v", plan.Reason, plan.Notes)
	}
	for i, assignment := range plan.Assignments {
		want := 9 + i
		if assignment.Episode != want || assignment.EpisodeTitle != fmt.Sprintf("Episode %d", want) {
			t.Errorf("%s = %+v, want episode %d", assignment.SourceFileName, assignment, want)
		}
	}
}

// TestTVPlanKeepsTheNamedStartWhenAnotherDiscIsAhead covers a set whose later
// disc was mapped first: the highest assigned episode is past the start, but
// the window still begins where the operator says it does.
func TestTVPlanKeepsTheNamedStartWhenAnotherDiscIsAhead(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "00001.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"1"}},
		{SourceFileName: "00002.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"2"}},
		{SourceFileName: "00003.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"3"}},
		{SourceFileName: "00004.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"4"}},
	}}
	show := domain.Show{TMDBID: 1, Name: "A Show", Year: 2011}
	episodes := make([]domain.Episode, 0, 20)
	for number := 1; number <= 20; number++ {
		episodes = append(episodes, domain.Episode{
			Number: number, Title: fmt.Sprintf("Episode %d", number), Runtime: 45 * time.Minute,
		})
	}
	season := domain.Season{Number: 1, Episodes: episodes}

	plan, err := TV(disc, show, season, planConfig(), 0, []int{17}, 9)
	if err != nil {
		t.Fatalf("TV: %v", err)
	}
	if plan.Reason != domain.ReasonNone {
		t.Fatalf("reason = %q, notes = %v", plan.Reason, plan.Notes)
	}
	for i, assignment := range plan.Assignments {
		want := 9 + i
		if assignment.Episode != want || assignment.EpisodeTitle != fmt.Sprintf("Episode %d", want) {
			t.Errorf("%s = %+v, want episode %d", assignment.SourceFileName, assignment, want)
		}
	}
}

// TestTVPlanStartsTheFallbackNumberingAtTheNamedEpisode keeps a start that the
// runtimes do not confirm: the plan waits, but it numbers from the start the
// operator named rather than from the highest assigned episode.
func TestTVPlanStartsTheFallbackNumberingAtTheNamedEpisode(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "00001.mpls", Duration: 30 * time.Minute},
		{SourceFileName: "00002.mpls", Duration: 31 * time.Minute},
	}}
	show := domain.Show{TMDBID: 1, Name: "A Show", Year: 2011}
	episodes := make([]domain.Episode, 0, 12)
	for number := 1; number <= 12; number++ {
		episodes = append(episodes, domain.Episode{
			Number: number, Title: fmt.Sprintf("Episode %d", number), Runtime: 45 * time.Minute,
		})
	}
	season := domain.Season{Number: 1, Episodes: episodes}

	plan, err := TV(disc, show, season, planConfig(), 0, nil, 9)
	if err != nil {
		t.Fatalf("TV: %v", err)
	}
	if plan.Reason != domain.ReasonMapping {
		t.Fatalf("reason = %q, want mapping", plan.Reason)
	}
	byName := map[string]Assignment{}
	for _, assignment := range plan.Assignments {
		byName[assignment.SourceFileName] = assignment
	}
	if got := byName["00001.mpls"]; got.Episode != 9 || got.EpisodeTitle != "Episode 9" {
		t.Errorf("00001 = %+v, want episode 9", got)
	}
	if got := byName["00002.mpls"]; got.Episode != 10 || got.EpisodeTitle != "Episode 10" {
		t.Errorf("00002 = %+v, want episode 10", got)
	}
}

// TestTVPlanWaitsWhenTheNamedStartIsTaken reports a start that lands on
// episodes another disc assigned instead of shifting the window over them.
func TestTVPlanWaitsWhenTheNamedStartIsTaken(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "00001.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"1"}},
		{SourceFileName: "00002.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"2"}},
		{SourceFileName: "00003.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"3"}},
		{SourceFileName: "00004.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"4"}},
	}}
	show := domain.Show{TMDBID: 1, Name: "A Show", Year: 2011}
	episodes := make([]domain.Episode, 0, 12)
	for number := 1; number <= 12; number++ {
		episodes = append(episodes, domain.Episode{Number: number, Runtime: 45 * time.Minute})
	}
	season := domain.Season{Number: 1, Episodes: episodes}

	plan, err := TV(disc, show, season, planConfig(), 0, []int{10}, 9)
	if err != nil {
		t.Fatalf("TV: %v", err)
	}
	if plan.Reason != domain.ReasonMapping {
		t.Fatalf("reason = %q, want mapping", plan.Reason)
	}
	if len(plan.Notes) == 0 || !strings.Contains(plan.Notes[0], "episode 10 of season 1") {
		t.Errorf("notes = %v, want the taken episode named", plan.Notes)
	}
}

// TestTVPlanDoesNotReuseEpisodesOfAnotherDisc keeps a second disc from claiming
// episodes that are already published, even when its titles would fit them.
func TestTVPlanDoesNotReuseEpisodesOfAnotherDisc(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "C1", Duration: 45 * time.Minute},
		{SourceFileName: "C2", Duration: 45 * time.Minute},
	}}
	show := domain.Show{TMDBID: 1, Name: "A Show", Year: 2011}
	season := domain.Season{Number: 1, Episodes: []domain.Episode{
		{Number: 1, Runtime: 45 * time.Minute},
		{Number: 2, Runtime: 45 * time.Minute},
	}}

	plan, err := TV(disc, show, season, planConfig(), 0, []int{1, 2}, 0)
	if err != nil {
		t.Fatalf("TV: %v", err)
	}
	if plan.Reason != domain.ReasonMapping {
		t.Fatalf("reason = %q, want mapping", plan.Reason)
	}
	if len(plan.Notes) == 0 || !strings.Contains(plan.Notes[0], "already assigned") {
		t.Errorf("notes = %v, want the completed season to be named", plan.Notes)
	}
	for _, assignment := range plan.Assignments {
		if assignment.Episode == 1 || assignment.Episode == 2 {
			t.Errorf("title %s was mapped onto a taken episode: %+v", assignment.SourceFileName, assignment)
		}
	}
}

// TestTVPlanWaitsWhenNoWindowContinuesTheSeason covers a disc that fits
// several windows and none of them is the next one: a guess would be as likely
// wrong as right, so the disc waits.
func TestTVPlanWaitsWhenNoWindowContinuesTheSeason(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "C1", Duration: 45 * time.Minute},
		{SourceFileName: "C2", Duration: 45 * time.Minute},
	}}
	show := domain.Show{TMDBID: 1, Name: "A Show", Year: 2011}
	episodes := make([]domain.Episode, 0, 6)
	for number := 1; number <= 6; number++ {
		episodes = append(episodes, domain.Episode{Number: number, Runtime: 45 * time.Minute})
	}
	season := domain.Season{Number: 1, Episodes: episodes}

	// Episode 6 is taken by another disc, so the next episode is 7, which the
	// season does not have.
	plan, err := TV(disc, show, season, planConfig(), 0, []int{6}, 0)
	if err != nil {
		t.Fatalf("TV: %v", err)
	}
	if plan.Reason != domain.ReasonMapping {
		t.Fatalf("reason = %q, want mapping", plan.Reason)
	}
}

// TestTVPlanFallsBackToTheClosestEpisodes covers a disc whose titles are not a
// contiguous run of a season.
func TestTVPlanFallsBackToTheClosestEpisodes(t *testing.T) {
	disc := domain.DiscInfo{Titles: []domain.TitleInfo{
		{SourceFileName: "C1", Duration: 50 * time.Minute},
		{SourceFileName: "C2", Duration: 60 * time.Minute},
	}}
	show := domain.Show{TMDBID: 1, Name: "A Show", Year: 2011}
	season := domain.Season{Number: 1, Episodes: []domain.Episode{
		{Number: 1, Title: "One", Runtime: 45 * time.Minute},
		{Number: 2, Title: "Two", Runtime: 50 * time.Minute},
		{Number: 3, Title: "Three", Runtime: 45 * time.Minute},
		{Number: 4, Title: "Four", Runtime: 45 * time.Minute},
		{Number: 5, Title: "Five", Runtime: 60 * time.Minute},
	}}

	plan, err := TV(disc, show, season, planConfig(), 0, nil, 0)
	if err != nil {
		t.Fatalf("TV: %v", err)
	}
	if plan.Reason != domain.ReasonNone {
		t.Fatalf("reason = %q, notes = %v", plan.Reason, plan.Notes)
	}
	byName := map[string]Assignment{}
	for _, assignment := range plan.Assignments {
		byName[assignment.SourceFileName] = assignment
	}
	if got := byName["C1"]; got.Episode != 2 || got.EpisodeTitle != "Two" {
		t.Errorf("C1 = %+v, want episode 2", got)
	}
	if got := byName["C2"]; got.Episode != 5 || got.EpisodeTitle != "Five" {
		t.Errorf("C2 = %+v, want episode 5", got)
	}
}
