// Package pipeline connects the stages of the system.
//
// There are five kinds of worker: analysis, rip, encode, publish, and the
// drive coordinator that the first two share. Ripping and encoding are
// independent: while one disc is being encoded, the next disc can be ripped.
// The only link between the stages is the database, so a restart at any point
// resumes from the rows that are still claimable.
//
// Workers do not pass work to each other over channels. A channel would lose
// its contents when the process dies, which is exactly what the design must
// not do. Instead, every transition wakes all workers, and each worker asks
// the database whether there is something for it to claim.
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/drive"
	"hanstheripper/internal/event"
	"hanstheripper/internal/ffmpeg"
	"hanstheripper/internal/makemkv"
	"hanstheripper/internal/store"
	"hanstheripper/internal/tmdb"
)

var (
	// ErrRestartRequired means the change cannot be applied to the running
	// process. The database path is the one setting that currently needs a
	// restart.
	ErrRestartRequired = errors.New("pipeline: configuration change requires a restart")
	// ErrWorkersRunning means at least one worker is processing work. A
	// configuration is only swapped while every worker is idle.
	ErrWorkersRunning = errors.New("pipeline: workers are running")
)

// Drivers are the external collaborators that are rebuilt when a tool path or
// the TMDB key changes.
type Drivers struct {
	MakeMKV  makemkv.Driver
	Prober   ffmpeg.Prober
	Encoder  ffmpeg.Encoder
	Metadata tmdb.Client
}

// Deps are the collaborators that the workers use. Tests replace the drivers
// and the metadata client; the store is expected to be real, because the
// claims are the concurrency control.
type Deps struct {
	// Config is the one configuration that the API and the workers read. It
	// is replaced by Reload.
	Config *config.Store

	Logger *slog.Logger
	Store  *store.DB
	Drive  drive.Drive
	Bus    event.Bus

	// Drivers is the initial set used until the first reload.
	Drivers Drivers
	// BuildDrivers constructs the set for a new configuration. When it is
	// nil, Reload keeps the current drivers.
	BuildDrivers func(config.Config) Drivers
}

// App owns the workers, the reloadable configuration, and the wake signal.
type App struct {
	deps Deps
	log  *slog.Logger

	mu        sync.Mutex
	drivers   Drivers
	busy      int
	reloading bool
	wake      chan struct{}
	workerErr chan error

	reloadMu sync.Mutex
	workerMu sync.Mutex
	parent   context.Context
	cancel   context.CancelFunc
	done     chan struct{}

	scanMu        sync.Mutex
	scanRequested bool
	scanStatus    ScanStatus
}

// ScanStatus is the state of the drive scan, as the interface shows it. Only
// one scan runs at a time; a request that arrives while one is running is
// remembered and runs afterwards, which is what a hook that fires twice for
// one insertion needs.
type ScanStatus struct {
	Running    bool      `json:"running"`
	Pending    bool      `json:"pending"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	// DiscID is the identity of the disc the last finished scan recorded. It
	// is empty when the scan failed before the disc was identified.
	DiscID string `json:"disc_id"`
	// Error explains the last failed scan and is cleared by the next one that
	// succeeds.
	Error string `json:"error"`
}

// NewApp returns an App. A nil logger falls back to slog.Default.
func NewApp(deps Deps) *App {
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	if deps.Config == nil {
		deps.Config = config.NewStore(config.Config{})
	}
	if deps.Bus == nil {
		deps.Bus = event.New()
	}
	return &App{
		deps:      deps,
		log:       deps.Logger,
		drivers:   deps.Drivers,
		wake:      make(chan struct{}),
		workerErr: make(chan error, 1),
	}
}

// Config returns a snapshot of the configuration currently in force.
func (a *App) Config() config.Config { return a.deps.Config.Current() }

// MakeMKV returns the driver for the current configuration.
func (a *App) MakeMKV() makemkv.Driver {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.drivers.MakeMKV
}

// Prober returns the ffprobe driver for the current configuration.
func (a *App) Prober() ffmpeg.Prober {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.drivers.Prober
}

// Encoder returns the ffmpeg driver for the current configuration.
func (a *App) Encoder() ffmpeg.Encoder {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.drivers.Encoder
}

// Bus returns the event bus that the HTTP event stream subscribes to.
func (a *App) Bus() event.Bus { return a.deps.Bus }

// Drive returns the optical drive the analyzer uses.
func (a *App) Drive() drive.Drive { return a.deps.Drive }

// Metadata returns the TMDB client for the current configuration.
func (a *App) Metadata() tmdb.Client {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.drivers.Metadata
}

// Reload applies cfg to the running process. It refuses while any worker is
// processing work, so a driver or path cannot change under an active job.
func (a *App) Reload(cfg config.Config) error {
	a.reloadMu.Lock()
	defer a.reloadMu.Unlock()

	current := a.Config()
	if cfg.DBPath != current.DBPath {
		return fmt.Errorf("%w: db_path", ErrRestartRequired)
	}
	if cfg.Drive != current.Drive {
		return fmt.Errorf("%w: device", ErrRestartRequired)
	}

	a.mu.Lock()
	if a.busy > 0 {
		a.mu.Unlock()
		return ErrWorkersRunning
	}
	a.reloading = true
	next := a.drivers
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.reloading = false
		a.mu.Unlock()
	}()

	if a.deps.BuildDrivers != nil {
		next = a.deps.BuildDrivers(cfg)
	}

	restartWorkers := cfg.EncodeWorkers != current.EncodeWorkers
	var parent context.Context
	if restartWorkers {
		parent = a.parentContext()
		a.stopWorkers()
	}

	a.mu.Lock()
	a.drivers = next
	a.mu.Unlock()
	a.deps.Config.Set(cfg)

	if restartWorkers && parent != nil && parent.Err() == nil {
		a.startWorkers(parent)
	}

	a.Wake()
	return nil
}

// beginWork reserves one unit of active work. It returns false while a reload
// is being applied; the caller should wait and try again rather than treat
// that as an error.
func (a *App) beginWork() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.reloading {
		return false
	}
	a.busy++
	return true
}

// endWork releases a reservation made by beginWork.
func (a *App) endWork() {
	a.mu.Lock()
	if a.busy > 0 {
		a.busy--
	}
	a.mu.Unlock()
}

// RequestScan asks the analyzer to look at the disc in the drive. It does not
// block: the analyzer runs the scan when it is not busy with another one.
func (a *App) RequestScan() {
	a.scanMu.Lock()
	a.scanRequested = true
	a.scanMu.Unlock()
	a.Wake()
}

// ScanStatus returns the state of the drive scan.
func (a *App) ScanStatus() ScanStatus {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()

	status := a.scanStatus
	status.Pending = a.scanRequested
	return status
}

// takeScanRequest consumes one scan request. It reports whether there was
// one.
func (a *App) takeScanRequest() bool {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()

	if !a.scanRequested {
		return false
	}
	a.scanRequested = false
	return true
}

func (a *App) setScanRunning() {
	a.scanMu.Lock()
	a.scanStatus = ScanStatus{Running: true, StartedAt: time.Now().UTC()}
	a.scanMu.Unlock()
	a.publishScanState()
}

func (a *App) setScanDisc(discID string) {
	a.scanMu.Lock()
	a.scanStatus.DiscID = discID
	a.scanMu.Unlock()
}

func (a *App) setScanFinished() {
	a.scanMu.Lock()
	a.scanStatus.Running = false
	a.scanStatus.FinishedAt = time.Now().UTC()
	a.scanMu.Unlock()
	a.publishScanState()
}

// scanFailed records why the scan failed and returns the error unchanged, so
// a caller can write it to the log without losing the original value.
func (a *App) scanFailed(err error) error {
	a.scanMu.Lock()
	a.scanStatus.Error = err.Error()
	a.scanMu.Unlock()
	return err
}

func (a *App) publishScanState() {
	a.deps.Bus.Publish(event.Event{Type: event.ScanChanged, At: time.Now()})
}

// Wake releases every worker that is waiting for a state change. It is called
// after every database transition. Calling it spuriously is harmless.
func (a *App) Wake() {
	a.mu.Lock()
	close(a.wake)
	a.wake = make(chan struct{})
	a.mu.Unlock()
}

// wait blocks until Wake is called or ctx ends. It reports whether the worker
// should continue.
func (a *App) wait(ctx context.Context) bool {
	a.mu.Lock()
	wake := a.wake
	a.mu.Unlock()

	select {
	case <-ctx.Done():
		return false
	case <-wake:
		return true
	}
}

// Workers returns the worker set for the current configuration.
func (a *App) Workers() []Worker {
	workers := []Worker{
		newAnalyzer(a),
		newRipper(a),
	}
	for i := range a.Config().EncodeWorkers {
		workers = append(workers, newEncoder(a, i))
	}
	workers = append(workers, newPublisher(a))
	return workers
}

// Run starts every worker and blocks until ctx ends or a worker fails.
func (a *App) Run(ctx context.Context) error {
	a.reloadMu.Lock()
	a.workerMu.Lock()
	a.parent = ctx
	a.workerMu.Unlock()
	a.startWorkers(ctx)
	a.reloadMu.Unlock()

	var err error
	select {
	case <-ctx.Done():
	case err = <-a.workerErr:
	}

	a.reloadMu.Lock()
	a.stopWorkers()
	a.reloadMu.Unlock()
	return err
}

func (a *App) startWorkers(ctx context.Context) {
	workers := a.Workers()
	workerCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})

	a.workerMu.Lock()
	a.cancel = cancel
	a.done = done
	a.workerMu.Unlock()

	a.log.Info("pipeline started", "workers", len(workers))
	go func() {
		defer close(done)

		var wg sync.WaitGroup
		for _, w := range workers {
			wg.Add(1)
			go func(w Worker) {
				defer wg.Done()
				if err := w.Run(workerCtx); err != nil {
					a.reportWorkerError(fmt.Errorf("%s: %w", w.Name(), err))
				}
			}(w)
		}
		wg.Wait()
	}()
}

func (a *App) stopWorkers() {
	a.workerMu.Lock()
	cancel := a.cancel
	done := a.done
	a.cancel = nil
	a.done = nil
	a.workerMu.Unlock()

	if cancel == nil {
		return
	}
	cancel()
	<-done
}

func (a *App) parentContext() context.Context {
	a.workerMu.Lock()
	defer a.workerMu.Unlock()
	return a.parent
}

func (a *App) reportWorkerError(err error) {
	select {
	case a.workerErr <- err:
	default:
	}
}
