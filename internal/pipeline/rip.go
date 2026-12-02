package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/event"
	"hanstheripper/internal/makemkv"
	"hanstheripper/internal/mapping"
	"hanstheripper/internal/store"
	"hanstheripper/internal/sysstat"
)

// ripper runs MakeMKV for one title at a time.
//
// The loop claims the oldest pending title of the disc that is currently in
// the drive, checks that the staging filesystem has room for it, resolves the
// MakeMKV title index from a fresh info run (the index is not stable across
// runs, so it is looked up by source file name), runs the rip into a
// per-title directory, verifies the result with ffprobe, and records it.
//
// Ripping is serial because the drive is one resource. Once no title of the
// disc is pending or ripping, the disc is ejected so the operator can insert
// the next one, while encoding continues in the background.
type ripper struct {
	app *App

	// indexes caches the source-name to title-index map from the most recent
	// info run for each disc. It is only an optimisation for the titles of one
	// insertion; it is never written to the database, because the index is not
	// stable.
	mu      sync.Mutex
	indexes map[string]map[string]int

	// spaceWaitDisc is the disc whose wait for staging space has already been
	// reported. The worker asks again every poll interval, so only the
	// transition into the wait is a warning and the repetition is debug.
	spaceWaitDisc string
}

func newRipper(app *App) *ripper {
	return &ripper{app: app, indexes: map[string]map[string]int{}}
}

func (w *ripper) Name() string { return "rip" }

// pollInterval is the fallback for a row that changed outside this process or
// that a crash left behind. A state change wakes the worker immediately.
const pollInterval = 30 * time.Second

// ripSpaceMargin is the room the staging disk must have beyond the largest
// remaining title. The design asks for a margin rather than an exact fit so
// that the encoded output and the container overhead do not fill the disk
// while a rip is running.
const ripSpaceMargin = 2 << 30

func (w *ripper) Run(ctx context.Context) error {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		wake := w.app.wakeChan()
		if !w.app.beginWork() {
			if !w.app.waitFor(ctx, ticker.C, wake) {
				return nil
			}
			continue
		}

		didWork, err := w.runOnce(ctx)
		w.app.endWork()
		if err != nil {
			w.app.log.Error("rip stage", "error", err)
		}

		// Wake the other stages only after a transition. When a title was
		// actually processed, look again immediately: the next title, or the
		// eject that follows the last one, should not wait for the poll
		// interval.
		if didWork {
			w.app.Wake()
			if err == nil {
				continue
			}
			// The step changed the database but failed. Wait for the next tick
			// instead of repeating it at once; the Wake above closed the
			// channel this worker was about to wait on.
			wake = w.app.wakeChan()
		}
		if !w.app.waitFor(ctx, ticker.C, wake) {
			return nil
		}
	}
}

// runOnce does at most one title, or the ejection that follows the last one.
// didWork says that the database or the drive changed, so the caller should
// look again immediately.
func (w *ripper) runOnce(ctx context.Context) (bool, error) {
	if w.app.deps.Store == nil {
		return false, nil
	}
	drv := w.app.Drive()
	if drv == nil {
		return false, fmt.Errorf("no drive is configured")
	}

	// Only a disc that is already known as the current one can make the rip
	// worker take the drive. At startup no disc is current yet, so this must
	// not hold the token while checking: the startup scan needs it, and a scan
	// that finds the disc is what makes it current in the first place.
	discID := w.app.currentDisc()
	if discID == "" {
		return false, nil
	}

	// Hold the drive for the whole step: a scan must not mount the disc while
	// MakeMKV is ripping it, and a scan that found a different disc must not
	// redirect a title that was claimed for the disc that was in the drive.
	if !w.app.acquireDrive(ctx) {
		return false, nil
	}
	defer w.app.releaseDrive()

	// A scan may have run while this worker waited for the drive. If it found
	// a different disc, this step belongs to the old one and must not touch
	// the new disc; look again instead.
	if w.app.currentDisc() != discID {
		return true, nil
	}

	present, err := drv.Present(ctx)
	if err != nil {
		return false, fmt.Errorf("query drive %s: %w", drv.Device(), err)
	}
	if !present {
		// The disc left the drive, by the operator or by the eject below. The
		// rows stay as they are; the next scan makes the disc current again.
		w.forgetIndexes(discID)
		w.app.clearCurrentDisc()
		return true, nil
	}

	disc, err := w.app.deps.Store.Disc(ctx, discID)
	if store.IsNotFound(err) {
		w.app.clearCurrentDisc()
		return true, nil
	}
	if err != nil {
		return false, err
	}

	// A disc that waits for a human, is being analyzed, or could not be read
	// is not ripped. It is also not ejected: the operator may still need to
	// correct the mapping, and the disc has to stay where the correction can
	// be applied.
	if !rippable(disc.State) {
		return false, nil
	}

	work, err := w.app.deps.Store.RipWork(ctx, discID)
	if err != nil {
		return false, err
	}
	if !work {
		if err := w.eject(ctx, discID); err != nil {
			return false, err
		}
		return true, nil
	}

	return w.ripNext(ctx, discID)
}

// ripNext claims and processes one title. It reports whether a title was
// claimed, which is what makes the worker look again without waiting.
func (w *ripper) ripNext(ctx context.Context, discID string) (bool, error) {
	room, err := w.stagingHasRoom(ctx, discID)
	if err != nil {
		return false, err
	}
	if !room {
		// The design has one backpressure mechanism, and this is it. The
		// disc stays current and the next tick asks again.
		return false, nil
	}

	title, workCtx, finish, err := func() (*domain.Title, context.Context, func(), error) {
		// Reading the disc state, claiming the title, and registering the work
		// happen under the gate a reset takes for writing. A reset that
		// finished before this point is visible here, so a title cannot be
		// claimed from a disc that has just been put back into review.
		w.app.claimMu.RLock()
		defer w.app.claimMu.RUnlock()

		disc, err := w.app.deps.Store.Disc(ctx, discID)
		if err != nil {
			return nil, nil, nil, err
		}
		if !rippable(disc.State) {
			return nil, nil, nil, nil
		}
		title, err := w.app.deps.Store.ClaimRip(ctx, discID)
		if err != nil || title == nil {
			return title, nil, nil, err
		}
		workCtx, finish := w.app.beginDiscWork(ctx, discID)
		return title, workCtx, finish, nil
	}()
	if err != nil {
		return false, err
	}
	if title == nil {
		return false, nil
	}
	defer finish()

	w.publishTitle(discID, title.ID)

	if err := w.ripTitle(workCtx, discID, *title); err != nil {
		return true, err
	}
	return true, nil
}

// rippable reports whether a disc in this state may have its titles ripped.
func rippable(state domain.DiscState) bool {
	switch state {
	case domain.DiscReady, domain.DiscActive, domain.DiscDone:
		return true
	default:
		return false
	}
}

// ripTitle prepares and runs the rip of one claimed title. A failed rip is
// recorded by failTitle and is not an error for the worker; only a failure
// that leaves the row in an unknown state is returned.
func (w *ripper) ripTitle(ctx context.Context, discID string, title domain.Title) error {
	cfg := w.app.Config()
	db := w.app.deps.Store

	titleDir := filepath.Join(cfg.StagingDir, discID, "titles", strconv.FormatInt(title.ID, 10))
	// The directory belongs to this title alone. Removing whatever an earlier
	// attempt left behind is what makes "the one MKV file in this directory"
	// an unambiguous result.
	if err := os.RemoveAll(titleDir); err != nil {
		return w.failTitle(ctx, title, "", err)
	}
	if err := os.MkdirAll(titleDir, 0o755); err != nil {
		return w.failTitle(ctx, title, "", err)
	}

	logPath := filepath.Join(titleDir, "rip.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		return w.failTitle(ctx, title, "", err)
	}
	defer logFile.Close()

	if err := db.SetRipLog(ctx, title.ID, logPath); err != nil {
		return err
	}

	// The selection rule is checked again here. The mapping checked it when it
	// was applied, but the language configuration can have changed since then,
	// and the rip must not start with a rule that keeps no audio at all.
	if reason := w.streamProblem(title, cfg.RipAllStreams); reason != domain.ReasonNone {
		message := fmt.Sprintf("%s would be ripped without audio", title.SourceFileName)
		if err := db.ResetRip(ctx, title.ID, message, logPath); err != nil {
			return err
		}
		if err := db.SetDiscState(ctx, discID, domain.DiscNeedsInfo, reason); err != nil {
			return err
		}
		w.app.log.Warn("rip held for stream selection", "disc", discID, "title", title.SourceFileName)
		w.publishTitle(discID, title.ID)
		return nil
	}

	if err := writeMakeMKVSettings(cfg, cfg.MakeMKVKey); err != nil {
		return w.failTitle(ctx, title, logPath, err)
	}

	index, err := w.titleIndex(ctx, cfg, discID, w.app.Drive().Device(), title, logFile)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return w.failTitle(ctx, title, logPath, err)
	}

	w.app.log.Info("ripping title",
		"disc", discID, "title", title.SourceFileName, "index", index, "attempt", title.RipAttempt)

	progress := w.progressReporter(discID, title.ID)
	request := makemkv.RipRequest{
		Dev:            w.app.Drive().Device(),
		TitleIndex:     index,
		SourceFileName: title.SourceFileName,
		Duration:       title.Duration,
		OutDir:         titleDir,
		Log:            logFile,
		Progress:       progress,
	}
	result, err := w.runRip(ctx, cfg, request)
	if errors.Is(err, makemkv.ErrKeyRejected) && ctx.Err() == nil {
		if cfg.MakeMKVKey != "" {
			err = fmt.Errorf("%w: the configured makemkv_key was rejected, so no beta key was fetched", err)
		} else if refreshErr := w.app.RefreshMakeMKVKey(ctx); refreshErr != nil {
			err = fmt.Errorf("%w: fetching a new beta key failed: %v", err, refreshErr)
		} else {
			// MakeMKV may have left a partial file before it rejected the key.
			// The retry must see exactly the file it wrote, not that and a
			// leftover.
			clearRipFiles(titleDir)
			result, err = w.runRip(ctx, cfg, request)
			if errors.Is(err, makemkv.ErrKeyRejected) {
				err = fmt.Errorf("%w: the problem persists after fetching a new beta key", err)
			}
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			// The process is shutting down. The row stays in ripping and
			// startup recovery puts it back to pending; counting this as a
			// failed attempt would penalise a disc for the operator's restart.
			return nil
		}
		return w.failTitle(ctx, title, logPath, err)
	}

	prober := w.app.Prober()
	if prober == nil {
		return w.failTitle(ctx, title, logPath, fmt.Errorf("no ffprobe is configured"))
	}
	probeCtx, cancelProbe := context.WithTimeout(ctx, cfg.ProbeTimeout)
	media, err := prober.Probe(probeCtx, result.Path)
	cancelProbe()
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return w.failTitle(ctx, title, logPath, err)
	}

	// A truncated or otherwise broken file is caught here, before encoding
	// time is spent on it.
	if err := verifyRip(title, media); err != nil {
		return w.failTitle(ctx, title, logPath, err)
	}

	if err := db.SetRipped(ctx, title.ID, result.Path, media); err != nil {
		return err
	}
	w.app.log.Info("rip finished",
		"disc", discID, "title", title.SourceFileName, "file", result.Path,
		"duration", media.Duration)
	w.publishTitle(discID, title.ID)
	return nil
}

// stagingHasRoom reports whether the staging filesystem has room for the
// largest title that is still to be ripped, plus a margin.
func (w *ripper) stagingHasRoom(ctx context.Context, discID string) (bool, error) {
	cfg := w.app.Config()
	if cfg.StagingDir == "" {
		return false, fmt.Errorf("staging_dir is not configured")
	}

	titles, err := w.app.deps.Store.Titles(ctx, discID)
	if err != nil {
		return false, err
	}
	var largest int64
	for _, title := range titles {
		if title.Role == domain.RoleIgnore || title.Rip != domain.RipPending {
			continue
		}
		if title.SizeBytes > largest {
			largest = title.SizeBytes
		}
	}

	free, err := freeBytes(cfg.StagingDir)
	if err != nil {
		return false, err
	}
	need := largest + ripSpaceMargin
	if free < need {
		w.mu.Lock()
		first := w.spaceWaitDisc != discID
		w.spaceWaitDisc = discID
		w.mu.Unlock()
		if first {
			w.app.log.Warn("waiting for staging space",
				"disc", discID, "free", free, "need", need)
		} else {
			w.app.log.Debug("still waiting for staging space",
				"disc", discID, "free", free, "need", need)
		}
		return false, nil
	}
	w.mu.Lock()
	w.spaceWaitDisc = ""
	w.mu.Unlock()
	return true, nil
}

// runRip runs MakeMKV once with the configured timeout.
func (w *ripper) runRip(ctx context.Context, cfg config.Config, req makemkv.RipRequest) (makemkv.RipResult, error) {
	ripCtx, cancel := context.WithTimeout(ctx, cfg.RipTimeout)
	defer cancel()
	return w.app.MakeMKV().Rip(ripCtx, req)
}

// clearRipFiles removes any MKV files that a failed attempt left in the
// title's directory. The log and the directory itself stay.
func clearRipFiles(dir string) {
	matches, _ := filepath.Glob(filepath.Join(dir, "*.mkv"))
	for _, path := range matches {
		os.Remove(path)
	}
}

// titleIndex resolves the MakeMKV title index for one title from the info
// run of the disc that is actually in the drive. The index from the analysis
// run is not used, because it shifts between runs and versions.
func (w *ripper) titleIndex(
	ctx context.Context,
	cfg config.Config,
	discID, dev string,
	title domain.Title,
	logFile *os.File,
) (int, error) {
	w.mu.Lock()
	indexes := w.indexes[discID]
	w.mu.Unlock()

	if indexes == nil {
		info, err := infoWithKeyRefresh(ctx, w.app, cfg, dev, logFile, cfg.InfoTimeout)
		if err != nil {
			return 0, fmt.Errorf("read the title list before ripping: %w", err)
		}

		indexes, err = makemkv.IndexMap(info)
		if err != nil {
			return 0, err
		}
		w.mu.Lock()
		w.indexes[discID] = indexes
		w.mu.Unlock()
	}

	index, ok := indexes[title.SourceFileName]
	if !ok {
		// The disc in the drive does not carry the title the mapping names.
		// Throw the map away so the next attempt reads the disc again instead
		// of repeating this answer.
		w.mu.Lock()
		delete(w.indexes, discID)
		w.mu.Unlock()
		return 0, fmt.Errorf("the disc reports no title named %q", title.SourceFileName)
	}
	return index, nil
}

// streamProblem reports why the configured rule would not keep audio for the
// title. With rip_all_streams the language rule is irrelevant, so only a
// title with no audio at all is a problem.
func (w *ripper) streamProblem(title domain.Title, ripAll bool) domain.NeedsReason {
	if title.Info == nil {
		return domain.ReasonNone
	}
	if ripAll {
		for _, track := range title.Info.Tracks {
			if track.Kind == domain.TrackAudio {
				return domain.ReasonNone
			}
		}
		return domain.ReasonStreamSelection
	}

	_, reason, err := mapping.StreamSelection(title.Info.Tracks, w.app.Config())
	if err != nil {
		return domain.ReasonNone
	}
	return reason
}

// failTitle records a failed attempt. The title goes back to pending while
// attempts are left and becomes failed after the last one, so a title that
// keeps failing ends up visible instead of being retried forever.
func (w *ripper) failTitle(ctx context.Context, title domain.Title, logPath string, cause error) error {
	message := cause.Error()
	db := w.app.deps.Store

	if title.RipAttempt >= store.RipAttemptLimit {
		if err := db.SetRipFailed(ctx, title.ID, message, logPath); err != nil {
			return err
		}
		w.app.log.Error("rip failed",
			"title", title.SourceFileName, "attempt", title.RipAttempt, "error", message)
	} else {
		if err := db.ResetRip(ctx, title.ID, message, logPath); err != nil {
			return err
		}
		w.app.log.Warn("rip failed, retrying",
			"title", title.SourceFileName, "attempt", title.RipAttempt, "error", message)
	}
	w.publishTitle(title.DiscID, title.ID)
	return nil
}

// progressReporter throttles progress events to one per second, as the design
// requires. Progress is a hint; the title row is the truth.
func (w *ripper) progressReporter(discID string, titleID int64) func(domain.Progress) {
	var last time.Time
	return func(progress domain.Progress) {
		now := time.Now()
		if !last.IsZero() && now.Sub(last) < time.Second {
			return
		}
		last = now
		w.app.deps.Bus.Publish(event.Event{
			Type:     event.Progress,
			DiscID:   discID,
			TitleID:  titleID,
			Stage:    domain.StageRip,
			Progress: &progress,
			At:       now,
		})
	}
}

func (w *ripper) publishTitle(discID string, titleID int64) {
	at := time.Now()
	w.app.deps.Bus.Publish(event.Event{
		Type: event.TitleChanged, DiscID: discID, TitleID: titleID, At: at,
	})
	w.app.deps.Bus.Publish(event.Event{Type: event.DiscChanged, DiscID: discID, At: at})
}

// eject releases the disc once nothing is left to rip. Encoding may still be
// running; the drive is no longer needed for it.
func (w *ripper) eject(ctx context.Context, discID string) error {
	drv := w.app.Drive()
	if drv == nil {
		return nil
	}
	if err := drv.Eject(ctx); err != nil {
		return fmt.Errorf("eject %s: %w", drv.Device(), err)
	}
	// The title index is only valid for the disc that was just in the drive.
	// A later insertion of the same disc may report different indices.
	w.forgetIndexes(discID)
	w.app.log.Info("disc ejected", "disc", discID)
	w.app.clearCurrentDisc()
	w.app.deps.Bus.Publish(event.Event{Type: event.ScanChanged, At: time.Now()})
	return nil
}

func (w *ripper) forgetIndexes(discID string) {
	w.mu.Lock()
	delete(w.indexes, discID)
	w.mu.Unlock()
}

// verifyRip compares the duration ffprobe reports with the duration MakeMKV
// reported for the title. A difference of more than one percent is treated as
// a failed rip, which catches a truncated file before it is encoded.
func verifyRip(title domain.Title, media domain.Media) error {
	if title.Duration <= 0 {
		return fmt.Errorf("%s has no duration to verify the rip against", title.SourceFileName)
	}
	if media.Duration <= 0 {
		return fmt.Errorf("the ripped file of %s reports no duration", title.SourceFileName)
	}

	difference := media.Duration - title.Duration
	if difference < 0 {
		difference = -difference
	}
	tolerance := time.Duration(float64(title.Duration) * 0.01)
	if difference > tolerance {
		return fmt.Errorf("the rip of %s lasts %s, MakeMKV reported %s",
			title.SourceFileName, media.Duration, title.Duration)
	}
	return nil
}

// freeBytes returns the space available to this user on the filesystem that
// holds path. The directory is created when it does not exist yet, so a fresh
// installation can report space before the first rip.
func freeBytes(path string) (int64, error) {
	if err := os.MkdirAll(path, 0o755); err != nil {
		return 0, fmt.Errorf("staging directory %s: %w", path, err)
	}
	free, err := sysstat.FreeBytes(path)
	if err != nil {
		return 0, fmt.Errorf("staging directory %s: %w", path, err)
	}
	return free, nil
}
