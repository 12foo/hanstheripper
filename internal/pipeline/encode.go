package pipeline

import (
	"context"
)

// encoder transcodes one ripped title into one library file.
//
// The loop will do this: claim the oldest title whose rip is finished, read
// the ffprobe result of the ripped file, call mapping.Audio to build the
// audio tracks, build the ffmpeg argument list, run the encode to a temporary
// name, verify the output with ffprobe, and record it as encoded.
//
// Several encoders may run at once; the database claim decides which one gets
// a title.
type encoder struct {
	app   *App
	index int
}

func newEncoder(app *App, index int) *encoder { return &encoder{app: app, index: index} }

func (w *encoder) Name() string { return "encode" }

func (w *encoder) Run(ctx context.Context) error {
	w.app.log.Info("encode worker waiting", "worker", w.index, "implemented", false)
	return idle(ctx)
}
