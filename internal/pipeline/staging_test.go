package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hanstheripper/internal/domain"
)

func TestSweepOrphanedStagingRemovesOnlyUnreferencedDiscDirectories(t *testing.T) {
	app, db, cfg := testEncodeApp(t, &fakeEncoder{})
	ctx := context.Background()

	knownID := strings.Repeat("a", 64)
	disc := domain.Disc{
		ID:         knownID,
		Format:     domain.FormatDVD,
		Label:      "KNOWN",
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
	if _, err := db.SaveScan(ctx, disc, titles); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}

	orphanID := strings.Repeat("b", 64)
	writeTestFile(t, filepath.Join(cfg.StagingDir, knownID, "titles", "1", "title.mkv"))
	writeTestFile(t, filepath.Join(cfg.StagingDir, orphanID, "titles", "2", "title.mkv"))

	// A directory that is not shaped like a disc id, a directory with
	// upper-case hex, and a regular file with a valid id name all belong to
	// someone else. The sweep must leave them alone.
	foreign := filepath.Join(cfg.StagingDir, "keep-me")
	upper := filepath.Join(cfg.StagingDir, strings.Repeat("A", 64))
	hashFile := filepath.Join(cfg.StagingDir, strings.Repeat("c", 64))
	writeTestFile(t, filepath.Join(foreign, "notes.txt"))
	if err := os.MkdirAll(upper, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hashFile, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}

	app.sweepOrphanedStaging(ctx)

	if _, err := os.Stat(filepath.Join(cfg.StagingDir, orphanID)); !os.IsNotExist(err) {
		t.Fatalf("the orphaned directory still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.StagingDir, knownID, "titles", "1", "title.mkv")); err != nil {
		t.Fatalf("the staging directory of a known disc was removed: %v", err)
	}
	for _, path := range []string{foreign, upper, hashFile} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("the sweep touched %s: %v", path, err)
		}
	}
}

func writeTestFile(t *testing.T, path string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStartupRemovesOrphanedStaging(t *testing.T) {
	drv := &ripDrive{}
	app, _, cfg := testRipApp(t, drv, &ripMakeMKV{}, fakeProber{})

	orphanID := strings.Repeat("b", 64)
	orphan := filepath.Join(cfg.StagingDir, orphanID)
	writeTestFile(t, filepath.Join(orphan, "analyze.log"))

	stop := runApp(t, app)
	defer stop()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(orphan); os.IsNotExist(err) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the orphaned staging directory still exists: %s", orphan)
}
