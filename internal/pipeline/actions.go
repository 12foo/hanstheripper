package pipeline

import (
	"context"
	"errors"
	"fmt"
	"time"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/event"
)

// ErrNotRetryable means the action was asked to retry something that has not
// failed.
var ErrNotRetryable = errors.New("pipeline: the title has not failed")

// ErrNotResettable means the disc cannot be put back into review, either
// because it is finished or because it has no mapping to clear.
var ErrNotResettable = errors.New("pipeline: the disc cannot be reset")

// RetryTitle resets a failed title so its stage runs again with a fresh set
// of attempts.
//
// Which stage is retried depends on what failed and what is still on disk. A
// failed rip is ripped again. A failed publish reuses the encoded file when it
// is still there; without it the title is encoded again, and without the
// ripped file it is ripped again. That keeps a transient publish failure from
// costing a whole encode.
func (a *App) RetryTitle(ctx context.Context, titleID int64) error {
	if a.deps.Store == nil {
		return errors.New("pipeline: no database is configured")
	}
	title, err := a.deps.Store.Title(ctx, titleID)
	if err != nil {
		return err
	}

	cfg := a.Config()
	var updated error
	switch {
	case title.Rip == domain.RipFailed:
		updated = a.deps.Store.RetryRip(ctx, titleID)
	case title.Pub == domain.PubFailed:
		encoded, err := pathExists(encodedPath(cfg.StagingDir, title.DiscID, title.ID))
		if err != nil {
			return err
		}
		ripped := false
		if title.RipPath != "" {
			if ripped, err = pathExists(title.RipPath); err != nil {
				return err
			}
		}
		switch {
		case encoded:
			updated = a.deps.Store.RetryPublish(ctx, titleID)
		case ripped:
			updated = a.deps.Store.RetryEncode(ctx, titleID)
		default:
			updated = a.deps.Store.RetryRip(ctx, titleID)
		}
	default:
		return fmt.Errorf("%w: %s is %s/%s",
			ErrNotRetryable, title.SourceFileName, title.Rip, title.Pub)
	}
	if updated != nil {
		return updated
	}

	a.log.Info("retried title", "disc", title.DiscID, "title", title.SourceFileName)
	publishTitleEvent(a.Bus(), title.DiscID, title.ID)
	a.Wake()
	return nil
}

// RetryDisc retries every failed title of one disc and reports how many were
// reset. A disc without a failed title is not an error the operator can act
// on differently, so it is reported as not retryable.
func (a *App) RetryDisc(ctx context.Context, discID string) (int, error) {
	if a.deps.Store == nil {
		return 0, errors.New("pipeline: no database is configured")
	}
	if _, err := a.deps.Store.Disc(ctx, discID); err != nil {
		return 0, err
	}
	titles, err := a.deps.Store.Titles(ctx, discID)
	if err != nil {
		return 0, err
	}

	retried := 0
	for _, title := range titles {
		if title.Rip != domain.RipFailed && title.Pub != domain.PubFailed {
			continue
		}
		if err := a.RetryTitle(ctx, title.ID); err != nil {
			return retried, err
		}
		retried++
	}
	if retried == 0 {
		return 0, fmt.Errorf("%w: no title of disc %s has failed", ErrNotRetryable, discID)
	}
	return retried, nil
}

// DeleteDisc removes a disc, its titles, and its staging directory, so that
// the same disc can be scanned again and start from scratch. Published files
// in the library are not touched: they are not working files.
//
// The database rows go first. A worker can no longer claim a title that does
// not exist, while a staging directory that outlives its row costs disk space
// and nothing else.
func (a *App) DeleteDisc(ctx context.Context, discID string) error {
	if a.deps.Store == nil {
		return errors.New("pipeline: no database is configured")
	}
	if err := a.deps.Store.DeleteDisc(ctx, discID); err != nil {
		return err
	}

	if err := removeStagingDir(a.Config().StagingDir, discID); err != nil {
		// The record is gone, so this is a cleanup problem, not a failed
		// delete. It stays visible in the log and the next start does not
		// know about it, because the row that named the directory is gone.
		a.log.Error("could not remove the staging directory of a deleted disc",
			"disc", discID, "error", err)
	} else {
		a.log.Info("deleted disc", "disc", discID)
	}

	a.deps.Bus.Publish(event.Event{Type: event.DiscChanged, DiscID: discID, At: time.Now()})
	a.Wake()
	return nil
}

// ResetDisc stops the work that is running for a disc, puts the disc and its
// titles back into the state a scan leaves behind, and removes the staging
// directory. The title rows keep what the scan found, so the operator can map
// the disc again without reading it a second time.
//
// The reset is refused for a finished disc and for a disc without a mapping.
// Published files in the library are not touched, for the same reason
// DeleteDisc leaves them alone: they are not working files.
func (a *App) ResetDisc(ctx context.Context, discID string) error {
	if a.deps.Store == nil {
		return errors.New("pipeline: no database is configured")
	}
	disc, err := a.deps.Store.Disc(ctx, discID)
	if err != nil {
		return err
	}
	if disc.State == domain.DiscDone {
		return fmt.Errorf("%w: %s is finished", ErrNotResettable, discID)
	}
	titles, err := a.deps.Store.Titles(ctx, discID)
	if err != nil {
		return err
	}
	mapped := false
	for _, title := range titles {
		if title.Role != domain.RoleUnknown {
			mapped = true
			break
		}
	}
	if !mapped {
		return fmt.Errorf("%w: %s has no mapping", ErrNotResettable, discID)
	}

	// The write lock keeps every worker out of the claim-and-register window
	// while the work on this disc is stopped and the rows are rewritten.
	a.claimMu.Lock()
	defer a.claimMu.Unlock()

	a.cancelDiscWork(discID)
	// The work is stopped at this point, so the reset must finish even when
	// the client that sent the request has gone away. Abandoning it halfway
	// would leave rows in a running state with no worker to claim them.
	if err := a.deps.Store.ResetDisc(context.WithoutCancel(ctx), discID); err != nil {
		return err
	}

	if err := removeStagingDir(a.Config().StagingDir, discID); err != nil {
		a.log.Error("could not remove the staging directory of a reset disc",
			"disc", discID, "error", err)
	} else {
		a.log.Info("reset disc", "disc", discID)
	}

	a.deps.Bus.Publish(event.Event{Type: event.DiscChanged, DiscID: discID, At: time.Now()})
	a.Wake()
	return nil
}
