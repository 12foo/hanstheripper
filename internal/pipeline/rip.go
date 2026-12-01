package pipeline

import (
	"context"
)

// ripper runs MakeMKV for one title at a time.
//
// The loop will do this: claim the oldest pending title of the disc that is
// currently in the drive, check that the staging filesystem has room for it,
// resolve the MakeMKV title index from a fresh info run (the index is not
// stable across runs, so it is looked up by source file name), run the rip
// into a per-title directory, verify the result with ffprobe, and record it.
//
// Ripping is serial because the drive is one resource. Once no title of the
// disc is pending or ripping, the disc is ejected so the operator can insert
// the next one, while encoding continues in the background.
type ripper struct {
	app *App
}

func newRipper(app *App) *ripper { return &ripper{app: app} }

func (w *ripper) Name() string { return "rip" }

func (w *ripper) Run(ctx context.Context) error {
	w.app.log.Info("rip worker waiting", "implemented", false)
	return idle(ctx)
}
