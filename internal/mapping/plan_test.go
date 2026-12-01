package mapping

import (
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

	plan, err := Movie(disc, movie, planConfig())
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

	plan, err := Movie(disc, movie, planConfig())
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

	plan, err := Movie(disc, movie, planConfig())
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

	plan, err := TV(disc, show, season, planConfig(), 0)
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

	plan, err := TV(disc, show, season, planConfig(), 5)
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
