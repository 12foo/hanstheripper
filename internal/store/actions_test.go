package store

import (
	"context"
	"errors"
	"testing"

	"hanstheripper/internal/domain"
)

func TestTitleReturnsOneRow(t *testing.T) {
	db := openTestDB(t)
	ripped := rippedDisc(t, db, "disc-1")

	title, err := db.Title(context.Background(), ripped.ID)
	if err != nil {
		t.Fatalf("Title: %v", err)
	}
	if title.ID != ripped.ID || title.SourceFileName != ripped.SourceFileName {
		t.Errorf("title = %+v, want %+v", title, ripped)
	}

	if _, err := db.Title(context.Background(), 999); !IsNotFound(err) {
		t.Fatalf("Title error = %v, want not found", err)
	}
}

func TestRetryRipResetsTheStage(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")
	if err := db.SaveMapping(context.Background(), "disc-1", movieMapping(titles, 0)); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}
	failed, err := db.ClaimRip(context.Background(), "disc-1")
	if err != nil || failed == nil {
		t.Fatalf("ClaimRip: %v, %v", failed, err)
	}
	if err := db.SetRipFailed(context.Background(), failed.ID, "scratched", "/log"); err != nil {
		t.Fatalf("SetRipFailed: %v", err)
	}

	if err := db.RetryRip(context.Background(), failed.ID); err != nil {
		t.Fatalf("RetryRip: %v", err)
	}

	stored, err := db.Title(context.Background(), failed.ID)
	if err != nil {
		t.Fatalf("Title: %v", err)
	}
	if stored.Rip != domain.RipPending || stored.RipAttempt != 0 {
		t.Errorf("title = %s, attempt %d; want pending, attempt 0", stored.Rip, stored.RipAttempt)
	}
	if stored.RipError != "" || stored.RipLogPath != "" || stored.RipPath != "" || stored.Media != nil {
		t.Errorf("the failed attempt was not cleared: %+v", stored)
	}
	if stored.Pub != domain.PubPending || stored.PubAttempt != 0 {
		t.Errorf("pub = %s, attempt %d; want a fresh pending publish", stored.Pub, stored.PubAttempt)
	}

	disc, err := db.Disc(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscReady {
		t.Errorf("disc state = %q, want ready", disc.State)
	}
}

func TestRetryEncodeResetsTheStage(t *testing.T) {
	db := openTestDB(t)
	rippedDisc(t, db, "disc-1")

	title, err := db.ClaimEncode(context.Background())
	if err != nil || title == nil {
		t.Fatalf("ClaimEncode: %v, %v", title, err)
	}
	if err := db.SetEncodeFailed(context.Background(), title.ID, "ffmpeg died", "/log"); err != nil {
		t.Fatalf("SetEncodeFailed: %v", err)
	}

	if err := db.RetryEncode(context.Background(), title.ID); err != nil {
		t.Fatalf("RetryEncode: %v", err)
	}

	stored, err := db.Title(context.Background(), title.ID)
	if err != nil {
		t.Fatalf("Title: %v", err)
	}
	if stored.Pub != domain.PubPending || stored.PubAttempt != 0 {
		t.Errorf("pub = %s, attempt %d; want pending, attempt 0", stored.Pub, stored.PubAttempt)
	}
	if stored.PubError != "" || stored.PubLogPath != "" {
		t.Errorf("the failed attempt was not cleared: %+v", stored)
	}
	if stored.Rip != domain.RipDone || stored.RipPath == "" {
		t.Errorf("the rip changed: %+v", stored)
	}
	if stored.Media == nil || stored.Media.SizeBytes != 1234 {
		t.Errorf("media = %+v, want the rip probe result kept for the next encode", stored.Media)
	}
}

func TestRetryPublishResetsTheStage(t *testing.T) {
	db := openTestDB(t)
	rippedDisc(t, db, "disc-1")

	title, err := db.ClaimEncode(context.Background())
	if err != nil || title == nil {
		t.Fatalf("ClaimEncode: %v, %v", title, err)
	}
	if err := db.SetEncoded(context.Background(), title.ID); err != nil {
		t.Fatalf("SetEncoded: %v", err)
	}
	publishing, err := db.ClaimPublish(context.Background())
	if err != nil || publishing == nil {
		t.Fatalf("ClaimPublish: %v, %v", publishing, err)
	}
	if err := db.SetPublishFailed(context.Background(), publishing.ID, "disk full", "/log"); err != nil {
		t.Fatalf("SetPublishFailed: %v", err)
	}

	if err := db.RetryPublish(context.Background(), publishing.ID); err != nil {
		t.Fatalf("RetryPublish: %v", err)
	}

	stored, err := db.Title(context.Background(), publishing.ID)
	if err != nil {
		t.Fatalf("Title: %v", err)
	}
	if stored.Pub != domain.PubEncoded || stored.PubAttempt != 0 {
		t.Errorf("pub = %s, attempt %d; want encoded, attempt 0", stored.Pub, stored.PubAttempt)
	}
	if stored.PubError != "" || stored.PubLogPath != "" {
		t.Errorf("the failed attempt was not cleared: %+v", stored)
	}
}

func TestDeleteDiscRemovesTheTitlesAndAllowsARescan(t *testing.T) {
	db := openTestDB(t)
	rippedDisc(t, db, "disc-1")

	if err := db.DeleteDisc(context.Background(), "disc-1"); err != nil {
		t.Fatalf("DeleteDisc: %v", err)
	}

	if _, err := db.Disc(context.Background(), "disc-1"); !IsNotFound(err) {
		t.Fatalf("Disc error = %v, want not found", err)
	}
	titles, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if len(titles) != 0 {
		t.Fatalf("got %d titles after delete, want none", len(titles))
	}
	if err := db.DeleteDisc(context.Background(), "disc-1"); !IsNotFound(err) {
		t.Fatalf("second DeleteDisc = %v, want not found", err)
	}

	// The same disc identity can be recorded again with a fresh set of
	// titles, which is the point of deleting the record.
	created, err := db.SaveScan(context.Background(), testDisc("disc-1"), testTitles())
	if err != nil {
		t.Fatalf("SaveScan after delete: %v", err)
	}
	if !created {
		t.Fatal("SaveScan reported the deleted disc as known")
	}
	titles, err = db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if len(titles) != 2 || titles[0].Rip != domain.RipPending {
		t.Fatalf("titles = %+v, want the scanned rows", titles)
	}
}

func TestDeleteDiscRefusesWhileWorkRuns(t *testing.T) {
	db := openTestDB(t)
	rippedDisc(t, db, "disc-1")
	title, err := db.ClaimEncode(context.Background())
	if err != nil || title == nil {
		t.Fatalf("ClaimEncode: %v, %v", title, err)
	}

	err = db.DeleteDisc(context.Background(), "disc-1")
	if !errors.Is(err, ErrDiscBusy) {
		t.Fatalf("DeleteDisc error = %v, want ErrDiscBusy", err)
	}

	if _, err := db.Disc(context.Background(), "disc-1"); err != nil {
		t.Fatalf("the disc was deleted anyway: %v", err)
	}
	titles, err := db.Titles(context.Background(), "disc-1")
	if err != nil || len(titles) != 2 {
		t.Fatalf("titles = %+v, %v; want the two rows kept", titles, err)
	}
}
