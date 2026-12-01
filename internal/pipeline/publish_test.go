package pipeline

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/event"
	"hanstheripper/internal/store"
)

func testPublishApp(t *testing.T, cfg config.Config) (*App, *store.DB) {
	t.Helper()

	db, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	app := NewApp(Deps{
		Config: config.NewStore(cfg),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store:  db,
		Bus:    event.New(),
	})
	return app, db
}

func testPublishConfig(t *testing.T) config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.DBPath = filepath.Join(t.TempDir(), "test.db")
	cfg.StagingDir = filepath.Join(t.TempDir(), "staging")
	cfg.MoviesRoot = filepath.Join(t.TempDir(), "movies")
	cfg.TVRoot = filepath.Join(t.TempDir(), "tv")
	return cfg
}

// prepareEncodedTitle writes a mapped disc whose main title is ripped and
// encoded, with the encoded file in the staging out directory.
func prepareEncodedTitle(t *testing.T, db *store.DB, cfg config.Config, outPath string) (string, int64) {
	t.Helper()
	ctx := context.Background()

	disc := domain.Disc{
		ID:         "disc-1",
		Format:     domain.FormatBluRay,
		Label:      "TESTDISC",
		State:      domain.DiscNeedsInfo,
		Reason:     domain.ReasonMapping,
		Kind:       domain.KindUnknown,
		LastSeenAt: time.Now().UTC(),
	}
	titles := []domain.Title{{
		SourceFileName: "00800.mpls",
		Duration:       time.Hour,
		SizeBytes:      1000,
		Role:           domain.RoleUnknown,
		Rip:            domain.RipPending,
		Pub:            domain.PubPending,
	}}
	if _, err := db.SaveScan(ctx, disc, titles); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	stored, err := db.Titles(ctx, "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if err := db.SaveMapping(ctx, "disc-1", store.DiscMapping{
		Kind:          domain.KindMovie,
		Title:         "Heat",
		Year:          1995,
		SelectionRule: "+sel:all",
		State:         domain.DiscReady,
		Titles:        []store.TitleMapping{{ID: stored[0].ID, Role: domain.RoleMain, OutPath: outPath}},
	}); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}

	ripPath := filepath.Join(cfg.StagingDir, "disc-1", "titles",
		strconv.FormatInt(stored[0].ID, 10), "title_t00.mkv")
	if err := os.MkdirAll(filepath.Dir(ripPath), 0o755); err != nil {
		t.Fatalf("create the ripped file: %v", err)
	}
	if err := os.WriteFile(ripPath, []byte("rip"), 0o644); err != nil {
		t.Fatalf("write the ripped file: %v", err)
	}
	if err := db.SetRipped(ctx, stored[0].ID, ripPath, sourceMedia()); err != nil {
		t.Fatalf("SetRipped: %v", err)
	}
	if err := db.SetEncoded(ctx, stored[0].ID); err != nil {
		t.Fatalf("SetEncoded: %v", err)
	}

	source := encodedPath(cfg.StagingDir, "disc-1", stored[0].ID)
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatalf("create the encoded directory: %v", err)
	}
	if err := os.WriteFile(source, []byte("source"), 0o644); err != nil {
		t.Fatalf("write the encoded file: %v", err)
	}
	return "disc-1", stored[0].ID
}

func runPublisher(t *testing.T, app *App) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- newPublisher(app).Run(ctx) }()
	return func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("publish worker: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the publish worker did not stop")
		}
	}
}

func waitForDiscState(t *testing.T, db *store.DB, discID string, want domain.DiscState) domain.Disc {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		disc, err := db.Disc(context.Background(), discID)
		if err != nil {
			t.Fatalf("Disc: %v", err)
		}
		if disc.State == want {
			return *disc
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the disc did not reach state %q", want)
	return domain.Disc{}
}

func waitForPathGone(t *testing.T, path string) {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s still exists", path)
}

func TestPublisherCopiesTheFileAndFinishesTheDisc(t *testing.T) {
	cfg := testPublishConfig(t)
	app, db := testPublishApp(t, cfg)
	outPath := filepath.Join(cfg.MoviesRoot, "Heat (1995)", "Heat (1995).mkv")
	discID, titleID := prepareEncodedTitle(t, db, cfg, outPath)

	stop := runPublisher(t, app)
	defer stop()
	app.Wake()

	waitForDiscState(t, db, discID, domain.DiscDone)

	content, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("the published file does not exist: %v", err)
	}
	if string(content) != "source" {
		t.Errorf("published content = %q, want the encoded file's bytes", content)
	}
	temporary := publishTemporaryPath(outPath, titleID)
	if _, err := os.Stat(temporary); !os.IsNotExist(err) {
		t.Errorf("the temporary file survived the rename: %v", err)
	}
	waitForPathGone(t, encodedPath(cfg.StagingDir, discID, titleID))
	waitForPathGone(t, filepath.Join(cfg.StagingDir, discID))

	titles, err := db.Titles(context.Background(), discID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if titles[0].Pub != domain.PubPublished {
		t.Errorf("pub state = %q, want published", titles[0].Pub)
	}
	if titles[0].PublishedPath != outPath {
		t.Errorf("published path = %q, want %q", titles[0].PublishedPath, outPath)
	}
	if titles[0].PubLogPath == "" {
		t.Error("the publish log path was not recorded")
	}
}

func TestPublisherLeavesACollisionForTheOperator(t *testing.T) {
	cfg := testPublishConfig(t)
	app, db := testPublishApp(t, cfg)
	outPath := filepath.Join(cfg.MoviesRoot, "Heat (1995)", "Heat (1995).mkv")
	discID, titleID := prepareEncodedTitle(t, db, cfg, outPath)

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatalf("create the library directory: %v", err)
	}
	if err := os.WriteFile(outPath, []byte("old"), 0o644); err != nil {
		t.Fatalf("write the existing library file: %v", err)
	}

	stop := runPublisher(t, app)
	defer stop()
	app.Wake()

	title := waitForTitlePub(t, db, discID, domain.PubFailed)
	if title.PubAttempt != 1 {
		t.Errorf("attempt = %d, want 1: a collision is not retried", title.PubAttempt)
	}
	if !strings.Contains(title.PubError, "already exists") {
		t.Errorf("pub error = %q", title.PubError)
	}

	content, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("the existing file disappeared: %v", err)
	}
	if string(content) != "old" {
		t.Errorf("the existing file was overwritten: %q", content)
	}
	if _, err := os.Stat(encodedPath(cfg.StagingDir, discID, titleID)); err != nil {
		t.Errorf("the encoded file was removed on a collision: %v", err)
	}

	disc, err := db.Disc(context.Background(), discID)
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscActive {
		t.Errorf("disc state = %q, want active for a failed title", disc.State)
	}
}

func TestPublisherRetriesThreeTimes(t *testing.T) {
	cfg := testPublishConfig(t)
	app, db := testPublishApp(t, cfg)

	// A regular file where the target directory should be makes every attempt
	// fail without touching anything.
	blocker := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("write the blocker: %v", err)
	}
	outPath := filepath.Join(blocker, "Heat (1995).mkv")
	discID, _ := prepareEncodedTitle(t, db, cfg, outPath)

	stop := runPublisher(t, app)
	defer stop()
	app.Wake()

	title := waitForTitlePub(t, db, discID, domain.PubFailed)
	if title.PubAttempt != store.PubAttemptLimit {
		t.Errorf("attempt = %d, want %d", title.PubAttempt, store.PubAttemptLimit)
	}
	if title.PubError == "" {
		t.Error("the failure has no message")
	}
}

func TestPublisherResumesInterruptedPublishes(t *testing.T) {
	cases := []struct {
		name        string
		destination bool
		temporary   bool
		want        string
	}{
		{
			// The rename happened before the row was recorded. The file in
			// the library is the one this publish produced.
			name: "the rename already happened", destination: true, want: "old",
		},
		{
			name: "only the rename is missing", destination: true, temporary: true, want: "copied",
		},
		{
			name: "the copy is incomplete", temporary: true, want: "source",
		},
		{
			name: "the publish had not started", want: "source",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := testPublishConfig(t)
			app, db := testPublishApp(t, cfg)
			outPath := filepath.Join(cfg.MoviesRoot, "Heat (1995)", "Heat (1995).mkv")
			discID, titleID := prepareEncodedTitle(t, db, cfg, outPath)

			// Claim the row, which is what a crash leaves behind: the state
			// publishing, with whatever the copy had written so far.
			title, err := db.ClaimPublish(context.Background())
			if err != nil || title == nil {
				t.Fatalf("ClaimPublish: %v, %v", title, err)
			}
			if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if c.destination {
				if err := os.WriteFile(outPath, []byte("old"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if c.temporary {
				temporary := publishTemporaryPath(outPath, titleID)
				if err := os.WriteFile(temporary, []byte("copied"), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			stop := runPublisher(t, app)
			defer stop()
			app.Wake()

			waitForDiscState(t, db, discID, domain.DiscDone)
			content, err := os.ReadFile(outPath)
			if err != nil {
				t.Fatalf("the published file does not exist: %v", err)
			}
			if string(content) != c.want {
				t.Errorf("published content = %q, want %q", content, c.want)
			}
		})
	}
}

func TestPublisherPrunesCompletedHistoryAtStartup(t *testing.T) {
	cfg := testPublishConfig(t)
	app, db := testPublishApp(t, cfg)
	ctx := context.Background()

	const total = store.HistoryLimit + 2
	for i := 0; i < total; i++ {
		discID := fmt.Sprintf("done-%02d", i)
		disc := domain.Disc{
			ID:         discID,
			Format:     domain.FormatDVD,
			Label:      discID,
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
			t.Fatalf("SaveScan %s: %v", discID, err)
		}
		stored, err := db.Titles(ctx, discID)
		if err != nil {
			t.Fatalf("Titles %s: %v", discID, err)
		}
		outPath := filepath.Join(cfg.MoviesRoot, discID, discID+".mkv")
		if err := db.SaveMapping(ctx, discID, store.DiscMapping{
			Kind:          domain.KindMovie,
			Title:         discID,
			SelectionRule: "+sel:all",
			State:         domain.DiscReady,
			Titles:        []store.TitleMapping{{ID: stored[0].ID, Role: domain.RoleMain, OutPath: outPath}},
		}); err != nil {
			t.Fatalf("SaveMapping %s: %v", discID, err)
		}
		if err := db.SetRipped(ctx, stored[0].ID, filepath.Join(cfg.StagingDir, discID, "title.mkv"), sourceMedia()); err != nil {
			t.Fatalf("SetRipped %s: %v", discID, err)
		}
		if err := db.SetEncoded(ctx, stored[0].ID); err != nil {
			t.Fatalf("SetEncoded %s: %v", discID, err)
		}
		if err := db.SetPublished(ctx, stored[0].ID, outPath); err != nil {
			t.Fatalf("SetPublished %s: %v", discID, err)
		}

		staging := filepath.Join(cfg.StagingDir, discID)
		if err := os.MkdirAll(staging, 0o755); err != nil {
			t.Fatalf("create staging %s: %v", discID, err)
		}
		if err := os.WriteFile(filepath.Join(staging, "leftover.log"), []byte("log"), 0o644); err != nil {
			t.Fatalf("write staging %s: %v", discID, err)
		}
	}

	stop := runPublisher(t, app)
	defer stop()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		discs, err := db.ListDiscs(ctx, domain.DiscDone)
		if err != nil {
			t.Fatalf("ListDiscs: %v", err)
		}
		if len(discs) == store.HistoryLimit {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	discs, err := db.ListDiscs(ctx, domain.DiscDone)
	if err != nil {
		t.Fatalf("ListDiscs: %v", err)
	}
	if len(discs) != store.HistoryLimit {
		t.Fatalf("got %d completed discs, want %d", len(discs), store.HistoryLimit)
	}
	for _, id := range []string{"done-00", "done-01"} {
		if _, err := db.Disc(ctx, id); !store.IsNotFound(err) {
			t.Errorf("Disc(%s) error = %v, want not found", id, err)
		}
		waitForPathGone(t, filepath.Join(cfg.StagingDir, id))
	}
}

func TestPublisherRemovesLeftoverStagingAtStartup(t *testing.T) {
	cfg := testPublishConfig(t)
	app, db := testPublishApp(t, cfg)
	outPath := filepath.Join(cfg.MoviesRoot, "Heat (1995)", "Heat (1995).mkv")
	discID, _ := prepareEncodedTitle(t, db, cfg, outPath)

	// Finish the publish behind the stage's back, as a crash between the
	// database update and the cleanup would.
	title, err := db.ClaimPublish(context.Background())
	if err != nil || title == nil {
		t.Fatalf("ClaimPublish: %v, %v", title, err)
	}
	if err := db.SetPublished(context.Background(), title.ID, outPath); err != nil {
		t.Fatalf("SetPublished: %v", err)
	}
	staging := filepath.Join(cfg.StagingDir, discID)
	if _, err := os.Stat(staging); err != nil {
		t.Fatalf("the staging directory is missing before the test: %v", err)
	}

	stop := runPublisher(t, app)
	defer stop()

	waitForPathGone(t, staging)
}
