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
	// FetchBetaKey obtains the current MakeMKV beta key. It is a field so that
	// tests can supply a fixed key without reaching the network; a nil value
	// uses makemkv.FetchBetaKey with the forum URL.
	FetchBetaKey func(context.Context) (string, error)
}

// App owns the workers, the reloadable configuration, and the wake signal.
type App struct {
	deps Deps
	log  *slog.Logger

	mu        sync.Mutex
	drivers   Drivers
	busy      int
	reloading bool
	// wakeMu guards the wake channel alone. Wake is called after every state
	// change, so it must not wait for a driver swap that the same lock guards.
	wakeMu    sync.Mutex
	wake      chan struct{}
	workerErr chan error
	fetchKey  func(context.Context) (string, error)
	keyMu     sync.Mutex
	keyTried  time.Time

	// driveToken serializes every operation that opens the optical drive. A
	// mount for hashing and MakeMKV's direct access must never overlap, and a
	// rip must not be redirected by a scan that discovers a different disc
	// halfway through. The token is a channel rather than a mutex so that a
	// waiting worker can give up when the process is shutting down.
	driveToken chan struct{}

	// claimMu orders a claim and the registration of the work on the claimed
	// row against a reset of the disc. A reset holds it for writing while it
	// stops the work and rewrites the rows, so no worker can claim a title of
	// the disc in between.
	claimMu sync.RWMutex

	// workMu guards discWork. The map holds only discs with registered work.
	workMu   sync.Mutex
	discWork map[string]*discWork

	reloadMu sync.Mutex
	workerMu sync.Mutex
	parent   context.Context
	cancel   context.CancelFunc
	done     chan struct{}

	// scanMu guards the scan state. scanRequested is a request the analyzer has
	// not taken yet; scanRunning covers the time from taking the request until
	// the scan has returned, including a scan that is dropped because a rip
	// holds the drive.
	scanMu        sync.Mutex
	scanRequested bool
	scanRunning   bool
	scanStatus    ScanStatus

	currentMu     sync.Mutex
	currentDiscID string

	// titleIndexes holds the map from source file name to MakeMKV title index
	// that an info run produced for a disc whose stored title report carries no
	// index. The analysis run's report is the normal source, so this cache only
	// exists for a disc that had to be read again; it is dropped when the disc
	// leaves the drive.
	indexMu      sync.Mutex
	titleIndexes map[string]map[string]int
}

// ScanStatus is the state of the drive scan, as the interface shows it. Only
// one scan runs at a time, and a request that arrives while one is queued or
// running is dropped rather than remembered: the running scan reads the disc
// that is in the drive, and a disc cannot change while it is being read.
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
	app := &App{
		deps:      deps,
		log:       deps.Logger,
		drivers:   deps.Drivers,
		wake:      make(chan struct{}),
		workerErr: make(chan error, 1),
		fetchKey:  deps.FetchBetaKey,
	}
	if app.fetchKey == nil {
		app.fetchKey = func(ctx context.Context) (string, error) {
			return makemkv.FetchBetaKey(ctx, makemkv.BetaKeyURL)
		}
	}
	app.driveToken = make(chan struct{}, 1)
	app.driveToken <- struct{}{}
	return app
}

// discWork is the work that is running for one disc. The cancel functions
// stop the processes the workers run, and idle is closed when the last
// registered unit has returned.
type discWork struct {
	cancels []context.CancelFunc
	active  int
	idle    chan struct{}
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

// Caps returns what this machine's graphics hardware can do. The answer is
// detected once per process and is the same for every encode.
func (a *App) Caps() ffmpeg.Capabilities { return ffmpeg.CachedCapabilities() }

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
	// The workers are released after the new configuration is in force, and
	// only then does reloading become false again: a worker that wakes up
	// must find a state in which it can reserve work.
	defer func() {
		a.mu.Lock()
		a.reloading = false
		a.mu.Unlock()
		a.Wake()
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
// block.
//
// A request that arrives while the drive is busy is dropped. A scan reads the
// disc that is in the drive, and a disc cannot change while it is being read,
// so a scan request that is covered by a running scan or by a rip could only
// repeat what is already happening. Reading a disc takes minutes, which is why
// a request that is already covered must not turn into another pass.
func (a *App) RequestScan() {
	if a.driveBusy() {
		a.log.Info("scan skipped", "reason", "the drive is busy")
		return
	}

	a.scanMu.Lock()
	if a.scanRequested || a.scanRunning {
		a.scanMu.Unlock()
		return
	}
	a.scanRequested = true
	a.scanMu.Unlock()
	a.Wake()
}

// driveBusy reports whether a worker holds the drive. The answer is a
// snapshot: a rip may start right after it, in which case the analyzer drops
// the request when it cannot take the drive.
func (a *App) driveBusy() bool {
	return len(a.driveToken) == 0
}

// ScanStatus returns the state of the drive scan.
func (a *App) ScanStatus() ScanStatus {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()

	status := a.scanStatus
	status.Pending = a.scanRequested
	return status
}

// takeScanRequest consumes the pending scan request. It reports whether there
// was one, and marks the scan as running so that requests arriving from now on
// are dropped.
func (a *App) takeScanRequest() bool {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()

	if !a.scanRequested {
		return false
	}
	a.scanRequested = false
	a.scanRunning = true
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
	a.scanRunning = false
	a.scanMu.Unlock()
	a.publishScanState()
}

// endScan clears the mark that takeScanRequest set. It covers the scan that
// returned before it touched the status, which is the scan that is dropped
// because a rip holds the drive. Without it, that path would leave every later
// request dropped.
func (a *App) endScan() {
	a.scanMu.Lock()
	a.scanRunning = false
	a.scanMu.Unlock()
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

// acquireDrive takes the exclusive right to open the optical drive. It
// reports false when ctx ended before the drive became free.
func (a *App) acquireDrive(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-a.driveToken:
		return true
	}
}

// tryAcquireDrive takes the drive only when it is free. The analyzer uses it
// so that a scan request that arrives while a rip is running is dropped
// instead of waiting for the rip. A disc that is being ripped has already
// been scanned and cannot change while it stays in the drive.
func (a *App) tryAcquireDrive() bool {
	select {
	case <-a.driveToken:
		return true
	default:
		return false
	}
}

func (a *App) releaseDrive() {
	a.driveToken <- struct{}{}
}

// beginDiscWork registers one unit of work for a disc and returns a context
// that a reset cancels. The caller holds claimMu for reading and calls the
// returned function when the unit is done.
func (a *App) beginDiscWork(ctx context.Context, discID string) (context.Context, func()) {
	a.workMu.Lock()
	work := a.discWork[discID]
	if work == nil {
		work = &discWork{idle: make(chan struct{})}
		if a.discWork == nil {
			a.discWork = map[string]*discWork{}
		}
		a.discWork[discID] = work
	}
	work.active++
	workCtx, cancel := context.WithCancel(ctx)
	work.cancels = append(work.cancels, cancel)
	a.workMu.Unlock()

	return workCtx, func() {
		a.workMu.Lock()
		defer a.workMu.Unlock()

		cancel()
		work.active--
		if work.active == 0 {
			close(work.idle)
			delete(a.discWork, discID)
		}
	}
}

// cancelDiscWork stops every registered unit of work for a disc and waits
// until they have returned. The caller holds claimMu for writing, so no new
// unit can start while it waits.
func (a *App) cancelDiscWork(discID string) {
	a.workMu.Lock()
	work := a.discWork[discID]
	var idle chan struct{}
	if work != nil {
		idle = work.idle
		for _, cancel := range work.cancels {
			cancel()
		}
	}
	a.workMu.Unlock()

	if idle != nil {
		<-idle
	}
}

// setCurrentDisc records the disc that analysis found in the drive. The rip
// worker works only on this disc; a disc that is not in the drive cannot be
// ripped, and the row may still have pending work from an earlier insertion.
func (a *App) setCurrentDisc(discID string) {
	a.currentMu.Lock()
	a.currentDiscID = discID
	a.currentMu.Unlock()
	a.deps.Bus.Publish(event.Event{Type: event.DiscChanged, DiscID: discID, At: time.Now()})
}

func (a *App) currentDisc() string {
	a.currentMu.Lock()
	defer a.currentMu.Unlock()
	return a.currentDiscID
}

func (a *App) clearCurrentDisc() {
	a.currentMu.Lock()
	discID := a.currentDiscID
	a.currentDiscID = ""
	a.currentMu.Unlock()
	if discID != "" {
		// A map from an info run belongs to the disc that was in the drive.
		a.forgetTitleIndexMap(discID)
		a.deps.Bus.Publish(event.Event{Type: event.DiscChanged, DiscID: discID, At: time.Now()})
	}
}

// rememberTitleIndexMap records a map that an info run produced for a disc
// whose stored report carries no index.
func (a *App) rememberTitleIndexMap(discID string, indexes map[string]int) {
	if discID == "" || len(indexes) == 0 {
		return
	}
	a.indexMu.Lock()
	defer a.indexMu.Unlock()
	if a.titleIndexes == nil {
		a.titleIndexes = map[string]map[string]int{}
	}
	a.titleIndexes[discID] = indexes
}

// titleIndexMap returns the map an earlier info run produced for a disc that
// has no index in its stored report, or nil.
func (a *App) titleIndexMap(discID string) map[string]int {
	a.indexMu.Lock()
	defer a.indexMu.Unlock()
	return a.titleIndexes[discID]
}

// forgetTitleIndexMap drops the map of a disc that is no longer in the drive.
func (a *App) forgetTitleIndexMap(discID string) {
	a.indexMu.Lock()
	delete(a.titleIndexes, discID)
	a.indexMu.Unlock()
}

// Wake releases every worker that is waiting for a state change. It is called
// after a database transition, never for an idle step: every worker that is
// woken ends its step by waking the others when it found work, so an idle
// worker that woke them anyway would keep the whole pipeline spinning.
func (a *App) Wake() {
	a.wakeMu.Lock()
	close(a.wake)
	a.wake = make(chan struct{})
	a.wakeMu.Unlock()
}

// wakeChan returns the channel that the next Wake closes. A worker takes it
// before it looks for work, so a Wake that arrives during the step closes the
// channel the worker is about to wait on. Reading the channel after the step
// instead would lose a wake that arrived while the worker was busy.
func (a *App) wakeChan() <-chan struct{} {
	a.wakeMu.Lock()
	defer a.wakeMu.Unlock()
	return a.wake
}

// waitFor blocks until wake is closed, the ticker fires, or ctx ends, and
// reports whether the worker should continue. A nil ticker means no fallback.
// The ticker is for a row that was changed outside this process or that a
// crash left behind; the wake signal is the normal path and is immediate.
func (a *App) waitFor(ctx context.Context, tick <-chan time.Time, wake <-chan struct{}) bool {
	select {
	case <-ctx.Done():
		return false
	case <-wake:
		return true
	case <-tick:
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

	// A shutdown or a crash can leave rows in a running state. Recovery runs
	// once, before any worker claims work, so that the attempt limits continue
	// to apply and no title stays stuck in a state no worker will touch.
	if a.deps.Store != nil {
		report, err := a.deps.Store.RecoverInFlight(ctx)
		if err != nil {
			a.reloadMu.Unlock()
			return fmt.Errorf("startup recovery: %w", err)
		}
		if report.RipsReset > 0 || report.EncodesReset > 0 || report.PublishesResumed > 0 {
			a.log.Info("recovered in-flight work",
				"rips_reset", report.RipsReset,
				"encodes_reset", report.EncodesReset,
				"publishes_resumed", report.PublishesResumed)
		}

		// This runs before any worker, so a scan cannot be partway through
		// creating a directory that the sweep would mistake for an orphan.
		a.sweepOrphanedStaging(ctx)
	}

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
