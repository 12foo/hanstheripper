package store

import (
	"context"
	"testing"
	"time"

	"hanstheripper/internal/domain"
)

// encodedDisc leaves the main title of a mapped disc encoded, which is the
// state the publish stage claims from.
func encodedDisc(t *testing.T, db *DB, id string) domain.Title {
	t.Helper()

	ripped := rippedDisc(t, db, id)
	title, err := db.ClaimEncode(context.Background())
	if err != nil || title == nil {
		t.Fatalf("ClaimEncode: %v, %v", title, err)
	}
	if title.ID != ripped.ID {
		t.Fatalf("claimed title %d, want %d", title.ID, ripped.ID)
	}
	if err := db.SetEncoded(context.Background(), title.ID, domain.Media{Duration: time.Hour}); err != nil {
		t.Fatalf("SetEncoded: %v", err)
	}
	return *title
}

func TestClaimPublishTakesTheEncodedTitle(t *testing.T) {
	db := openTestDB(t)
	encoded := encodedDisc(t, db, "disc-1")

	title, err := db.ClaimPublish(context.Background())
	if err != nil {
		t.Fatalf("ClaimPublish: %v", err)
	}
	if title == nil {
		t.Fatal("ClaimPublish returned no title")
	}
	if title.ID != encoded.ID {
		t.Errorf("claimed title %d, want the encoded one %d", title.ID, encoded.ID)
	}
	if title.Pub != domain.PubPublishing || title.PubAttempt != 1 {
		t.Errorf("title = %s, attempt %d; want publishing, attempt 1", title.Pub, title.PubAttempt)
	}

	if again, err := db.ClaimPublish(context.Background()); err != nil {
		t.Fatalf("second ClaimPublish: %v", err)
	} else if again != nil {
		t.Fatalf("ClaimPublish claimed title %d twice", again.ID)
	}
}

func TestClaimPublishIgnoresATitleThatIsNotEncoded(t *testing.T) {
	db := openTestDB(t)
	rippedDisc(t, db, "disc-1")

	title, err := db.ClaimPublish(context.Background())
	if err != nil {
		t.Fatalf("ClaimPublish: %v", err)
	}
	if title != nil {
		t.Fatalf("ClaimPublish claimed title %d before its encode finished", title.ID)
	}
}

func TestPublishingListsInterruptedRows(t *testing.T) {
	db := openTestDB(t)
	encodedDisc(t, db, "disc-1")

	if titles, err := db.Publishing(context.Background()); err != nil {
		t.Fatalf("Publishing: %v", err)
	} else if len(titles) != 0 {
		t.Fatalf("Publishing reported %d rows before anything was claimed", len(titles))
	}

	title, err := db.ClaimPublish(context.Background())
	if err != nil || title == nil {
		t.Fatalf("ClaimPublish: %v, %v", title, err)
	}

	titles, err := db.Publishing(context.Background())
	if err != nil {
		t.Fatalf("Publishing: %v", err)
	}
	if len(titles) != 1 || titles[0].ID != title.ID {
		t.Fatalf("Publishing = %+v, want the claimed title", titles)
	}
	if titles[0].OutPath == "" || titles[0].Pub != domain.PubPublishing {
		t.Errorf("the interrupted row is incomplete: %+v", titles[0])
	}
}

func TestSetPublishedRecordsThePathAndFinishesTheDisc(t *testing.T) {
	db := openTestDB(t)
	encodedDisc(t, db, "disc-1")
	title, err := db.ClaimPublish(context.Background())
	if err != nil || title == nil {
		t.Fatalf("ClaimPublish: %v, %v", title, err)
	}

	if err := db.SetPublished(context.Background(), title.ID, "/movies/Heat (1995)/Heat (1995).mkv"); err != nil {
		t.Fatalf("SetPublished: %v", err)
	}

	stored, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if stored[0].Pub != domain.PubPublished {
		t.Errorf("pub state = %q, want published", stored[0].Pub)
	}
	if stored[0].PublishedPath != "/movies/Heat (1995)/Heat (1995).mkv" {
		t.Errorf("published path = %q", stored[0].PublishedPath)
	}
	if stored[0].PubError != "" {
		t.Errorf("pub error = %q, want none", stored[0].PubError)
	}

	// The only produced title is published, so the disc is done. The ignored
	// title does not count.
	disc, err := db.Disc(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscDone {
		t.Errorf("disc state = %q, want done", disc.State)
	}
}

func TestResetPublishReturnsToEncodedNotPending(t *testing.T) {
	db := openTestDB(t)
	encodedDisc(t, db, "disc-1")
	title, err := db.ClaimPublish(context.Background())
	if err != nil || title == nil {
		t.Fatalf("ClaimPublish: %v, %v", title, err)
	}

	if err := db.ResetPublish(context.Background(), title.ID, "disk full", "/log"); err != nil {
		t.Fatalf("ResetPublish: %v", err)
	}

	stored, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if stored[0].Pub != domain.PubEncoded {
		t.Errorf("pub state = %q, want encoded so the encode stage does not claim it", stored[0].Pub)
	}
	if stored[0].PubAttempt != 1 {
		t.Errorf("attempt = %d, want 1", stored[0].PubAttempt)
	}
	if stored[0].PubError != "disk full" || stored[0].PubLogPath != "/log" {
		t.Errorf("title = %+v, want the failure message and log", stored[0])
	}

	// A retried publish must not go through the encoder again.
	if again, err := db.ClaimEncode(context.Background()); err != nil {
		t.Fatalf("ClaimEncode: %v", err)
	} else if again != nil {
		t.Fatalf("ClaimEncode claimed the reset title %d", again.ID)
	}
	again, err := db.ClaimPublish(context.Background())
	if err != nil || again == nil {
		t.Fatalf("ClaimPublish after reset: %v, %v", again, err)
	}
	if again.PubAttempt != 2 {
		t.Errorf("attempt = %d, want 2", again.PubAttempt)
	}
}

func TestSetPublishFailed(t *testing.T) {
	db := openTestDB(t)
	encodedDisc(t, db, "disc-1")
	title, err := db.ClaimPublish(context.Background())
	if err != nil || title == nil {
		t.Fatalf("ClaimPublish: %v, %v", title, err)
	}

	if err := db.SetPublishFailed(context.Background(), title.ID, "already exists", "/log"); err != nil {
		t.Fatalf("SetPublishFailed: %v", err)
	}

	stored, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if stored[0].Pub != domain.PubFailed {
		t.Errorf("pub state = %q, want failed", stored[0].Pub)
	}
	if stored[0].PubError != "already exists" || stored[0].PubLogPath != "/log" {
		t.Errorf("title = %+v", stored[0])
	}

	disc, err := db.Disc(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscActive {
		t.Errorf("disc state = %q, want active for a failed title", disc.State)
	}
}
