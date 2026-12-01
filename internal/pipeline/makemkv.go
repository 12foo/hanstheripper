package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/makemkv"
)

// keyFetchTimeout bounds one attempt to read the beta key from the forum.
// The configured process timeouts are for media work and are far too long for
// a small HTTP request.
const keyFetchTimeout = 30 * time.Second

// keyRefreshInterval is the shortest time between two beta-key fetches. The
// key changes monthly, and a forum that is down or serving a key MakeMKV still
// rejects must not be hit once per title or per attempt.
const keyRefreshInterval = 5 * time.Minute

// writeMakeMKVSettings writes the selection rule and, when key is not empty,
// the activation key into the MakeMKV settings file. An empty key leaves the
// key that is already there alone, which is what keeps a fetched beta key
// across jobs and restarts.
func writeMakeMKVSettings(cfg config.Config, key string) error {
	rule := "+sel:all"
	if !cfg.RipAllStreams {
		var err error
		rule, err = makemkv.SelectionRule(cfg.AudioLangs, cfg.SubtitleLangs)
		if err != nil {
			return err
		}
	}
	return makemkv.WriteSettings(
		makemkv.Options{Binary: cfg.MakeMKVCon, Home: cfg.MakeMKVHome}, rule, key)
}

// RefreshMakeMKVKey fetches the current beta key from the MakeMKV forum and
// writes it into settings.conf.
//
// It refuses to act while the operator has configured a key. That key is
// authoritative: a rejected configured key is a problem for the operator to
// fix, not a reason to replace it with a beta key behind their back.
func (a *App) RefreshMakeMKVKey(ctx context.Context) error {
	cfg := a.Config()
	if cfg.MakeMKVKey != "" {
		return errors.New("makemkv: a configured key is in force, so no beta key was fetched")
	}

	a.keyMu.Lock()
	if !a.keyTried.IsZero() && time.Since(a.keyTried) < keyRefreshInterval {
		a.keyMu.Unlock()
		return errors.New("makemkv: a beta key refresh was attempted recently")
	}
	a.keyTried = time.Now()
	a.keyMu.Unlock()

	fetchCtx, cancel := context.WithTimeout(ctx, keyFetchTimeout)
	defer cancel()
	key, err := a.fetchKey(fetchCtx)
	if err != nil {
		return fmt.Errorf("makemkv: fetch the beta key: %w", err)
	}
	if key == "" {
		return errors.New("makemkv: fetch the beta key: the forum page contained no key")
	}
	if err := writeMakeMKVSettings(cfg, key); err != nil {
		return fmt.Errorf("makemkv: store the beta key: %w", err)
	}
	a.log.Info("updated the MakeMKV beta key")
	return nil
}

// infoWithKeyRefresh runs the MakeMKV info pass and, when MakeMKV rejects the
// key and the operator has not configured one, fetches the beta key and tries
// once more. A configured key is never replaced automatically.
func infoWithKeyRefresh(
	ctx context.Context,
	app *App,
	cfg config.Config,
	dev string,
	log io.Writer,
	timeout time.Duration,
) (domain.DiscInfo, error) {
	driver := app.MakeMKV()
	if driver == nil {
		return domain.DiscInfo{}, errors.New("no makemkvcon is configured")
	}

	inCtx, cancel := context.WithTimeout(ctx, timeout)
	info, err := driver.Info(inCtx, dev, log)
	cancel()
	if !errors.Is(err, makemkv.ErrKeyRejected) {
		return info, err
	}

	if cfg.MakeMKVKey != "" {
		return domain.DiscInfo{}, fmt.Errorf(
			"%w: the configured makemkv_key was rejected, so no beta key was fetched", err)
	}
	if refreshErr := app.RefreshMakeMKVKey(ctx); refreshErr != nil {
		return domain.DiscInfo{}, fmt.Errorf("%w: fetching a new beta key failed: %v", err, refreshErr)
	}

	retryCtx, cancelRetry := context.WithTimeout(ctx, timeout)
	retryInfo, retryErr := driver.Info(retryCtx, dev, log)
	cancelRetry()
	if errors.Is(retryErr, makemkv.ErrKeyRejected) {
		return domain.DiscInfo{}, fmt.Errorf("%w: the problem persists after fetching a new beta key", retryErr)
	}
	return retryInfo, retryErr
}
