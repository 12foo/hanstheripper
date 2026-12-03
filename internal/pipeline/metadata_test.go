package pipeline

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/store"
	"hanstheripper/internal/tmdb"
)

// fakeMetadata answers the searches with one fixed result. The analyzer test
// only needs to know whether the lookup reaches the client and what it does
// with the answer, not how the client speaks HTTP.
type fakeMetadata struct {
	movieHits []tmdb.MovieHit
	movie     domain.Movie
	// movies overrides movie for one TMDB id, so a search with several hits
	// can return different films.
	movies   map[int]domain.Movie
	showHits []tmdb.ShowHit
	season   domain.Season
	// seasons overrides season for one season number, so one test can serve
	// more than one season of a show.
	seasons  map[int]domain.Season
	searches *[]string
	// languages records the language every call asked for, in call order.
	languages *[]string
}

func (f fakeMetadata) record(language string) {
	if f.languages != nil {
		*f.languages = append(*f.languages, language)
	}
}

func (f fakeMetadata) SearchMovie(ctx context.Context, title string, year int, language string) ([]tmdb.MovieHit, error) {
	f.record(language)
	if f.searches != nil {
		*f.searches = append(*f.searches, "movie:"+title+":"+strconv.Itoa(year))
	}
	return f.movieHits, nil
}

func (f fakeMetadata) Movie(ctx context.Context, id int, language string) (domain.Movie, error) {
	f.record(language)
	if movie, ok := f.movies[id]; ok {
		return movie, nil
	}
	return f.movie, nil
}

func (f fakeMetadata) SearchShow(ctx context.Context, name string, language string) ([]tmdb.ShowHit, error) {
	f.record(language)
	if f.searches != nil {
		*f.searches = append(*f.searches, "show:"+name)
	}
	return f.showHits, nil
}

func (f fakeMetadata) Show(ctx context.Context, id int, language string) (domain.Show, error) {
	f.record(language)
	return domain.Show{TMDBID: id, Name: "A Show", Year: 2011}, nil
}

func (f fakeMetadata) Season(ctx context.Context, showID, season int, language string) (domain.Season, error) {
	f.record(language)
	result := f.season
	if episodes, ok := f.seasons[season]; ok {
		result = episodes
	}
	// The real client stamps the language it asked for, so the fixtures here do
	// not have to repeat the configured one.
	result.Language = language
	return result, nil
}

func audioTracks() []domain.Track {
	return []domain.Track{{Kind: domain.TrackAudio, Language: "eng", Channels: 2}}
}

// The automatic lookup asks for the language the configuration names, and one
// lookup uses it for every call: the stored title and the library path built
// from it must not mix two languages.
func TestAnalyzerLooksUpInTheConfiguredLanguage(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		Name: "The Matrix (1999)",
		Titles: []domain.TitleInfo{
			{Index: 0, SourceFileName: "00001.mpls", Duration: 120 * time.Minute, Tracks: audioTracks()},
			{Index: 1, SourceFileName: "00002.mpls", Duration: 8 * time.Minute, Tracks: audioTracks()},
		},
	}
	var languages []string
	metadata := fakeMetadata{
		movieHits: []tmdb.MovieHit{{TMDBID: 603, Title: "Die Matrix", Year: 1999}},
		movie:     domain.Movie{TMDBID: 603, Title: "Die Matrix", Year: 1999, Runtime: 121 * time.Minute},
		languages: &languages,
	}
	app, db, cfg := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{info: info}, Metadata: metadata}, &fakeDrive{root: root})
	cfg.DefaultLanguage = "de-DE"
	app.deps.Config.Set(cfg)

	ctx := context.Background()
	if err := newAnalyzer(app).scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}

	if len(languages) == 0 {
		t.Fatal("the lookup did not reach the client")
	}
	for _, language := range languages {
		if language != "de-DE" {
			t.Errorf("lookup language = %q, want de-DE", language)
		}
	}

	discs, err := db.ListDiscs(ctx, "")
	if err != nil || len(discs) != 1 {
		t.Fatalf("ListDiscs: %d discs, %v", len(discs), err)
	}
	if discs[0].Title != "Die Matrix" {
		t.Errorf("disc title = %q, want the name in the configured language", discs[0].Title)
	}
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

// With automatic mapping turned off, a movie disc that the lookup would
// otherwise confirm still waits in review, and the scan does not contact
// TMDB at all.
func TestAnalyzerDoesNotLookUpWhenAutomaticMappingIsOff(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		Name: "The Matrix (1999)",
		Titles: []domain.TitleInfo{
			{Index: 0, SourceFileName: "00001.mpls", Duration: 120 * time.Minute, Tracks: audioTracks()},
			{Index: 1, SourceFileName: "00002.mpls", Duration: 8 * time.Minute, Tracks: audioTracks()},
		},
	}
	var searches []string
	metadata := fakeMetadata{
		movieHits: []tmdb.MovieHit{{TMDBID: 603, Title: "The Matrix", Year: 1999}},
		movie:     domain.Movie{TMDBID: 603, Title: "The Matrix", Year: 1999, Runtime: 121 * time.Minute},
		searches:  &searches,
	}
	app, db, cfg := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{info: info}, Metadata: metadata}, &fakeDrive{root: root})
	cfg.AutomaticMapping = false
	app.deps.Config.Set(cfg)

	ctx := context.Background()
	if err := newAnalyzer(app).scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}

	discs, err := db.ListDiscs(ctx, "")
	if err != nil || len(discs) != 1 {
		t.Fatalf("ListDiscs: %d discs, %v", len(discs), err)
	}
	disc := discs[0]
	if disc.State != domain.DiscNeedsInfo || disc.Reason != domain.ReasonMapping || disc.Kind != domain.KindUnknown {
		t.Errorf("disc = %+v, want needs_info/mapping without metadata", disc)
	}
	if len(searches) != 0 {
		t.Errorf("searches = %v, want no lookup", searches)
	}

	titles, err := db.Titles(ctx, disc.ID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	for _, title := range titles {
		if title.Role != domain.RoleUnknown {
			t.Errorf("title %s was mapped anyway: %+v", title.SourceFileName, title)
		}
	}
}

// A television disc is never mapped by the scan, however well the episode
// runtimes fit. Episode matching needs the operator, so the disc waits in
// review and no show is stored.
func TestAnalyzerLeavesATelevisionDiscInReview(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		Name: "A Show Season 2",
		Titles: []domain.TitleInfo{
			{Index: 0, SourceFileName: "00001.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"1"}, Tracks: audioTracks()},
			{Index: 1, SourceFileName: "00002.mpls", Duration: 44 * time.Minute, SegmentMap: []string{"2"}, Tracks: audioTracks()},
			{Index: 2, SourceFileName: "00003.mpls", Duration: 89 * time.Minute, SegmentMap: []string{"1", "2"}, Tracks: audioTracks()},
		},
	}
	var searches []string
	metadata := fakeMetadata{
		showHits: []tmdb.ShowHit{{TMDBID: 100, Name: "A Show", Year: 2011}},
		season: domain.Season{Number: 2, Episodes: []domain.Episode{
			{Number: 1, Title: "Pilot", Runtime: 45 * time.Minute},
			{Number: 2, Title: "Second", Runtime: 44 * time.Minute},
		}},
		searches: &searches,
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
	if disc.State != domain.DiscNeedsInfo || disc.Reason != domain.ReasonMapping {
		t.Errorf("disc state = %q/%q, want needs_info/mapping", disc.State, disc.Reason)
	}
	if disc.Kind != domain.KindUnknown || disc.Season != 0 || disc.ShowID != 0 {
		t.Errorf("disc metadata = %+v, want no mapped show", disc)
	}
	if len(searches) != 0 {
		t.Errorf("searches = %v, want no automatic lookup", searches)
	}

	titles, err := db.Titles(ctx, disc.ID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	for _, title := range titles {
		if title.Role != domain.RoleUnknown {
			t.Errorf("title %s was mapped anyway: %+v", title.SourceFileName, title)
		}
	}
	if _, found, err := db.ShowByTMDB(ctx, 100); err != nil {
		t.Fatalf("ShowByTMDB: %v", err)
	} else if found {
		t.Error("the television lookup stored the show")
	}
}

// A play-all is structural evidence of a television disc. It is not enough to
// map the disc without the operator, so the disc is not looked up at all.
func TestAnalyzerDoesNotLookUpAPlayAllDisc(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		Name: "A Show",
		Titles: []domain.TitleInfo{
			{Index: 0, SourceFileName: "00001.mpls", Duration: 45 * time.Minute, SegmentMap: []string{"1"}, Tracks: audioTracks()},
			{Index: 1, SourceFileName: "00002.mpls", Duration: 44 * time.Minute, SegmentMap: []string{"2"}, Tracks: audioTracks()},
			{Index: 2, SourceFileName: "00003.mpls", Duration: 89 * time.Minute, SegmentMap: []string{"1", "2"}, Tracks: audioTracks()},
		},
	}
	var searches []string
	metadata := fakeMetadata{
		movieHits: []tmdb.MovieHit{{TMDBID: 603, Title: "A Show", Year: 2011}},
		movie:     domain.Movie{TMDBID: 603, Title: "A Show", Year: 2011, Runtime: 89 * time.Minute},
		showHits:  []tmdb.ShowHit{{TMDBID: 100, Name: "A Show", Year: 2011}},
		season: domain.Season{Number: 1, Episodes: []domain.Episode{
			{Number: 1, Title: "Pilot", Runtime: 45 * time.Minute},
			{Number: 2, Title: "Second", Runtime: 44 * time.Minute},
		}},
		searches: &searches,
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
	if disc.State != domain.DiscNeedsInfo || disc.Kind != domain.KindUnknown {
		t.Errorf("disc = %+v, want needs_info without metadata", disc)
	}
	if len(searches) != 0 {
		t.Errorf("searches = %v, want no automatic lookup", searches)
	}

	titles, err := db.Titles(ctx, disc.ID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	for _, title := range titles {
		if title.Role != domain.RoleUnknown {
			t.Errorf("title %s was mapped anyway: %+v", title.SourceFileName, title)
		}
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

func TestAnalyzerFindsAMovieWithoutAYearInTheLabel(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		Name: "The Matrix",
		Titles: []domain.TitleInfo{
			{Index: 0, SourceFileName: "00001.mpls", Duration: 120 * time.Minute, Tracks: audioTracks()},
			{Index: 1, SourceFileName: "00002.mpls", Duration: 8 * time.Minute, Tracks: audioTracks()},
		},
	}
	var searches []string
	metadata := fakeMetadata{
		movieHits: []tmdb.MovieHit{{TMDBID: 603, Title: "The Matrix", Year: 1999}},
		movie:     domain.Movie{TMDBID: 603, Title: "The Matrix", Year: 1999, Runtime: 121 * time.Minute},
		searches:  &searches,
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
	if discs[0].State != domain.DiscReady || discs[0].Title != "The Matrix" {
		t.Errorf("disc = %+v, want a mapped movie", discs[0])
	}
	// The label carries no year, so only the unfiltered search can find it.
	found := false
	for _, search := range searches {
		if strings.HasPrefix(search, "movie:The Matrix:") {
			found = true
			if !strings.HasSuffix(search, ":0") {
				t.Errorf("search = %q, want year 0", search)
			}
		}
	}
	if !found {
		t.Errorf("the movie was never searched: %v", searches)
	}
}

func TestAnalyzerWaitsWhenTwoMoviesConfirmTheDisc(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		Name: "The Matrix",
		Titles: []domain.TitleInfo{
			{Index: 0, SourceFileName: "00001.mpls", Duration: 120 * time.Minute, Tracks: audioTracks()},
			{Index: 1, SourceFileName: "00002.mpls", Duration: 8 * time.Minute, Tracks: audioTracks()},
		},
	}
	metadata := fakeMetadata{
		movieHits: []tmdb.MovieHit{
			{TMDBID: 603, Title: "The Matrix", Year: 1999},
			{TMDBID: 604, Title: "The Matrix Reloaded", Year: 2003},
		},
		movies: map[int]domain.Movie{
			603: {TMDBID: 603, Title: "The Matrix", Year: 1999, Runtime: 121 * time.Minute},
			604: {TMDBID: 604, Title: "The Matrix Reloaded", Year: 2003, Runtime: 120 * time.Minute},
		},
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
	if discs[0].State != domain.DiscNeedsInfo || discs[0].Kind != domain.KindUnknown {
		t.Errorf("disc = %+v, want needs_info without metadata", discs[0])
	}
}

func TestAnalyzerTriesTheYearBeforeTheDiscYear(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		// A disc is often released the year after the film.
		Name: "The Matrix (2000)",
		Titles: []domain.TitleInfo{
			{Index: 0, SourceFileName: "00001.mpls", Duration: 120 * time.Minute, Tracks: audioTracks()},
			{Index: 1, SourceFileName: "00002.mpls", Duration: 8 * time.Minute, Tracks: audioTracks()},
		},
	}
	var searches []string
	metadata := fakeMetadata{
		movieHits: []tmdb.MovieHit{{TMDBID: 603, Title: "The Matrix", Year: 1999}},
		movie:     domain.Movie{TMDBID: 603, Title: "The Matrix", Year: 1999, Runtime: 121 * time.Minute},
		searches:  &searches,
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
	if discs[0].State != domain.DiscReady || discs[0].Title != "The Matrix" {
		t.Errorf("disc = %+v, want the film from the year before", discs[0])
	}
	if len(searches) < 2 || searches[0] != "movie:The Matrix:2000" || searches[1] != "movie:The Matrix:1999" {
		t.Errorf("searches = %v, want the label year and then the year before", searches)
	}
}

// seedEpisodeDisc stores a disc of a show that already has episodes assigned,
// which is the state a second disc of a season finds.
func seedEpisodeDisc(t *testing.T, db *store.DB, show domain.Show, season domain.Season, discID string, episodes []int) {
	t.Helper()
	ctx := context.Background()

	showID, err := db.SaveShow(ctx, show)
	if err != nil {
		t.Fatalf("SaveShow: %v", err)
	}
	if err := db.SaveSeason(ctx, showID, season); err != nil {
		t.Fatalf("SaveSeason: %v", err)
	}

	disc := domain.Disc{
		ID: discID, Format: domain.FormatDVD, Label: "PREVIOUS",
		State: domain.DiscNeedsInfo, Reason: domain.ReasonMapping,
		Kind: domain.KindTV, ShowID: showID, Season: season.Number,
		LastSeenAt: time.Now().UTC(),
	}
	titles := []domain.Title{
		{SourceFileName: "P1", Duration: 45 * time.Minute, Rip: domain.RipPending, Pub: domain.PubPending},
		{SourceFileName: "P2", Duration: 44 * time.Minute, Rip: domain.RipPending, Pub: domain.PubPending},
	}
	if _, err := db.SaveScan(ctx, disc, titles); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	stored, err := db.Titles(ctx, discID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}

	mapping := store.DiscMapping{
		Kind: domain.KindTV, Title: show.Name, Year: show.Year,
		Season: season.Number, State: domain.DiscReady,
	}
	for i, title := range stored {
		mapping.Titles = append(mapping.Titles, store.TitleMapping{
			ID: title.ID, Role: domain.RoleEpisode, Episode: episodes[i],
		})
	}
	if err := db.SaveMapping(ctx, discID, mapping); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}
}

// A disc without a season marker is not continued automatically, even when
// the show of the previous disc is known. The operator decides which season
// and episodes the disc holds.
func TestAnalyzerDoesNotContinueTheSeasonAutomatically(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		// No season marker: this looks like the second disc of the set.
		Name: "A Show",
		Titles: []domain.TitleInfo{
			{Index: 0, SourceFileName: "00001.mpls", Duration: 45 * time.Minute, Tracks: audioTracks()},
			{Index: 1, SourceFileName: "00002.mpls", Duration: 44 * time.Minute, Tracks: audioTracks()},
		},
	}
	show := domain.Show{TMDBID: 100, Name: "A Show", Year: 2011}
	season := domain.Season{Number: 2, Language: "en-US", Episodes: []domain.Episode{
		{Number: 1, Title: "One", Runtime: 45 * time.Minute},
		{Number: 2, Title: "Two", Runtime: 44 * time.Minute},
		{Number: 3, Title: "Three", Runtime: 45 * time.Minute},
		{Number: 4, Title: "Four", Runtime: 44 * time.Minute},
	}}
	metadata := fakeMetadata{
		showHits: []tmdb.ShowHit{{TMDBID: 100, Name: "A Show", Year: 2011}},
		seasons:  map[int]domain.Season{2: season},
	}
	app, db, _ := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{info: info}, Metadata: metadata}, &fakeDrive{root: root})

	ctx := context.Background()
	seedEpisodeDisc(t, db, show, season, strings.Repeat("ab", 32), []int{1, 2})

	if err := newAnalyzer(app).scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}

	discs, err := db.ListDiscs(ctx, "")
	if err != nil || len(discs) != 2 {
		t.Fatalf("ListDiscs: %d discs, %v", len(discs), err)
	}
	var disc domain.Disc
	for _, candidate := range discs {
		if candidate.ID != strings.Repeat("ab", 32) {
			disc = candidate
		}
	}
	if disc.State != domain.DiscNeedsInfo || disc.Season != 0 {
		t.Errorf("disc = %+v, want needs_info without a season", disc)
	}

	stored, err := db.Titles(ctx, disc.ID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	for _, title := range stored {
		if title.Role != domain.RoleUnknown {
			t.Errorf("title %s was mapped anyway: %+v", title.SourceFileName, title)
		}
	}
}
