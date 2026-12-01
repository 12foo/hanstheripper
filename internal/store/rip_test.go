package store

import (
	"context"
	"testing"
	"time"

	"hanstheripper/internal/domain"
)

func TestClaimRipTakesTheProducedTitle(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")
	if err := db.SaveMapping(context.Background(), "disc-1", movieMapping(titles, 0)); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}

	title, err := db.ClaimRip(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("ClaimRip: %v", err)
	}
	if title == nil {
		t.Fatal("ClaimRip returned no title")
	}
	if title.ID != titles[0].ID {
		t.Errorf("claimed title %d, want the main feature %d", title.ID, titles[0].ID)
	}
	if title.Rip != domain.RipRunning || title.RipAttempt != 1 {
		t.Errorf("title = %s, attempt %d; want ripping, attempt 1", title.Rip, title.RipAttempt)
	}

	disc, err := db.Disc(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscActive {
		t.Errorf("disc state = %q, want active", disc.State)
	}

	if again, err := db.ClaimRip(context.Background(), "disc-1"); err != nil {
		t.Fatalf("second ClaimRip: %v", err)
	} else if again != nil {
		t.Fatalf("ClaimRip claimed ignored or running title %d", again.ID)
	}
}

func TestSetRippedRecordsTheProbeResult(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")
	if err := db.SaveMapping(context.Background(), "disc-1", movieMapping(titles, 0)); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}

	title, err := db.ClaimRip(context.Background(), "disc-1")
	if err != nil || title == nil {
		t.Fatalf("ClaimRip: %v, %v", title, err)
	}
	if err := db.SetRipLog(context.Background(), title.ID, "/staging/disc-1/titles/1/rip.log"); err != nil {
		t.Fatalf("SetRipLog: %v", err)
	}
	media := domain.Media{
		Duration:  time.Hour,
		SizeBytes: 1234,
		Tracks:    []domain.Track{{Kind: domain.TrackVideo}, {Kind: domain.TrackAudio, Language: "eng", Channels: 2}},
	}
	if err := db.SetRipped(context.Background(), title.ID, "/staging/disc-1/titles/1/title.mkv", media); err != nil {
		t.Fatalf("SetRipped: %v", err)
	}

	stored, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	got := stored[0]
	if got.Rip != domain.RipDone {
		t.Errorf("rip state = %q, want ripped", got.Rip)
	}
	if got.RipPath != "/staging/disc-1/titles/1/title.mkv" {
		t.Errorf("rip path = %q", got.RipPath)
	}
	if got.RipError != "" {
		t.Errorf("rip error = %q, want none", got.RipError)
	}
	if got.RipLogPath == "" {
		t.Error("the rip log path was not kept")
	}
	if got.Media == nil || got.Media.Duration != time.Hour || len(got.Media.Tracks) != 2 {
		t.Errorf("media = %+v", got.Media)
	}

	disc, err := db.Disc(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscActive {
		t.Errorf("disc state = %q, want active", disc.State)
	}
}

func TestResetRipKeepsTheAttemptCount(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")
	if err := db.SaveMapping(context.Background(), "disc-1", movieMapping(titles, 0)); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}

	title, err := db.ClaimRip(context.Background(), "disc-1")
	if err != nil || title == nil {
		t.Fatalf("ClaimRip: %v, %v", title, err)
	}
	if err := db.ResetRip(context.Background(), title.ID, "scratched", "/log"); err != nil {
		t.Fatalf("ResetRip: %v", err)
	}

	stored, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if stored[0].Rip != domain.RipPending {
		t.Errorf("rip state = %q, want pending", stored[0].Rip)
	}
	if stored[0].RipAttempt != 1 {
		t.Errorf("attempt = %d, want it kept at 1", stored[0].RipAttempt)
	}
	if stored[0].RipError != "scratched" || stored[0].RipLogPath != "/log" {
		t.Errorf("title = %+v", stored[0])
	}

	disc, err := db.Disc(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscReady {
		t.Errorf("disc state = %q, want ready when nothing has started", disc.State)
	}
}

func TestSetRipFailed(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")
	if err := db.SaveMapping(context.Background(), "disc-1", movieMapping(titles, 0)); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}
	title, err := db.ClaimRip(context.Background(), "disc-1")
	if err != nil || title == nil {
		t.Fatalf("ClaimRip: %v, %v", title, err)
	}
	if err := db.SetRipFailed(context.Background(), title.ID, "makemkvcon exited with status 1", "/log"); err != nil {
		t.Fatalf("SetRipFailed: %v", err)
	}

	stored, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if stored[0].Rip != domain.RipFailed {
		t.Errorf("rip state = %q, want failed", stored[0].Rip)
	}
	if stored[0].RipError == "" || stored[0].RipLogPath != "/log" {
		t.Errorf("title = %+v", stored[0])
	}

	disc, err := db.Disc(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscActive {
		t.Errorf("disc state = %q, want active: a failed title is not done", disc.State)
	}
}

func TestRecomputeDiscStateDone(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")
	if err := db.SaveMapping(context.Background(), "disc-1", movieMapping(titles, 0)); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}

	if _, err := db.sql.Exec(`
		UPDATE titles SET rip_state = 'ripped', pub_state = 'published' WHERE disc_id = ?`,
		"disc-1"); err != nil {
		t.Fatalf("update titles: %v", err)
	}
	tx, err := db.sql.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if err := recomputeDiscState(context.Background(), tx, "disc-1"); err != nil {
		t.Fatalf("recomputeDiscState: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	disc, err := db.Disc(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscDone {
		t.Errorf("disc state = %q, want done", disc.State)
	}
}

func TestRecoverInFlight(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")
	if err := db.SaveMapping(context.Background(), "disc-1", movieMapping(titles, 0)); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}
	title, err := db.ClaimRip(context.Background(), "disc-1")
	if err != nil || title == nil {
		t.Fatalf("ClaimRip: %v, %v", title, err)
	}
	// Pretend a crash left the second title encoding and the first publishing.
	if _, err := db.sql.Exec(`
		UPDATE titles SET rip_state = 'ripped', pub_state = 'encoding' WHERE id = ?`,
		titles[1].ID); err != nil {
		t.Fatalf("update: %v", err)
	}
	if _, err := db.sql.Exec(`
		UPDATE titles SET pub_state = 'publishing' WHERE id = ?`,
		titles[0].ID); err != nil {
		t.Fatalf("update: %v", err)
	}

	report, err := db.RecoverInFlight(context.Background())
	if err != nil {
		t.Fatalf("RecoverInFlight: %v", err)
	}
	if report.RipsReset != 1 {
		t.Errorf("rips reset = %d, want 1", report.RipsReset)
	}
	if report.EncodesReset != 1 {
		t.Errorf("encodes reset = %d, want 1", report.EncodesReset)
	}
	if report.PublishesResumed != 1 {
		t.Errorf("publishes resumed = %d, want 1", report.PublishesResumed)
	}

	stored, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if stored[0].Rip != domain.RipPending || stored[0].Pub != domain.PubPublishing {
		t.Errorf("title 0 = %s/%s, want pending/publishing", stored[0].Rip, stored[0].Pub)
	}
	if stored[1].Pub != domain.PubPending {
		t.Errorf("title 1 pub = %q, want pending", stored[1].Pub)
	}
}

func TestRipWork(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")
	if err := db.SaveMapping(context.Background(), "disc-1", movieMapping(titles, 0)); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}

	work, err := db.RipWork(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("RipWork: %v", err)
	}
	if !work {
		t.Fatal("RipWork reported no work for a mapped disc")
	}

	title, err := db.ClaimRip(context.Background(), "disc-1")
	if err != nil || title == nil {
		t.Fatalf("ClaimRip: %v, %v", title, err)
	}
	if err := db.SetRipped(context.Background(), title.ID, "/file", domain.Media{Duration: time.Hour}); err != nil {
		t.Fatalf("SetRipped: %v", err)
	}
	work, err = db.RipWork(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("RipWork: %v", err)
	}
	if work {
		t.Fatal("RipWork reported work after the only title was ripped")
	}
}
