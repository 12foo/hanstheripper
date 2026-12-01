package pipeline

import (
	"errors"
	"testing"

	"hanstheripper/internal/config"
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
