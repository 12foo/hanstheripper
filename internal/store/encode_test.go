package store

import (
	"context"
	"testing"
	"time"

	"hanstheripper/internal/domain"
)

// rippedDisc maps one disc and records the main title as ripped, which is the
// state the encode stage claims from.
func rippedDisc(t *testing.T, db *DB, id string) domain.Title {
	t.Helper()

	titles := saveMappedDisc(t, db, id)
	if err := db.SaveMapping(context.Background(), id, movieMapping(titles, 0)); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}

	title, err := db.ClaimRip(context.Background(), id)
	if err != nil || title == nil {
		t.Fatalf("ClaimRip: %v, %v", title, err)
	}
	media := domain.Media{
		Duration:  time.Hour,
		SizeBytes: 1234,
		Tracks: []domain.Track{
			{Kind: domain.TrackVideo, Codec: "mpeg2video", Width: 720, Height: 576},
			{Kind: domain.TrackAudio, Language: "ger", Channels: 2},
		},
	}
	if err := db.SetRipped(context.Background(), title.ID, "/staging/disc-1/titles/1/title.mkv", media); err != nil {
		t.Fatalf("SetRipped: %v", err)
	}
	return *title
}

func TestClaimEncodeTakesTheRippedTitle(t *testing.T) {
	db := openTestDB(t)
	ripped := rippedDisc(t, db, "disc-1")

	title, err := db.ClaimEncode(context.Background())
	if err != nil {
		t.Fatalf("ClaimEncode: %v", err)
	}
	if title == nil {
		t.Fatal("ClaimEncode returned no title")
	}
	if title.ID != ripped.ID {
		t.Errorf("claimed title %d, want the ripped main feature %d", title.ID, ripped.ID)
	}
	if title.Pub != domain.PubEncoding || title.PubAttempt != 1 {
		t.Errorf("title = %s, attempt %d; want encoding, attempt 1", title.Pub, title.PubAttempt)
	}

	disc, err := db.Disc(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscActive {
		t.Errorf("disc state = %q, want active", disc.State)
	}

	if again, err := db.ClaimEncode(context.Background()); err != nil {
		t.Fatalf("second ClaimEncode: %v", err)
	} else if again != nil {
		t.Fatalf("ClaimEncode claimed title %d twice", again.ID)
	}
}

func TestClaimEncodeIgnoresATitleThatWasNotRipped(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")
	if err := db.SaveMapping(context.Background(), "disc-1", movieMapping(titles, 0)); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}

	title, err := db.ClaimEncode(context.Background())
	if err != nil {
		t.Fatalf("ClaimEncode: %v", err)
	}
	if title != nil {
		t.Fatalf("ClaimEncode claimed title %d before its rip finished", title.ID)
	}
}

func TestSetEncodedRecordsTheProbeResult(t *testing.T) {
	db := openTestDB(t)
	ripped := rippedDisc(t, db, "disc-1")

	title, err := db.ClaimEncode(context.Background())
	if err != nil || title == nil {
		t.Fatalf("ClaimEncode: %v, %v", title, err)
	}
	if err := db.SetPubLog(context.Background(), title.ID, "/staging/disc-1/out/1.log"); err != nil {
		t.Fatalf("SetPubLog: %v", err)
	}
	media := domain.Media{
		Duration:  time.Hour,
		SizeBytes: 4321,
		Tracks: []domain.Track{
			{Kind: domain.TrackVideo, Codec: "hevc", Width: 1440, Height: 1080},
			{Kind: domain.TrackAudio, Codec: "aac", Language: "ger", Channels: 2},
		},
	}
	if err := db.SetEncoded(context.Background(), title.ID, media); err != nil {
		t.Fatalf("SetEncoded: %v", err)
	}

	stored, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	got := stored[0]
	if got.ID != ripped.ID {
		t.Fatalf("title %d, want %d", got.ID, ripped.ID)
	}
	if got.Pub != domain.PubEncoded {
		t.Errorf("pub state = %q, want encoded", got.Pub)
	}
	if got.PubError != "" {
		t.Errorf("pub error = %q, want none", got.PubError)
	}
	if got.PubLogPath == "" {
		t.Error("the publish log path was not kept")
	}
	if got.Media == nil || got.Media.Duration != time.Hour || got.Media.SizeBytes != 4321 {
		t.Errorf("media = %+v, want the encoded file's probe result", got.Media)
	}

	disc, err := db.Disc(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscActive {
		t.Errorf("disc state = %q, want active until the file is published", disc.State)
	}
}

func TestResetEncodeKeepsTheAttemptCount(t *testing.T) {
	db := openTestDB(t)
	rippedDisc(t, db, "disc-1")
	title, err := db.ClaimEncode(context.Background())
	if err != nil || title == nil {
		t.Fatalf("ClaimEncode: %v, %v", title, err)
	}

	if err := db.ResetEncode(context.Background(), title.ID, "no space", "/log"); err != nil {
		t.Fatalf("ResetEncode: %v", err)
	}

	stored, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if stored[0].Pub != domain.PubPending {
		t.Errorf("pub state = %q, want pending", stored[0].Pub)
	}
	if stored[0].PubAttempt != 1 {
		t.Errorf("attempt = %d, want 1", stored[0].PubAttempt)
	}
	if stored[0].PubError != "no space" || stored[0].PubLogPath != "/log" {
		t.Errorf("title = %+v, want the failure message and log", stored[0])
	}

	again, err := db.ClaimEncode(context.Background())
	if err != nil || again == nil {
		t.Fatalf("ClaimEncode after reset: %v, %v", again, err)
	}
	if again.PubAttempt != 2 {
		t.Errorf("attempt = %d, want 2", again.PubAttempt)
	}
}

func TestSetEncodeFailed(t *testing.T) {
	db := openTestDB(t)
	rippedDisc(t, db, "disc-1")
	title, err := db.ClaimEncode(context.Background())
	if err != nil || title == nil {
		t.Fatalf("ClaimEncode: %v, %v", title, err)
	}

	if err := db.SetEncodeFailed(context.Background(), title.ID, "ffmpeg died", "/log"); err != nil {
		t.Fatalf("SetEncodeFailed: %v", err)
	}

	stored, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if stored[0].Pub != domain.PubFailed {
		t.Errorf("pub state = %q, want failed", stored[0].Pub)
	}
	if stored[0].PubError != "ffmpeg died" {
		t.Errorf("pub error = %q", stored[0].PubError)
	}
	if stored[0].PubLogPath != "/log" {
		t.Errorf("publish log = %q", stored[0].PubLogPath)
	}

	disc, err := db.Disc(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscActive {
		t.Errorf("disc state = %q, want active: a failed encode is not done", disc.State)
	}

	if again, err := db.ClaimEncode(context.Background()); err != nil {
		t.Fatalf("ClaimEncode: %v", err)
	} else if again != nil {
		t.Fatalf("ClaimEncode claimed the failed title %d again", again.ID)
	}
}

func TestSetPubLogRequiresATitle(t *testing.T) {
	db := openTestDB(t)
	if err := db.SetPubLog(context.Background(), 999, "/log"); !IsNotFound(err) {
		t.Fatalf("SetPubLog error = %v, want not found", err)
	}
}
