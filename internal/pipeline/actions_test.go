package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/ffmpeg"
)

// blockingEncoder stays inside Encode until its context is canceled. It makes
// the reset action wait for a running title instead of resetting the row
// underneath the worker.
type blockingEncoder struct {
	once    sync.Once
	started chan struct{}
	stopped chan struct{}
}

func newBlockingEncoder() *blockingEncoder {
	return &blockingEncoder{
		started: make(chan struct{}),
		stopped: make(chan struct{}),
	}
}

func (e *blockingEncoder) IsReady() error                              { return nil }
func (e *blockingEncoder) Version(ctx context.Context) (string, error) { return "ffmpeg fake", nil }
func (e *blockingEncoder) CheckPreset(ctx context.Context, preset ffmpeg.Preset) error {
	return nil
}

func (e *blockingEncoder) Encode(ctx context.Context, spec ffmpeg.EncodeSpec) (ffmpeg.EncodeResult, error) {
	e.once.Do(func() { close(e.started) })
	<-ctx.Done()
	close(e.stopped)
	return ffmpeg.EncodeResult{}, ctx.Err()
}

func TestResetDiscStopsTheWorkAndRemovesTheStagingDirectory(t *testing.T) {
	enc := newBlockingEncoder()
	app, db, cfg := testEncodeApp(t, enc)
	discID, titleID := prepareRippedTitle(t, db, cfg)

	stop := runEncoder(t, app)
	defer stop()
	app.Wake()

	select {
	case <-enc.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the encoder did not start")
	}

	if err := app.ResetDisc(context.Background(), discID); err != nil {
		t.Fatalf("ResetDisc: %v", err)
	}

	select {
	case <-enc.stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("ResetDisc returned without the encode leaving Encode")
	}

	if _, err := os.Stat(filepath.Join(cfg.StagingDir, discID)); !os.IsNotExist(err) {
		t.Fatalf("the staging directory still exists: %v", err)
	}

	disc, err := db.Disc(context.Background(), discID)
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscNeedsInfo || disc.Reason != domain.ReasonMapping {
		t.Errorf("state = %s/%s, want needs_info/mapping", disc.State, disc.Reason)
	}
	if disc.Kind != domain.KindUnknown || disc.Title != "" || disc.SelectionRule != "" {
		t.Errorf("the mapping survived: %+v", disc)
	}

	title, err := db.Title(context.Background(), titleID)
	if err != nil {
		t.Fatalf("Title: %v", err)
	}
	if title.Role != domain.RoleUnknown {
		t.Errorf("role = %q, want unknown", title.Role)
	}
	if title.Rip != domain.RipPending || title.Pub != domain.PubPending {
		t.Errorf("states = %s/%s, want pending/pending", title.Rip, title.Pub)
	}
	if title.RipAttempt != 0 || title.PubAttempt != 0 {
		t.Errorf("attempts = %d/%d, want a fresh pair", title.RipAttempt, title.PubAttempt)
	}
	if title.OutPath != "" || title.RipPath != "" {
		t.Errorf("paths survived: rip %q, out %q", title.RipPath, title.OutPath)
	}
}

func TestResetDiscRefusesAnUnmappedDisc(t *testing.T) {
	app, db, cfg := testEncodeApp(t, &fakeEncoder{})
	discID := "disc-1"

	disc := domain.Disc{
		ID:         discID,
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

	if err := app.ResetDisc(context.Background(), discID); err == nil {
		t.Fatal("ResetDisc accepted a disc without a mapping")
	}

	stored, err := db.Disc(context.Background(), discID)
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if stored.State != domain.DiscNeedsInfo {
		t.Errorf("state = %q, want the disc left alone", stored.State)
	}
	if _, err := os.Stat(filepath.Join(cfg.StagingDir, discID)); !os.IsNotExist(err) {
		t.Errorf("the refused reset left a staging directory: %v", err)
	}
}
