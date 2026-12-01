package pipeline

import (
	"context"
	"testing"
	"time"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/tmdb"
)

// fakeMetadata answers the searches with one fixed result. The analyzer test
// only needs to know whether the lookup reaches the client and what it does
// with the answer, not how the client speaks HTTP.
type fakeMetadata struct {
	movieHits []tmdb.MovieHit
	movie     domain.Movie
	showHits  []tmdb.ShowHit
	season    domain.Season
	searches  *[]string
}

func (f fakeMetadata) SearchMovie(ctx context.Context, title string, year int) ([]tmdb.MovieHit, error) {
	if f.searches != nil {
		*f.searches = append(*f.searches, "movie:"+title)
	}
	return f.movieHits, nil
}

func (f fakeMetadata) Movie(ctx context.Context, id int) (domain.Movie, error) {
	return f.movie, nil
}

func (f fakeMetadata) SearchShow(ctx context.Context, name string) ([]tmdb.ShowHit, error) {
	if f.searches != nil {
		*f.searches = append(*f.searches, "show:"+name)
	}
	return f.showHits, nil
}

func (f fakeMetadata) Show(ctx context.Context, id int) (domain.Show, error) {
	return domain.Show{TMDBID: id, Name: "A Show", Year: 2011}, nil
}

func (f fakeMetadata) Season(ctx context.Context, showID, season int) (domain.Season, error) {
	return f.season, nil
}

func audioTracks() []domain.Track {
	return []domain.Track{{Kind: domain.TrackAudio, Language: "eng", Channels: 2}}
}

func TestAnalyzerMapsAMovieFromMetadata(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		Name: "The Matrix (1999)",
		Titles: []domain.TitleInfo{
			{Index: 0, SourceFileName: "00001.mpls", Duration: 120 * time.Minute, Tracks: audioTracks()},
			{Index: 1, SourceFileName: "00002.mpls", Duration: 8 * time.Minute, Tracks: audioTracks()},
		},
	}
	metadata := fakeMetadata{
		movieHits: []tmdb.MovieHit{{TMDBID: 603, Title: "The Matrix", Year: 1999}},
		movie:     domain.Movie{TMDBID: 603, Title: "The Matrix", Year: 1999, Runtime: 121 * time.Minute},
	}
	app, db, _ := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{info: info}, Metadata: metadata}, &fakeDrive{root: root})

	ctx := context.Background()
	if err := newAnalyzer(app).scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}

	discs, err := db.ListDiscs(ctx, "")
	if err != nil || len(discs) != 1 {
		t.Fatalf("ListDiscs: %d discs, %v", len(discs), err)
	}
	disc := discs[0]
	if disc.State != domain.DiscReady {
		t.Errorf("state = %q, want ready", disc.State)
	}
	if disc.Kind != domain.KindMovie || disc.Title != "The Matrix" || disc.Year != 1999 || disc.TMDBID != 603 {
		t.Errorf("disc metadata = %+v", disc)
	}

	titles, err := db.Titles(ctx, disc.ID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if titles[0].Role != domain.RoleMain || titles[1].Role != domain.RoleIgnore {
		t.Errorf("roles = %q, %q", titles[0].Role, titles[1].Role)
	}
	if titles[0].OutPath == "" || titles[1].OutPath != "" {
		t.Errorf("out paths = %q, %q", titles[0].OutPath, titles[1].OutPath)
	}
}

func TestAnalyzerMapsASeasonFromMetadata(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		Name: "A Show Season 2",
		Titles: []domain.TitleInfo{
			{Index: 0, SourceFileName: "00001.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"1"}, Tracks: audioTracks()},
			{Index: 1, SourceFileName: "00002.mpls", Duration: 44 * time.Minute, SegmentMap: []string{"2"}, Tracks: audioTracks()},
			{Index: 2, SourceFileName: "00003.mpls", Duration: 89 * time.Minute, SegmentMap: []string{"1", "2"}, Tracks: audioTracks()},
		},
	}
	metadata := fakeMetadata{
		showHits: []tmdb.ShowHit{{TMDBID: 100, Name: "A Show", Year: 2011}},
		season: domain.Season{Number: 2, Episodes: []domain.Episode{
			{Number: 1, Title: "Pilot", Runtime: 45 * time.Minute},
			{Number: 2, Title: "Second", Runtime: 44 * time.Minute},
		}},
	}
	app, db, _ := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{info: info}, Metadata: metadata}, &fakeDrive{root: root})

	ctx := context.Background()
	if err := newAnalyzer(app).scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}

	discs, err := db.ListDiscs(ctx, "")
	if err != nil || len(discs) != 1 {
		t.Fatalf("ListDiscs: %d discs, %v", len(discs), err)
	}
	disc := discs[0]
	if disc.State != domain.DiscReady {
		t.Errorf("state = %q, want ready", disc.State)
	}
	if disc.Kind != domain.KindTV || disc.Title != "A Show" || disc.Year != 2011 || disc.Season != 2 {
		t.Errorf("disc metadata = %+v", disc)
	}
	if disc.ShowID == 0 {
		t.Error("the disc was not linked to a show record")
	}

	titles, err := db.Titles(ctx, disc.ID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if titles[0].Role != domain.RoleEpisode || titles[0].Episode != 1 || titles[0].EpisodeTitle != "Pilot" {
		t.Errorf("first title = %+v", titles[0])
	}
	if titles[1].Role != domain.RoleEpisode || titles[1].Episode != 2 || titles[1].EpisodeTitle != "Second" {
		t.Errorf("second title = %+v", titles[1])
	}
	if titles[2].Role != domain.RoleIgnore {
		t.Errorf("the play-all = %+v", titles[2])
	}

	season, cached, err := db.Season(ctx, disc.ShowID, 2)
	if err != nil || !cached {
		t.Fatalf("the season was not cached: cached=%v err=%v", cached, err)
	}
	if len(season.Episodes) != 2 {
		t.Errorf("cached season has %d episodes", len(season.Episodes))
	}
}

func TestAnalyzerDoesNotStoreMetadataWhenTheSeasonDoesNotConfirm(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		Name: "A Show Season 1",
		Titles: []domain.TitleInfo{
			{Index: 0, SourceFileName: "00001.mpls", Duration: 45 * time.Minute, Tracks: audioTracks()},
			{Index: 1, SourceFileName: "00002.mpls", Duration: 45 * time.Minute, Tracks: audioTracks()},
		},
	}
	metadata := fakeMetadata{
		showHits: []tmdb.ShowHit{{TMDBID: 100, Name: "A Show", Year: 2011}},
		season: domain.Season{Number: 1, Episodes: []domain.Episode{
			{Number: 1, Title: "Pilot", Runtime: 45 * time.Minute},
		}},
	}
	app, db, _ := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{info: info}, Metadata: metadata}, &fakeDrive{root: root})

	ctx := context.Background()
	if err := newAnalyzer(app).scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}

	discs, err := db.ListDiscs(ctx, "")
	if err != nil || len(discs) != 1 {
		t.Fatalf("ListDiscs: %d discs, %v", len(discs), err)
	}
	if discs[0].State != domain.DiscNeedsInfo {
		t.Errorf("disc state = %q, want needs_info", discs[0].State)
	}
	if _, found, err := db.ShowByTMDB(ctx, 100); err != nil {
		t.Fatalf("ShowByTMDB: %v", err)
	} else if found {
		t.Error("the failed lookup stored the show")
	}
}

func TestAnalyzerLeavesTheDiscInReviewWhenTheMetadataDoesNotFit(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		Name: "The Matrix (1999)",
		Titles: []domain.TitleInfo{
			{Index: 0, SourceFileName: "00001.mpls", Duration: 120 * time.Minute, Tracks: audioTracks()},
			{Index: 1, SourceFileName: "00002.mpls", Duration: 8 * time.Minute, Tracks: audioTracks()},
		},
	}
	metadata := fakeMetadata{
		movieHits: []tmdb.MovieHit{{TMDBID: 1, Title: "The Matrix", Year: 1999}},
		movie:     domain.Movie{TMDBID: 1, Title: "The Matrix", Year: 1999, Runtime: 90 * time.Minute},
	}
	app, db, _ := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{info: info}, Metadata: metadata}, &fakeDrive{root: root})

	ctx := context.Background()
	if err := newAnalyzer(app).scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}

	discs, err := db.ListDiscs(ctx, "")
	if err != nil || len(discs) != 1 {
		t.Fatalf("ListDiscs: %d discs, %v", len(discs), err)
	}
	if discs[0].State != domain.DiscNeedsInfo || discs[0].Reason != domain.ReasonMapping {
		t.Errorf("disc = %+v, want needs_info/mapping", discs[0])
	}
	titles, err := db.Titles(ctx, discs[0].ID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	for _, title := range titles {
		if title.Role != domain.RoleUnknown {
			t.Errorf("title %s was mapped anyway: %+v", title.SourceFileName, title)
		}
	}
}
