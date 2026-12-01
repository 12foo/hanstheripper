package pipeline

import (
	"context"
	"errors"
	"testing"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
)

func testApp() *App {
	initial := config.Config{DBPath: "/db", EncodeWorkers: 1}
	return NewApp(Deps{Config: config.NewStore(initial)})
}

func TestReloadReplacesTheConfiguration(t *testing.T) {
	app := testApp()

	next := app.Config()
	next.EncodeWorkers = 3
	if err := app.Reload(next); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if got := app.Config().EncodeWorkers; got != 3 {
		t.Fatalf("EncodeWorkers = %d, want 3", got)
	}
}

func TestReloadRequiresRestartForDatabasePath(t *testing.T) {
	app := testApp()

	next := app.Config()
	next.DBPath = "/other"
	err := app.Reload(next)
	if !errors.Is(err, ErrRestartRequired) {
		t.Fatalf("Reload error = %v, want ErrRestartRequired", err)
	}
	if got := app.Config().DBPath; got != "/db" {
		t.Fatalf("DBPath = %q, want the running path", got)
	}
}

func TestReloadRefusesWhileWorkIsRunning(t *testing.T) {
	app := testApp()

	next := app.Config()
	next.EncodeWorkers = 2

	if !app.beginWork() {
		t.Fatal("beginWork refused while no reload is in progress")
	}
	if err := app.Reload(next); !errors.Is(err, ErrWorkersRunning) {
		t.Fatalf("Reload error = %v, want ErrWorkersRunning", err)
	}
	if got := app.Config().EncodeWorkers; got != 1 {
		t.Fatalf("EncodeWorkers changed while work was running: %d", got)
	}

	app.endWork()
	if err := app.Reload(next); err != nil {
		t.Fatalf("Reload after work finished: %v", err)
	}
}

func TestReloadBuildsDriversForTheNewConfiguration(t *testing.T) {
	initial := config.Config{DBPath: "/db", EncodeWorkers: 1}
	store := config.NewStore(initial)
	calls := 0
	app := NewApp(Deps{
		Config: store,
		BuildDrivers: func(cfg config.Config) Drivers {
			calls++
			if cfg.EncodeWorkers != 2 {
				t.Errorf("BuildDrivers got EncodeWorkers = %d, want 2", cfg.EncodeWorkers)
			}
			return Drivers{}
		},
	})

	next := initial
	next.EncodeWorkers = 2
	if err := app.Reload(next); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if calls != 1 {
		t.Fatalf("BuildDrivers called %d times, want 1", calls)
	}
}

// TestWorkersAreIdleWhileADiscWaitsForReview is the regression test for a
// livelock: every worker used to call Wake after every step, even when it
// found nothing, and every woken worker woke the others in turn. The pipeline
// therefore never became idle, and a configuration change always failed with
// ErrWorkersRunning, for example while a disc waited in needs_info.
func TestWorkersAreIdleWhileADiscWaitsForReview(t *testing.T) {
	info := domain.DiscInfo{
		Name: "TESTDISC",
		Titles: []domain.TitleInfo{{
			Index: 0, SourceFileName: "C1",
			Duration: 55 * time.Minute, SizeBytes: 1 << 30,
		}},
	}
	app, db, _ := testScanApp(t,
		Drivers{MakeMKV: fakeMakeMKV{info: info}},
		&fakeDrive{root: writeDiscTree(t)})
	app.deps.FetchBetaKey = func(context.Context) (string, error) { return "key", nil }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go app.Run(ctx)

	discs := waitForDiscs(t, db, 1)
	if discs[0].State != domain.DiscNeedsInfo {
		t.Fatalf("disc state = %s, want needs_info", discs[0].State)
	}

	busy := func() bool {
		app.mu.Lock()
		defer app.mu.Unlock()
		return app.busy > 0
	}
	deadline := time.Now().Add(5 * time.Second)
	for busy() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if busy() {
		t.Fatal("the workers never became idle with a disc waiting for review")
	}

	// Idle means idle: an idle worker must not wake the others.
	time.Sleep(200 * time.Millisecond)
	if busy() {
		t.Fatal("the workers woke each other while there was no work")
	}

	next := app.Config()
	next.MinTitleSeconds++
	if err := app.Reload(next); err != nil {
		t.Fatalf("Reload while the pipeline is idle: %v", err)
	}
}
