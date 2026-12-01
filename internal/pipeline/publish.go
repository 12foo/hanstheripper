package pipeline

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/store"
)

// publisher moves one encoded file into the library.
//
// The loop claims the oldest encoded title, checks that the destination does
// not exist, copies to a deterministic temporary name in the target
// directory, flushes, renames to the final name, and records the published
// path. When the whole disc is done, the staging directory is removed.
//
// Publishing is one worker because the operations are cheap compared to a rip
// or an encode and the destination is a network share.
type publisher struct {
	app *App
}

func newPublisher(app *App) *publisher { return &publisher{app: app} }

func (w *publisher) Name() string { return "publish" }

func (w *publisher) Run(ctx context.Context) error {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	// A crash can leave a row in publishing and a half-finished copy in the
	// library. The file layout decides what is left to do, so this happens
	// once before the loop claims new work.
	for {
		wake := w.app.wakeChan()
		if w.app.beginWork() {
			break
		}
		if !w.app.waitFor(ctx, ticker.C, wake) {
			return nil
		}
	}
	if err := w.resumeInterrupted(ctx); err != nil {
		w.app.endWork()
		return err
	}
	w.removeFinishedStaging(ctx)
	w.pruneHistory(ctx)
	w.app.endWork()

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
			w.app.log.Error("publish stage", "error", err)
		}

		// Wake the other stages only after a transition. An idle worker that
		// woke them anyway would only wake itself in turn, because a worker
		// that is woken ends its step by waking the others when it finds work.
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

// runOnce claims and processes at most one title. didWork says that the
// database or the library changed, so the caller should look again
// immediately.
func (w *publisher) runOnce(ctx context.Context) (bool, error) {
	if w.app.deps.Store == nil {
		return false, nil
	}

	title, workCtx, finish, err := func() (*domain.Title, context.Context, func(), error) {
		// The claim and the registration happen under the gate a reset takes
		// for writing, so a reset cannot rewind a row between them.
		w.app.claimMu.RLock()
		defer w.app.claimMu.RUnlock()

		title, err := w.app.deps.Store.ClaimPublish(ctx)
		if err != nil || title == nil {
			return title, nil, nil, err
		}
		workCtx, finish := w.app.beginDiscWork(ctx, title.DiscID)
		return title, workCtx, finish, nil
	}()
	if err != nil {
		return false, err
	}
	if title == nil {
		return false, nil
	}
	defer finish()
	publishTitleEvent(w.app.Bus(), title.DiscID, title.ID)

	if err := w.publishTitle(workCtx, *title); err != nil {
		return true, err
	}
	return true, nil
}

// publishTitle copies one claimed title into the library. A failed publish is
// recorded by failTitle and is not an error for the worker; only a failure
// that leaves the row in an unknown state is returned.
func (w *publisher) publishTitle(ctx context.Context, title domain.Title) error {
	cfg := w.app.Config()
	db := w.app.deps.Store

	if title.OutPath == "" {
		return w.failTitle(ctx, title, title.PubLogPath,
			fmt.Errorf("%s has no library path", title.SourceFileName))
	}

	source := encodedPath(cfg.StagingDir, title.DiscID, title.ID)
	if _, err := os.Stat(source); err != nil {
		return w.failTitle(ctx, title, title.PubLogPath,
			fmt.Errorf("the encoded file of %s: %w", title.SourceFileName, err))
	}

	logPath := filepath.Join(cfg.StagingDir, title.DiscID, "out",
		strconv.FormatInt(title.ID, 10)+".publish.log")
	log, err := os.Create(logPath)
	if err != nil {
		return w.failTitle(ctx, title, title.PubLogPath, err)
	}
	defer log.Close()

	if err := db.SetPubLog(ctx, title.ID, logPath); err != nil {
		return err
	}
	writeLog(log, "publish %s -> %s", source, title.OutPath)

	// The collision check happens when the title is claimed, not at the end,
	// so the failure appears while the operator can still correct the
	// mapping. Retrying cannot help, because the destination will not
	// disappear on its own.
	exists, err := pathExists(title.OutPath)
	if err != nil {
		return w.failTitle(ctx, title, logPath, err)
	}
	if exists {
		return w.collision(ctx, title, logPath, log)
	}

	temporary := publishTemporaryPath(title.OutPath, title.ID)
	if err := os.MkdirAll(filepath.Dir(title.OutPath), 0o755); err != nil {
		return w.failTitle(ctx, title, logPath, err)
	}
	writeLog(log, "copy %s -> %s", source, temporary)
	if err := copyFile(source, temporary); err != nil {
		// The copy is incomplete. Removing it is what makes the temporary
		// name mean "a finished copy that waits for its rename".
		os.Remove(temporary)
		return w.failTitle(ctx, title, logPath, err)
	}
	if err := os.Rename(temporary, title.OutPath); err != nil {
		// The temporary file stays behind. A resumed publish renames it, and
		// a repeated attempt copies over it.
		return w.failTitle(ctx, title, logPath, err)
	}

	return w.finishPublish(ctx, title)
}

// finishPublish records a file that is in place, removes the encoded file
// from staging, and cleans up the disc if it is now done. It is used both by
// a fresh publish and by the recovery that finds the rename already done.
func (w *publisher) finishPublish(ctx context.Context, title domain.Title) error {
	if err := w.app.deps.Store.SetPublished(ctx, title.ID, title.OutPath); err != nil {
		return err
	}

	source := encodedPath(w.app.Config().StagingDir, title.DiscID, title.ID)
	if err := os.Remove(source); err != nil && !os.IsNotExist(err) {
		w.app.log.Warn("could not remove the encoded file",
			"disc", title.DiscID, "title", title.SourceFileName, "file", source, "error", err)
	}

	w.app.log.Info("published title",
		"disc", title.DiscID, "title", title.SourceFileName,
		"file", title.OutPath, "attempt", title.PubAttempt)
	w.cleanupDisc(ctx, title.DiscID)
	publishTitleEvent(w.app.Bus(), title.DiscID, title.ID)
	return nil
}

// collision records a title whose library path is already taken. The operator
// decides whether to skip, replace, or remap it; the file is not overwritten.
func (w *publisher) collision(ctx context.Context, title domain.Title, logPath string, log io.Writer) error {
	message := fmt.Sprintf("the library file %s already exists", title.OutPath)
	writeLog(log, "error: %s", message)
	if err := w.app.deps.Store.SetPublishFailed(ctx, title.ID, message, logPath); err != nil {
		return err
	}
	w.app.log.Error("publish collision",
		"disc", title.DiscID, "title", title.SourceFileName, "file", title.OutPath)
	publishTitleEvent(w.app.Bus(), title.DiscID, title.ID)
	return nil
}

// failTitle records a failed attempt. The title goes back to encoded while
// attempts are left and becomes failed after the last one. It never goes back
// to pending, because the encode stage claims that state and the file does
// not have to be encoded again.
func (w *publisher) failTitle(ctx context.Context, title domain.Title, logPath string, cause error) error {
	recordLogError(logPath, cause)
	message := cause.Error()
	db := w.app.deps.Store

	if title.PubAttempt >= store.PubAttemptLimit {
		if err := db.SetPublishFailed(ctx, title.ID, message, logPath); err != nil {
			return err
		}
		w.app.log.Error("publish failed",
			"title", title.SourceFileName, "attempt", title.PubAttempt, "error", message)
	} else {
		if err := db.ResetPublish(ctx, title.ID, message, logPath); err != nil {
			return err
		}
		w.app.log.Warn("publish failed, retrying",
			"title", title.SourceFileName, "attempt", title.PubAttempt, "error", message)
	}
	publishTitleEvent(w.app.Bus(), title.DiscID, title.ID)
	return nil
}

// resumeInterrupted continues the publishes that a crash left in the running
// state. The presence of the destination and of the deterministic temporary
// name says which step was reached; the row is not reset blindly.
func (w *publisher) resumeInterrupted(ctx context.Context) error {
	if w.app.deps.Store == nil {
		return nil
	}

	titles, err := w.app.deps.Store.Publishing(ctx)
	if err != nil {
		return err
	}
	for _, title := range titles {
		if ctx.Err() != nil {
			return nil
		}
		w.app.log.Info("resuming interrupted publish",
			"disc", title.DiscID, "title", title.SourceFileName)
		if err := w.resumeTitle(ctx, title); err != nil {
			return err
		}
	}
	return nil
}

func (w *publisher) resumeTitle(ctx context.Context, title domain.Title) error {
	if title.OutPath == "" {
		return w.failTitle(ctx, title, title.PubLogPath,
			fmt.Errorf("%s has no library path", title.SourceFileName))
	}

	temporary := publishTemporaryPath(title.OutPath, title.ID)
	destination, err := pathExists(title.OutPath)
	if err != nil {
		return w.failTitle(ctx, title, title.PubLogPath, err)
	}
	pending, err := pathExists(temporary)
	if err != nil {
		return w.failTitle(ctx, title, title.PubLogPath, err)
	}

	switch {
	case destination && pending:
		// The copy finished and only the rename is missing.
		if err := os.Rename(temporary, title.OutPath); err != nil {
			return w.failTitle(ctx, title, title.PubLogPath, err)
		}
		return w.finishPublish(ctx, title)
	case destination:
		// The rename happened before the row was recorded.
		return w.finishPublish(ctx, title)
	default:
		// Neither exists, or only an incomplete copy does. The publish is
		// repeated from the start, and the loop claims the row again.
		return w.resetPublish(ctx, title)
	}
}

func (w *publisher) resetPublish(ctx context.Context, title domain.Title) error {
	message := "the interrupted publish is repeated"
	if err := w.app.deps.Store.ResetPublish(ctx, title.ID, message, title.PubLogPath); err != nil {
		return err
	}
	publishTitleEvent(w.app.Bus(), title.DiscID, title.ID)
	return nil
}

// cleanupDisc removes the staging directory once the disc is done, which is
// when every produced title is published or skipped.
func (w *publisher) cleanupDisc(ctx context.Context, discID string) {
	disc, err := w.app.deps.Store.Disc(ctx, discID)
	if err != nil {
		w.app.log.Warn("could not read the disc for cleanup", "disc", discID, "error", err)
		return
	}
	if disc.State != domain.DiscDone {
		return
	}
	w.removeStaging(discID)
	w.pruneHistory(ctx)
}

// pruneHistory enforces the history limit and removes the staging directories
// of the discs whose rows were just dropped. Staging cleanup already runs when
// a disc becomes done, so this second removal is normally a no-op; it covers a
// crash that left files behind before the disc was pruned.
func (w *publisher) pruneHistory(ctx context.Context) {
	if w.app.deps.Store == nil {
		return
	}
	removed, err := w.app.deps.Store.PruneDoneDiscs(ctx, store.HistoryLimit)
	if err != nil {
		w.app.log.Warn("could not prune the disc history", "error", err)
		return
	}
	for _, discID := range removed {
		w.removeStaging(discID)
	}
}

// removeFinishedStaging removes the staging directories of discs that are done
// but whose files are still on disk. A crash between the last publish and the
// cleanup leaves one behind.
func (w *publisher) removeFinishedStaging(ctx context.Context) {
	if w.app.deps.Store == nil {
		return
	}
	discs, err := w.app.deps.Store.ListDiscs(ctx, domain.DiscDone)
	if err != nil {
		w.app.log.Warn("could not list finished discs for cleanup", "error", err)
		return
	}
	for _, disc := range discs {
		w.removeStaging(disc.ID)
	}
}

func (w *publisher) removeStaging(discID string) {
	dir, err := discStagingDir(w.app.Config().StagingDir, discID)
	if err != nil {
		w.app.log.Error("refusing to remove the staging directory", "disc", discID, "error", err)
		return
	}
	if _, err := os.Stat(dir); err != nil {
		if !os.IsNotExist(err) {
			w.app.log.Warn("could not inspect the staging directory", "disc", discID, "dir", dir, "error", err)
		}
		return
	}
	if err := os.RemoveAll(dir); err != nil {
		w.app.log.Warn("could not remove the staging directory", "disc", discID, "dir", dir, "error", err)
		return
	}
	w.app.log.Info("removed the staging directory of a finished disc", "disc", discID, "dir", dir)
}

// publishTemporaryPath is the deterministic name a publish copies to before
// the rename. It is built from the output path and the title id, so startup
// recovery can tell a half-finished copy from a finished file. The name does
// not end in a video extension, so a library scanner ignores it.
func publishTemporaryPath(outPath string, titleID int64) string {
	return outPath + "." + strconv.FormatInt(titleID, 10) + ".tmp"
}

// copyFile copies src to dst, flushes it to disk, and closes it. The flush is
// what makes the rename that follows the only step that publishes the file.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open %s: %w", src, err)
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("create %s: %w", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return fmt.Errorf("copy to %s: %w", dst, err)
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return fmt.Errorf("flush %s: %w", dst, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close %s: %w", dst, err)
	}
	return nil
}

func pathExists(path string) (bool, error) {
	_, err := os.Stat(path)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}
