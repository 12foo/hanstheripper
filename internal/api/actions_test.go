package api

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/event"
	"hanstheripper/internal/pipeline"
	"hanstheripper/internal/store"
)

func actionTestServer(t *testing.T) (http.Handler, *store.DB, config.Config) {
	t.Helper()

	dir := t.TempDir()
	cfg := config.Default()
	cfg.DBPath = filepath.Join(dir, "test.db")
	cfg.StagingDir = filepath.Join(dir, "staging")
	cfg.MoviesRoot = filepath.Join(dir, "movies")

	db, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	cfgStore := config.NewStore(cfg)
	app := pipeline.NewApp(pipeline.Deps{
		Config: cfgStore,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store:  db,
		Bus:    event.New(),
	})
	handler := New(Options{App: app, Config: cfgStore, Store: db})
	return handler, db, cfg
}

// saveActionDisc records a mapped disc with one produced title per source,
// which is the state the retry action is exercised from after the tests move
// a title on.
func saveActionDisc(t *testing.T, db *store.DB, cfg config.Config, id string, sources ...string) (string, []int64) {
	t.Helper()
	ctx := context.Background()
	if len(sources) == 0 {
		sources = []string{"C1"}
	}

	disc := domain.Disc{
		ID:         id,
		Format:     domain.FormatDVD,
		Label:      "ACTIONS",
		State:      domain.DiscNeedsInfo,
		Reason:     domain.ReasonMapping,
		Kind:       domain.KindUnknown,
		LastSeenAt: time.Now().UTC(),
	}
	var titles []domain.Title
	for _, source := range sources {
		titles = append(titles, domain.Title{
			SourceFileName: source,
			Duration:       time.Hour,
			SizeBytes:      100,
			Role:           domain.RoleUnknown,
			Rip:            domain.RipPending,
			Pub:            domain.PubPending,
		})
	}
	if _, err := db.SaveScan(ctx, disc, titles); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	stored, err := db.Titles(ctx, id)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}

	mapping := store.DiscMapping{
		Kind:          domain.KindMovie,
		Title:         "Heat",
		Year:          1995,
		SelectionRule: "+sel:all",
		State:         domain.DiscReady,
	}
	ids := make([]int64, 0, len(stored))
	for i, title := range stored {
		stem := fmt.Sprintf("Film %d (1995)", i+1)
		mapping.Titles = append(mapping.Titles, store.TitleMapping{
			ID:      title.ID,
			Role:    domain.RoleMain,
			OutPath: filepath.Join(cfg.MoviesRoot, stem, stem+".mkv"),
		})
		ids = append(ids, title.ID)
	}
	if err := db.SaveMapping(ctx, id, mapping); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}
	return id, ids
}

func ripTitle(t *testing.T, db *store.DB, cfg config.Config, discID string) domain.Title {
	t.Helper()
	ctx := context.Background()

	title, err := db.ClaimRip(ctx, discID)
	if err != nil || title == nil {
		t.Fatalf("ClaimRip: %v, %v", title, err)
	}
	ripPath := filepath.Join(cfg.StagingDir, discID, "titles",
		strconv.FormatInt(title.ID, 10), "title.mkv")
	if err := os.MkdirAll(filepath.Dir(ripPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ripPath, []byte("rip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := db.SetRipped(ctx, title.ID, ripPath, domain.Media{Duration: time.Hour, SizeBytes: 10}); err != nil {
		t.Fatalf("SetRipped: %v", err)
	}
	return *title
}

func encodeTitle(t *testing.T, db *store.DB) domain.Title {
	t.Helper()
	title, err := db.ClaimEncode(context.Background())
	if err != nil || title == nil {
		t.Fatalf("ClaimEncode: %v, %v", title, err)
	}
	if err := db.SetEncoded(context.Background(), title.ID); err != nil {
		t.Fatalf("SetEncoded: %v", err)
	}
	return *title
}

func encodedFilePath(cfg config.Config, discID string, titleID int64) string {
	return filepath.Join(cfg.StagingDir, discID, "out", strconv.FormatInt(titleID, 10)+".mkv")
}

func TestRetryRipTitle(t *testing.T) {
	handler, db, cfg := actionTestServer(t)
	discID, ids := saveActionDisc(t, db, cfg, "disc-1")
	titleID := ids[0]
	if _, err := db.ClaimRip(context.Background(), discID); err != nil {
		t.Fatalf("ClaimRip: %v", err)
	}
	if err := db.SetRipFailed(context.Background(), titleID, "scratched", "/log"); err != nil {
		t.Fatalf("SetRipFailed: %v", err)
	}

	rec, body := do(t, handler, http.MethodPost, "/api/titles/"+strconv.FormatInt(titleID, 10)+"/retry", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if body["retried"].(float64) != 1 {
		t.Errorf("body = %#v", body)
	}

	stored, err := db.Title(context.Background(), titleID)
	if err != nil {
		t.Fatalf("Title: %v", err)
	}
	if stored.Rip != domain.RipPending || stored.RipAttempt != 0 || stored.RipError != "" {
		t.Errorf("title = %+v, want a fresh pending rip", stored)
	}
}

func TestRetryEncodeTitle(t *testing.T) {
	handler, db, cfg := actionTestServer(t)
	discID, _ := saveActionDisc(t, db, cfg, "disc-1")
	ripTitle(t, db, cfg, discID)
	title, err := db.ClaimEncode(context.Background())
	if err != nil || title == nil {
		t.Fatalf("ClaimEncode: %v, %v", title, err)
	}
	if err := db.SetEncodeFailed(context.Background(), title.ID, "ffmpeg died", "/log"); err != nil {
		t.Fatalf("SetEncodeFailed: %v", err)
	}

	// No encoded file is on disk, so the title is encoded again.
	rec, _ := do(t, handler, http.MethodPost, "/api/titles/"+strconv.FormatInt(title.ID, 10)+"/retry", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	stored, err := db.Title(context.Background(), title.ID)
	if err != nil {
		t.Fatalf("Title: %v", err)
	}
	if stored.Pub != domain.PubPending || stored.PubAttempt != 0 || stored.PubError != "" {
		t.Errorf("title = %+v, want a fresh pending encode", stored)
	}
	if stored.Rip != domain.RipDone {
		t.Errorf("rip = %s, want the rip kept", stored.Rip)
	}
}

func TestRetryPublishReusesTheEncodedFile(t *testing.T) {
	handler, db, cfg := actionTestServer(t)
	discID, _ := saveActionDisc(t, db, cfg, "disc-1")
	ripTitle(t, db, cfg, discID)
	encoded := encodeTitle(t, db)

	encodedPath := encodedFilePath(cfg, discID, encoded.ID)
	if err := os.MkdirAll(filepath.Dir(encodedPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(encodedPath, []byte("encoded"), 0o644); err != nil {
		t.Fatal(err)
	}
	publishing, err := db.ClaimPublish(context.Background())
	if err != nil || publishing == nil {
		t.Fatalf("ClaimPublish: %v, %v", publishing, err)
	}
	if err := db.SetPublishFailed(context.Background(), publishing.ID, "disk full", "/log"); err != nil {
		t.Fatalf("SetPublishFailed: %v", err)
	}

	rec, _ := do(t, handler, http.MethodPost, "/api/titles/"+strconv.FormatInt(encoded.ID, 10)+"/retry", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	stored, err := db.Title(context.Background(), encoded.ID)
	if err != nil {
		t.Fatalf("Title: %v", err)
	}
	// The encoded file is still there, so the publisher gets the title again
	// and the encoder is not involved.
	if stored.Pub != domain.PubEncoded || stored.PubAttempt != 0 {
		t.Errorf("pub = %s, attempt %d; want encoded, 0", stored.Pub, stored.PubAttempt)
	}
}

func TestRetryRejectsATitleThatHasNotFailed(t *testing.T) {
	handler, db, cfg := actionTestServer(t)
	_, ids := saveActionDisc(t, db, cfg, "disc-1")

	rec, _ := do(t, handler, http.MethodPost, "/api/titles/"+strconv.FormatInt(ids[0], 10)+"/retry", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
}

func TestRetryUnknownTitle(t *testing.T) {
	handler, _, _ := actionTestServer(t)

	rec, _ := do(t, handler, http.MethodPost, "/api/titles/999/retry", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}

	rec, _ = do(t, handler, http.MethodPost, "/api/titles/not-a-number/retry", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestRetryDiscRetriesEveryFailedTitle(t *testing.T) {
	handler, db, cfg := actionTestServer(t)
	discID, ids := saveActionDisc(t, db, cfg, "disc-1", "C1", "C2")

	// The first title fails its rip, the second one comes through.
	failed, err := db.ClaimRip(context.Background(), discID)
	if err != nil || failed == nil {
		t.Fatalf("ClaimRip: %v, %v", failed, err)
	}
	if err := db.SetRipFailed(context.Background(), failed.ID, "scratched", "/log"); err != nil {
		t.Fatalf("SetRipFailed: %v", err)
	}
	ripped := ripTitle(t, db, cfg, discID)

	rec, body := do(t, handler, http.MethodPost, "/api/discs/"+discID+"/retry", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if body["retried"].(float64) != 1 {
		t.Errorf("retried = %v, want 1", body["retried"])
	}

	stored, err := db.Title(context.Background(), ids[0])
	if err != nil {
		t.Fatalf("Title: %v", err)
	}
	if stored.Rip != domain.RipPending {
		t.Errorf("rip = %s, want pending", stored.Rip)
	}
	succeeded, err := db.Title(context.Background(), ripped.ID)
	if err != nil {
		t.Fatalf("Title: %v", err)
	}
	if succeeded.Rip != domain.RipDone {
		t.Errorf("the title that did not fail is %s, want ripped", succeeded.Rip)
	}
}

func TestRetryDiscWithoutFailures(t *testing.T) {
	handler, db, cfg := actionTestServer(t)
	discID, _ := saveActionDisc(t, db, cfg, "disc-1")

	rec, _ := do(t, handler, http.MethodPost, "/api/discs/"+discID+"/retry", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}

	rec, _ = do(t, handler, http.MethodPost, "/api/discs/does-not-exist/retry", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestDeleteDiscRemovesTheRecordAndWorkingFiles(t *testing.T) {
	handler, db, cfg := actionTestServer(t)
	discID, ids := saveActionDisc(t, db, cfg, "disc-1")

	staging := filepath.Join(cfg.StagingDir, discID, "out")
	if err := os.MkdirAll(staging, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "1.log"), []byte("log"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec, _ := do(t, handler, http.MethodDelete, "/api/discs/"+discID, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body.String())
	}

	if _, err := db.Disc(context.Background(), discID); !store.IsNotFound(err) {
		t.Fatalf("Disc error = %v, want not found", err)
	}
	if _, err := db.Title(context.Background(), ids[0]); !store.IsNotFound(err) {
		t.Fatalf("Title error = %v, want not found", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.StagingDir, discID)); !os.IsNotExist(err) {
		t.Fatalf("the staging directory still exists: %v", err)
	}

	rec, _ = do(t, handler, http.MethodDelete, "/api/discs/"+discID, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second delete status = %d, want 404", rec.Code)
	}
}

func TestDeleteDiscRefusesWhileWorkRuns(t *testing.T) {
	handler, db, _ := actionTestServer(t)

	disc := domain.Disc{
		ID:         "busy-disc",
		Format:     domain.FormatDVD,
		Label:      "BUSY",
		State:      domain.DiscActive,
		Kind:       domain.KindUnknown,
		LastSeenAt: time.Now().UTC(),
	}
	titles := []domain.Title{{
		SourceFileName: "C1",
		Duration:       time.Hour,
		SizeBytes:      100,
		Role:           domain.RoleUnknown,
		Rip:            domain.RipRunning,
		Pub:            domain.PubPending,
	}}
	if _, err := db.SaveScan(context.Background(), disc, titles); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}

	rec, body := do(t, handler, http.MethodDelete, "/api/discs/"+disc.ID, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	if body["error"] == nil {
		t.Errorf("body = %#v, want a message", body)
	}
	if _, err := db.Disc(context.Background(), disc.ID); err != nil {
		t.Fatalf("the disc was deleted anyway: %v", err)
	}
}

func TestDeleteUnknownDisc(t *testing.T) {
	handler, _, _ := actionTestServer(t)

	rec, _ := do(t, handler, http.MethodDelete, "/api/discs/does-not-exist", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestResetDiscRemovesTheWorkingFilesAndTheMapping(t *testing.T) {
	handler, db, cfg := actionTestServer(t)
	discID, ids := saveActionDisc(t, db, cfg, "disc-1")

	staging := filepath.Join(cfg.StagingDir, discID, "out")
	if err := os.MkdirAll(staging, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "1.log"), []byte("log"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec, _ := do(t, handler, http.MethodPost, "/api/discs/"+discID+"/reset", nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body.String())
	}

	disc, err := db.Disc(context.Background(), discID)
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscNeedsInfo || disc.Reason != domain.ReasonMapping {
		t.Errorf("state = %s/%s, want needs_info/mapping", disc.State, disc.Reason)
	}
	if disc.Kind != domain.KindUnknown || disc.Title != "" {
		t.Errorf("the mapping survived: %+v", disc)
	}

	title, err := db.Title(context.Background(), ids[0])
	if err != nil {
		t.Fatalf("Title: %v", err)
	}
	if title.Role != domain.RoleUnknown || title.Rip != domain.RipPending || title.Pub != domain.PubPending {
		t.Errorf("title = %+v, want the scanned state", title)
	}
	if _, err := os.Stat(filepath.Join(cfg.StagingDir, discID)); !os.IsNotExist(err) {
		t.Fatalf("the staging directory still exists: %v", err)
	}
}

func TestResetDiscRefusesWithoutAMapping(t *testing.T) {
	handler, db, _ := actionTestServer(t)

	disc := domain.Disc{
		ID:         "disc-1",
		Format:     domain.FormatDVD,
		Label:      "TESTDISC",
		State:      domain.DiscNeedsInfo,
		Reason:     domain.ReasonMapping,
		Kind:       domain.KindUnknown,
		LastSeenAt: time.Now().UTC(),
	}
	titles := []domain.Title{{
		SourceFileName: "C1",
		Duration:       time.Hour,
		SizeBytes:      100,
		Role:           domain.RoleUnknown,
		Rip:            domain.RipPending,
		Pub:            domain.PubPending,
	}}
	if _, err := db.SaveScan(context.Background(), disc, titles); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}

	rec, body := do(t, handler, http.MethodPost, "/api/discs/"+disc.ID+"/reset", nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	if body["error"] == nil {
		t.Errorf("body = %#v, want a message", body)
	}
}

func TestResetUnknownDisc(t *testing.T) {
	handler, _, _ := actionTestServer(t)

	rec, _ := do(t, handler, http.MethodPost, "/api/discs/does-not-exist/reset", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}
