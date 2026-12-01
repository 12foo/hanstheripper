package pipeline

import (
	"context"
)

// publisher moves one encoded file into the library.
//
// The loop will do this: claim the oldest encoded title, check that the
// destination does not exist, copy to a deterministic temporary name in the
// target directory, flush, rename to the final name, and record the published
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
	w.app.log.Info("publish worker waiting", "implemented", false)
	return idle(ctx)
}
