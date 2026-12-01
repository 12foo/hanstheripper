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
	if err := db.SaveSeason(ctx, showID, domain.Season{Number: season, Episodes: []domain.Episode{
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
