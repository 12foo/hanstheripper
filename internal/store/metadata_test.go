package store

import (
	"context"
	"testing"
	"time"

	"hanstheripper/internal/domain"
)

func metadataCounts(t *testing.T, db *DB) (shows, seasons int) {
	t.Helper()

	if err := db.sql.QueryRow(`SELECT COUNT(*) FROM shows`).Scan(&shows); err != nil {
		t.Fatalf("count shows: %v", err)
	}
	if err := db.sql.QueryRow(`SELECT COUNT(*) FROM seasons`).Scan(&seasons); err != nil {
		t.Fatalf("count seasons: %v", err)
	}
	return shows, seasons
}

func saveShowWithSeason(t *testing.T, db *DB, tmdbID int, name string, season int) int64 {
	t.Helper()
	ctx := context.Background()

	showID, err := db.SaveShow(ctx, domain.Show{TMDBID: tmdbID, Name: name, Year: 2011})
	if err != nil {
		t.Fatalf("SaveShow: %v", err)
	}
	if err := db.SaveSeason(ctx, showID, domain.Season{Number: season, Language: "en-US", Episodes: []domain.Episode{
		{Number: 1, Title: "Pilot", Runtime: 45 * time.Minute},
	}}); err != nil {
		t.Fatalf("SaveSeason: %v", err)
	}
	return showID
}

func saveDiscWithShow(t *testing.T, db *DB, id string, showID int64) {
	t.Helper()

	disc := testDisc(id)
	disc.Kind = domain.KindTV
	disc.ShowID = showID
	disc.Season = 1
	if _, err := db.SaveScan(context.Background(), disc, testTitles()[:1]); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
}

// The cached episode list answers only the language it was fetched in. A
// second request in another language misses and replaces it, because the
// episode titles end up in the library paths.
func TestSeasonCacheIsReplacedWhenTheLanguageDiffers(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	showID := saveShowWithSeason(t, db, 100, "A Show", 1)

	if _, found, err := db.Season(ctx, showID, 1, "de-DE"); err != nil || found {
		t.Fatalf("season 1 in de-DE: found=%v err=%v, want absent", found, err)
	}

	if err := db.SaveSeason(ctx, showID, domain.Season{Number: 1, Language: "de-DE", Episodes: []domain.Episode{
		{Number: 1, Title: "Pilot", Runtime: 45 * time.Minute},
		{Number: 2, Title: "Zweite", Runtime: 44 * time.Minute},
	}}); err != nil {
		t.Fatalf("SaveSeason: %v", err)
	}

	season, found, err := db.Season(ctx, showID, 1, "de-DE")
	if err != nil || !found {
		t.Fatalf("season 1 in de-DE after the save: found=%v err=%v", found, err)
	}
	if season.Language != "de-DE" || len(season.Episodes) != 2 || season.Episodes[1].Title != "Zweite" {
		t.Errorf("season = %+v", season)
	}
	if _, found, err := db.Season(ctx, showID, 1, "en-US"); err != nil || found {
		t.Errorf("the replaced list still answers en-US: found=%v err=%v", found, err)
	}
}

func TestDeleteDiscRemovesMetadataOfTheLastDiscOfAShow(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	showID := saveShowWithSeason(t, db, 100, "A Show", 1)
	saveDiscWithShow(t, db, "disc-1", showID)
	saveDiscWithShow(t, db, "disc-2", showID)

	if err := db.DeleteDisc(ctx, "disc-1"); err != nil {
		t.Fatalf("DeleteDisc disc-1: %v", err)
	}
	if shows, seasons := metadataCounts(t, db); shows != 1 || seasons != 1 {
		t.Fatalf("after the first delete: %d shows, %d seasons, want 1 and 1", shows, seasons)
	}

	if err := db.DeleteDisc(ctx, "disc-2"); err != nil {
		t.Fatalf("DeleteDisc disc-2: %v", err)
	}
	if shows, seasons := metadataCounts(t, db); shows != 0 || seasons != 0 {
		t.Fatalf("after the last delete: %d shows, %d seasons, want none", shows, seasons)
	}
}

func TestPruneDoneDiscsRemovesMetadataWithoutADisc(t *testing.T) {
	db := openTestDB(t)

	// An unsuccessful lookup can store a show and a season without ever
	// linking a disc to them. Those rows must not stay forever.
	saveShowWithSeason(t, db, 200, "Orphaned Show", 1)

	if _, err := db.PruneDoneDiscs(context.Background(), HistoryLimit); err != nil {
		t.Fatalf("PruneDoneDiscs: %v", err)
	}
	if shows, seasons := metadataCounts(t, db); shows != 0 || seasons != 0 {
		t.Fatalf("orphaned metadata remained: %d shows, %d seasons", shows, seasons)
	}
}

func TestPruneDoneDiscsKeepsMetadataWhileADiscRefersToIt(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	showID := saveShowWithSeason(t, db, 300, "A Show", 1)
	saveDiscWithShow(t, db, "disc-1", showID)

	if _, err := db.PruneDoneDiscs(ctx, HistoryLimit); err != nil {
		t.Fatalf("PruneDoneDiscs: %v", err)
	}
	if shows, seasons := metadataCounts(t, db); shows != 1 || seasons != 1 {
		t.Fatalf("metadata of a referenced show was removed: %d shows, %d seasons", shows, seasons)
	}
}

func TestPruneDoneDiscsRemovesMetadataWithThePrunedDisc(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	showID := saveShowWithSeason(t, db, 400, "A Show", 1)
	saveDiscWithShow(t, db, "disc-1", showID)
	if _, err := db.sql.ExecContext(ctx,
		`UPDATE discs SET state = ?, state_reason = NULL WHERE id = ?`,
		string(domain.DiscDone), "disc-1"); err != nil {
		t.Fatalf("mark disc done: %v", err)
	}

	removed, err := db.PruneDoneDiscs(ctx, 0)
	if err != nil {
		t.Fatalf("PruneDoneDiscs: %v", err)
	}
	if len(removed) != 1 || removed[0] != "disc-1" {
		t.Fatalf("removed = %v, want disc-1", removed)
	}
	if shows, seasons := metadataCounts(t, db); shows != 0 || seasons != 0 {
		t.Fatalf("metadata of the pruned disc remained: %d shows, %d seasons", shows, seasons)
	}
}

func TestResetDiscRemovesTheMetadataOfItsMapping(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	showID := saveShowWithSeason(t, db, 500, "A Show", 1)
	saveDiscWithShow(t, db, "disc-1", showID)

	if err := db.ResetDisc(ctx, "disc-1"); err != nil {
		t.Fatalf("ResetDisc: %v", err)
	}
	if shows, seasons := metadataCounts(t, db); shows != 0 || seasons != 0 {
		t.Fatalf("metadata of the reset disc remained: %d shows, %d seasons", shows, seasons)
	}

	disc, err := db.Disc(ctx, "disc-1")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.ShowID != 0 {
		t.Errorf("show id = %d, want it cleared", disc.ShowID)
	}
}

// saveEpisodeDisc stores one scanned television disc and the mapping that
// assigns the given episode numbers to its titles.
func saveEpisodeDisc(t *testing.T, db *DB, id string, showID int64, season int, episodes []int, seen time.Time) {
	t.Helper()
	ctx := context.Background()

	disc := testDisc(id)
	disc.Kind = domain.KindTV
	disc.ShowID = showID
	disc.Season = season
	disc.LastSeenAt = seen
	titles := testTitles()
	if len(episodes) != len(titles) {
		t.Fatalf("saveEpisodeDisc: %d episodes for %d titles", len(episodes), len(titles))
	}
	if _, err := db.SaveScan(ctx, disc, titles); err != nil {
		t.Fatalf("SaveScan %s: %v", id, err)
	}
	stored, err := db.Titles(ctx, id)
	if err != nil {
		t.Fatalf("Titles %s: %v", id, err)
	}

	mapping := DiscMapping{
		Kind:   domain.KindTV,
		Title:  "A Show",
		Year:   2011,
		Season: season,
		State:  domain.DiscReady,
	}
	for i, title := range stored {
		mapping.Titles = append(mapping.Titles, TitleMapping{
			ID:      title.ID,
			Role:    domain.RoleEpisode,
			Episode: episodes[i],
		})
	}
	if err := db.SaveMapping(ctx, id, mapping); err != nil {
		t.Fatalf("SaveMapping %s: %v", id, err)
	}
}

func TestAssignedEpisodesExcludesTheDiscItself(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	showID := saveShowWithSeason(t, db, 100, "A Show", 1)
	saveEpisodeDisc(t, db, "disc-1", showID, 1, []int{1, 2}, now)
	saveEpisodeDisc(t, db, "disc-2", showID, 1, []int{3, 4}, now)

	got, err := db.AssignedEpisodes(ctx, 100, 1, "disc-2")
	if err != nil {
		t.Fatalf("AssignedEpisodes: %v", err)
	}
	if len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("assigned = %v, want [1 2]", got)
	}

	// A disc must not consider its own mapping taken when it is reset and
	// looked up again.
	got, err = db.AssignedEpisodes(ctx, 100, 1, "disc-1")
	if err != nil {
		t.Fatalf("AssignedEpisodes: %v", err)
	}
	if len(got) != 2 || got[0] != 3 || got[1] != 4 {
		t.Fatalf("assigned = %v, want [3 4]", got)
	}
}

func TestLastSeasonByTMDBReturnsTheMostRecentlySeenSeason(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	showID := saveShowWithSeason(t, db, 100, "A Show", 1)
	saveEpisodeDisc(t, db, "disc-1", showID, 1, []int{1, 2}, now)
	saveEpisodeDisc(t, db, "disc-2", showID, 3, []int{1, 2}, now.Add(time.Minute))

	season, found, err := db.LastSeasonByTMDB(ctx, 100)
	if err != nil {
		t.Fatalf("LastSeasonByTMDB: %v", err)
	}
	if !found || season != 3 {
		t.Fatalf("season = %d, found = %v, want 3", season, found)
	}

	if _, found, err := db.LastSeasonByTMDB(ctx, 999); err != nil {
		t.Fatalf("LastSeasonByTMDB: %v", err)
	} else if found {
		t.Error("an unknown show reported a season")
	}
}
