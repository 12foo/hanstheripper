package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/drive"
	"hanstheripper/internal/event"
	"hanstheripper/internal/pipeline"
	"hanstheripper/internal/store"
)

func discTestServer(t *testing.T) (http.Handler, *store.DB, *pipeline.App) {
	t.Helper()
	return discTestServerWithDrive(t, nil)
}

// discTestServerWithDrive is discTestServer with a drive the caller supplies,
// so a test can see which checks the API runs against it.
func discTestServerWithDrive(t *testing.T, drv drive.Drive) (http.Handler, *store.DB, *pipeline.App) {
	t.Helper()

	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	cfg := config.Default()
	app := pipeline.NewApp(pipeline.Deps{
		Config: config.NewStore(cfg),
		Store:  db,
		Bus:    event.New(),
		Drive:  drv,
	})

	handler := New(Options{App: app, Config: config.NewStore(cfg), Store: db})
	return handler, db, app
}

func saveTestDisc(t *testing.T, db *store.DB, logPath string) domain.Disc {
	t.Helper()

	disc := domain.Disc{
		ID:             strings.Repeat("ab", 32),
		Format:         domain.FormatDVD,
		Label:          "TESTDISC",
		State:          domain.DiscNeedsInfo,
		Reason:         domain.ReasonMapping,
		Kind:           domain.KindUnknown,
		TMDBID:         603,
		LastSeenAt:     time.Now().UTC(),
		AnalyzeLogPath: logPath,
	}
	titles := []domain.Title{
		{
			SourceFileName: "C1",
			Duration:       55*time.Minute + 12*time.Second,
			SizeBytes:      1942081536,
			Role:           domain.RoleUnknown,
			Rip:            domain.RipPending,
			Pub:            domain.PubPending,
			Info: &domain.TitleInfo{
				Chapters:   5,
				SegmentMap: []string{"1-5"},
				Angle:      1,
				Tracks: []domain.Track{
					{Kind: domain.TrackVideo, Codec: "V_MPEG2"},
					{Kind: domain.TrackAudio, Codec: "A_AC3", Language: "ger", Channels: 2, Default: true},
				},
			},
		},
	}
	if _, err := db.SaveScan(context.Background(), disc, titles); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	return disc
}

func TestListDiscsEmpty(t *testing.T) {
	handler, _, _ := discTestServer(t)

	rec, body := do(t, handler, http.MethodGet, "/api/discs", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	discs, ok := body["discs"].([]any)
	if !ok || len(discs) != 0 {
		t.Fatalf("discs = %#v, want an empty list", body["discs"])
	}
}

func TestListDiscsReturnsTitles(t *testing.T) {
	handler, db, _ := discTestServer(t)
	saveTestDisc(t, db, "")

	rec, body := do(t, handler, http.MethodGet, "/api/discs", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	discs := body["discs"].([]any)
	if len(discs) != 1 {
		t.Fatalf("got %d discs, want 1", len(discs))
	}

	disc := discs[0].(map[string]any)
	if disc["label"] != "TESTDISC" {
		t.Errorf("label = %v", disc["label"])
	}
	if disc["state"] != "needs_info" || disc["state_reason"] != "mapping" {
		t.Errorf("state = %v/%v", disc["state"], disc["state_reason"])
	}
	// The review view continues a show from an earlier disc, which it finds by
	// the TMDB id of that disc.
	if disc["tmdb_id"].(float64) != 603 {
		t.Errorf("tmdb_id = %v, want 603", disc["tmdb_id"])
	}

	titles := disc["titles"].([]any)
	if len(titles) != 1 {
		t.Fatalf("got %d titles, want 1", len(titles))
	}
	title := titles[0].(map[string]any)
	if title["source_file_name"] != "C1" {
		t.Errorf("source file name = %v", title["source_file_name"])
	}
	if title["duration_ms"].(float64) != float64((55*time.Minute + 12*time.Second).Milliseconds()) {
		t.Errorf("duration_ms = %v", title["duration_ms"])
	}
	if title["role"] != "unknown" {
		t.Errorf("role = %v", title["role"])
	}
	// The review form shows the angle, so it travels with the title list.
	if title["angle"].(float64) != 1 {
		t.Errorf("angle = %v, want 1", title["angle"])
	}

	tracks := title["tracks"].([]any)
	if len(tracks) != 2 {
		t.Fatalf("got %d tracks, want 2: %#v", len(tracks), tracks)
	}
	audio := tracks[1].(map[string]any)
	if audio["kind"] != "audio" || audio["language"] != "ger" {
		t.Errorf("audio track = %#v", audio)
	}
}

func TestGetDisc(t *testing.T) {
	handler, db, _ := discTestServer(t)
	disc := saveTestDisc(t, db, "")

	rec, body := do(t, handler, http.MethodGet, "/api/discs/"+disc.ID, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body["id"] != disc.ID {
		t.Fatalf("id = %v, want %s", body["id"], disc.ID)
	}
}

func TestGetUnknownDisc(t *testing.T) {
	handler, _, _ := discTestServer(t)

	rec, _ := do(t, handler, http.MethodGet, "/api/discs/does-not-exist", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestGetDiscLog(t *testing.T) {
	handler, db, _ := discTestServer(t)

	logPath := filepath.Join(t.TempDir(), "analyze.log")
	if err := os.WriteFile(logPath, []byte("TINFO:0,9,0,\"0:55:12\"\n"), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}
	disc := saveTestDisc(t, db, logPath)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/discs/"+disc.ID+"/log", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "TINFO") {
		t.Fatalf("body = %q", rec.Body.String())
	}
}

func TestGetTitleLogReadsTheFailedStage(t *testing.T) {
	handler, db, _ := discTestServer(t)
	disc := saveTestDisc(t, db, "")
	titles, err := db.Titles(context.Background(), disc.ID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}

	ripLog := filepath.Join(t.TempDir(), "rip.log")
	if err := os.WriteFile(ripLog, []byte("makemkv: PRGV:0,100,100\n"), 0o644); err != nil {
		t.Fatalf("write rip log: %v", err)
	}
	if err := db.SetRipFailed(context.Background(), titles[0].ID, "scratched", ripLog); err != nil {
		t.Fatalf("SetRipFailed: %v", err)
	}

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		fmt.Sprintf("/api/titles/%d/log", titles[0].ID), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "makemkv") {
		t.Fatalf("body = %q, want the rip log", rec.Body.String())
	}

	// Encoding and publishing share the pub log, and it wins once that stage
	// failed.
	encodeLog := filepath.Join(t.TempDir(), "encode.log")
	if err := os.WriteFile(encodeLog, []byte("ffmpeg: conversion failed\n"), 0o644); err != nil {
		t.Fatalf("write encode log: %v", err)
	}
	if err := db.SetEncodeFailed(context.Background(), titles[0].ID, "ffmpeg died", encodeLog); err != nil {
		t.Fatalf("SetEncodeFailed: %v", err)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		fmt.Sprintf("/api/titles/%d/log", titles[0].ID), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "ffmpeg") {
		t.Fatalf("body = %q, want the encode log", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/titles/9999/log", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown title status = %d, want 404", rec.Code)
	}

	// The payload carries the failure of the stage that failed, so the disc
	// card can show it without reading the log first.
	_, body := do(t, handler, http.MethodGet, "/api/discs/"+disc.ID, nil)
	stored := body["titles"].([]any)[0].(map[string]any)
	if stored["pub_error"] != "ffmpeg died" || stored["pub_log_path"] != encodeLog {
		t.Errorf("title payload = %v", stored)
	}
}

func TestScanRequestsAScan(t *testing.T) {
	handler, _, app := discTestServer(t)

	rec, body := do(t, handler, http.MethodPost, "/api/discs/scan", nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	if body["scanning"] != true {
		t.Fatalf("body = %#v", body)
	}
	if !app.ScanStatus().Pending {
		t.Fatal("the scan request was not remembered")
	}
}

func TestDriveWithoutADrive(t *testing.T) {
	handler, _, _ := discTestServer(t)

	rec, body := do(t, handler, http.MethodGet, "/api/drive", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body["present"] != false {
		t.Fatalf("present = %v, want false", body["present"])
	}
	if body["present_error"] == "" {
		t.Fatal("no reason was reported for the missing drive")
	}
}

// readoutDrive answers the two presence checks with different results, so a
// test can see which one the readout used.
type readoutDrive struct {
	opened int
}

func (d *readoutDrive) Device() string { return "/dev/fake" }

func (d *readoutDrive) Present(ctx context.Context) (bool, error) {
	d.opened++
	return true, nil
}

func (d *readoutDrive) Media(ctx context.Context) (bool, error) { return true, nil }

func (d *readoutDrive) WithMount(ctx context.Context, fn func(root string) error) error {
	return nil
}

func (d *readoutDrive) Eject(ctx context.Context) error { return nil }

// TestDriveStatusDoesNotOpenTheDevice guards the reason the readout asks udev:
// opening the block device makes many drives load the tray, which pulls a disc
// that was just ejected back in.
func TestDriveStatusDoesNotOpenTheDevice(t *testing.T) {
	drv := &readoutDrive{}
	handler, _, _ := discTestServerWithDrive(t, drv)

	rec, body := do(t, handler, http.MethodGet, "/api/drive", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body["present"] != true {
		t.Fatalf("present = %v, want true", body["present"])
	}
	if drv.opened != 0 {
		t.Fatalf("the readout asked the device %d times", drv.opened)
	}
}

func TestEventStreamDeliversEvents(t *testing.T) {
	handler, _, app := discTestServer(t)

	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
	recorder := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(recorder, request)
	}()

	// Give the handler a moment to subscribe, then publish.
	time.Sleep(50 * time.Millisecond)
	app.Bus().Publish(event.Event{
		Type:   event.DiscChanged,
		DiscID: "abc",
		At:     time.Now().UTC(),
	})
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done

	body := recorder.Body.String()
	if !strings.Contains(body, "event: disc_changed") {
		t.Fatalf("stream did not carry the event: %q", body)
	}
	if !strings.Contains(body, `"disc_id":"abc"`) {
		t.Fatalf("event payload has no disc id: %q", body)
	}
}
