package pipeline

import (
	"context"
)

// analyzer turns a disc that is in the drive into a set of title rows.
//
// The loop will do this: on a trigger, mount the disc, compute the identity
// hash, check whether the disc is already known, run the MakeMKV info pass,
// query TMDB, call the mapping functions, resolve stream selection, and write
// the disc and title rows in one transaction. A disc that cannot be resolved
// goes to needs_info with a reason.
//
// Triggers are the udev hook, the startup scan, and the manual scan endpoint.
// They are coalesced: a disc that is already being analyzed is not analyzed
// twice, because the hook fires more than once for one insertion.
type analyzer struct {
	app *App
}

func newAnalyzer(app *App) *analyzer { return &analyzer{app: app} }

func (w *analyzer) Name() string { return "analyze" }

func (w *analyzer) Run(ctx context.Context) error {
	w.app.log.Info("analyze worker waiting", "implemented", false)
	return idle(ctx)
}
