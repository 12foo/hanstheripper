package pipeline

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/event"
	"hanstheripper/internal/ffmpeg"
	"hanstheripper/internal/lang"
	"hanstheripper/internal/mapping"
	"hanstheripper/internal/store"
)

// encoder transcodes one ripped title into one library file.
//
// The loop claims the oldest title whose rip is finished, reads the ffprobe
// result of the ripped file, builds the audio tracks, turns the configured
// format into an ffmpeg argument list, runs the encode to a temporary name,
// verifies the output with ffprobe, and records it as encoded.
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
			w.app.log.Error("encode stage", "error", err)
		}

		// Wake the other stages only after a transition, and look again
		// immediately when a title was actually processed.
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
// database changed, so the caller should look again immediately.
func (w *encoder) runOnce(ctx context.Context) (bool, error) {
	if w.app.deps.Store == nil {
		return false, nil
	}
	// An application without an ffmpeg driver has no encode stage. It would be
	// a configuration mistake in production, where the driver is always built,
	// but a test that exercises only the rip stage must not crash here.
	if w.app.Encoder() == nil {
		return false, nil
	}

	title, workCtx, finish, err := func() (*domain.Title, context.Context, func(), error) {
		// The claim and the registration happen under the gate a reset takes
		// for writing. A reset that starts after this point cancels the work;
		// one that finished before it leaves nothing to claim.
		w.app.claimMu.RLock()
		defer w.app.claimMu.RUnlock()

		title, err := w.app.deps.Store.ClaimEncode(ctx)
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

	if err := w.encodeTitle(workCtx, *title); err != nil {
		return true, err
	}
	return true, nil
}

// encodeTitle prepares and runs the encode of one claimed title. A failed
// encode is recorded by failTitle and is not an error for the worker; only a
// failure that leaves the row in an unknown state is returned.
func (w *encoder) encodeTitle(ctx context.Context, title domain.Title) error {
	cfg := w.app.Config()
	db := w.app.deps.Store

	if title.Media == nil {
		return w.failTitle(ctx, title, "", fmt.Errorf("%s has no probe result from its rip", title.SourceFileName))
	}
	if title.RipPath == "" {
		return w.failTitle(ctx, title, "", fmt.Errorf("%s has no ripped file", title.SourceFileName))
	}
	if title.OutPath == "" {
		return w.failTitle(ctx, title, "", fmt.Errorf("%s has no library path", title.SourceFileName))
	}
	if _, err := os.Stat(title.RipPath); err != nil {
		return w.failTitle(ctx, title, "", fmt.Errorf("the ripped file of %s: %w", title.SourceFileName, err))
	}

	outDir := filepath.Join(cfg.StagingDir, title.DiscID, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return w.failTitle(ctx, title, "", err)
	}
	stem := strconv.FormatInt(title.ID, 10)
	outPath := encodedPath(cfg.StagingDir, title.DiscID, title.ID)
	logPath := filepath.Join(outDir, stem+".log")

	logFile, err := os.Create(logPath)
	if err != nil {
		return w.failTitle(ctx, title, "", err)
	}
	defer logFile.Close()

	if err := db.SetPubLog(ctx, title.ID, logPath); err != nil {
		return err
	}

	spec, warnings, err := w.encodeSpec(cfg, title, outPath, logFile)
	if err != nil {
		return w.failTitle(ctx, title, logPath, err)
	}
	for _, warning := range warnings {
		writeLog(logFile, "warning: %s", warning.Message)
		w.app.log.Warn("encode warning",
			"disc", title.DiscID, "title", title.SourceFileName,
			"about", warning.Title, "warning", warning.Message)
	}

	w.app.log.Info("encoding title",
		"disc", title.DiscID, "title", title.SourceFileName,
		"attempt", title.PubAttempt, "format", formatID(spec), "file", outPath)

	// remove the leftovers of an interrupted attempt. A completed output is
	// replaced too: the row is being encoded again, so the old file is not
	// the result of this attempt.
	if err := os.Remove(ffmpeg.TemporaryPath(outPath)); err != nil && !os.IsNotExist(err) {
		return w.failTitle(ctx, title, logPath, err)
	}
	if err := os.Remove(outPath); err != nil && !os.IsNotExist(err) {
		return w.failTitle(ctx, title, logPath, err)
	}

	encodeCtx, cancel := context.WithTimeout(ctx, cfg.EncodeTimeout)
	result, err := w.app.Encoder().Encode(encodeCtx, spec)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			// The process is shutting down. The row stays in encoding and
			// startup recovery puts it back to pending; counting this as a
			// failed attempt would penalise the disc for the operator's
			// restart.
			return nil
		}
		return w.failTitle(ctx, title, logPath, err)
	}

	if err := verifyEncode(title, spec, result.Media, logFile); err != nil {
		return w.failTitle(ctx, title, logPath, err)
	}

	// The rename is the step that makes the encoded file the one the
	// publisher will pick up; it happens only after the output has been
	// verified.
	if err := os.Rename(result.Path, outPath); err != nil {
		return w.failTitle(ctx, title, logPath, err)
	}

	if err := db.SetEncoded(ctx, title.ID); err != nil {
		return err
	}

	w.app.log.Info("encode finished",
		"disc", title.DiscID, "title", title.SourceFileName,
		"file", outPath, "duration", result.Media.Duration, "size", result.Media.SizeBytes)
	publishTitleEvent(w.app.Bus(), title.DiscID, title.ID)
	return nil
}

// encodeSpec turns the configured format, the audio targets, and the ripped
// file into one encoder specification.
func (w *encoder) encodeSpec(
	cfg config.Config,
	title domain.Title,
	outPath string,
	log io.Writer,
) (ffmpeg.EncodeSpec, []mapping.Warning, error) {
	spec := ffmpeg.EncodeSpec{
		In:     title.RipPath,
		Out:    outPath,
		Trim:   title.Trim,
		Source: sourceOf(*title.Media),
		Caps:   w.app.Caps(),
		// A split row gets -map_chapters -1, because ffmpeg would keep the
		// source chapter timestamps, which are wrong after a trim.
		MapChapters: title.Trim == nil,
		Expected:    title.Duration,
		Log:         log,
		Progress:    w.progressReporter(title.DiscID, title.ID),
	}
	if title.Trim != nil {
		spec.Expected = title.Trim.Duration
	}

	// The custom list replaces the video, audio, and subtitle groups, so there
	// is nothing this stage can derive for them.
	spec.CustomArgs = cfg.Encode.CustomArgs
	if len(spec.CustomArgs) > 0 {
		return spec, nil, nil
	}

	preset, ok := ffmpeg.PresetByID(cfg.Encode.Video.Format)
	if !ok {
		return spec, nil, fmt.Errorf("the video format %q is not in the preset list", cfg.Encode.Video.Format)
	}
	spec.Preset = preset

	audio, warnings, err := mapping.Audio(*title.Media, cfg.AudioLangs, cfg.AudioTargets)
	if err != nil {
		return spec, nil, err
	}
	spec.Audio = audio
	return spec, warnings, nil
}

// sourceOf describes the picture of a ripped file for the encoder. A stream
// the probe could not classify stays zero, which the resolver treats as "do
// not assume": such a title is encoded the way it was before hardware
// support existed.
func sourceOf(media domain.Media) ffmpeg.Source {
	for _, track := range media.Tracks {
		if track.Kind != domain.TrackVideo {
			continue
		}
		return ffmpeg.Source{
			Codec:      track.Codec,
			PixFmt:     track.PixFmt,
			Height:     track.Height,
			FieldOrder: track.FieldOrder,
		}
	}
	return ffmpeg.Source{}
}

func formatID(spec ffmpeg.EncodeSpec) string {
	if len(spec.CustomArgs) > 0 {
		return "custom_args"
	}
	return spec.Preset.ID
}

// failTitle records a failed attempt. The title goes back to pending while
// attempts are left and becomes failed after the last one, so a title that
// keeps failing ends up visible instead of being retried forever.
func (w *encoder) failTitle(ctx context.Context, title domain.Title, logPath string, cause error) error {
	recordLogError(logPath, cause)
	message := cause.Error()
	db := w.app.deps.Store

	if title.PubAttempt >= store.PubAttemptLimit {
		if err := db.SetEncodeFailed(ctx, title.ID, message, logPath); err != nil {
			return err
		}
		w.app.log.Error("encode failed",
			"title", title.SourceFileName, "attempt", title.PubAttempt, "error", message)
	} else {
		if err := db.ResetEncode(ctx, title.ID, message, logPath); err != nil {
			return err
		}
		w.app.log.Warn("encode failed, retrying",
			"title", title.SourceFileName, "attempt", title.PubAttempt, "error", message)
	}
	publishTitleEvent(w.app.Bus(), title.DiscID, title.ID)
	return nil
}

// progressReporter throttles progress events to one per second, as the design
// requires. Progress is a hint; the title row is the truth.
func (w *encoder) progressReporter(discID string, titleID int64) func(domain.Progress) {
	return progressReporter(w.app.Bus(), domain.StageEncode, discID, titleID)
}

// verifyEncode checks the encoded file against what the encode intended. The
// duration, the presence of a picture, and a lost chapter list are checked
// for every encode; the codec, the height, and the audio track set are the
// checks that custom_args makes impossible.
func verifyEncode(title domain.Title, spec ffmpeg.EncodeSpec, media domain.Media, log io.Writer) error {
	if spec.Expected <= 0 {
		return fmt.Errorf("%s has no duration to verify the encode against", title.SourceFileName)
	}
	if media.Duration <= 0 {
		return fmt.Errorf("the encoded file of %s reports no duration", title.SourceFileName)
	}
	difference := absDiff(media.Duration, spec.Expected)
	if difference > time.Duration(float64(spec.Expected)*0.01) {
		return fmt.Errorf("the encode of %s lasts %s, want %s",
			title.SourceFileName, media.Duration, spec.Expected)
	}

	video := media.TracksOf(domain.TrackVideo)
	if len(video) == 0 {
		return fmt.Errorf("the encoded file of %s has no video stream", title.SourceFileName)
	}

	if spec.MapChapters && title.Media != nil && len(title.Media.Chapters) > 0 && len(media.Chapters) == 0 {
		writeLog(log, "warning: the source had %d chapters and the encoded file has none",
			len(title.Media.Chapters))
	}

	if len(spec.CustomArgs) > 0 {
		writeLog(log, "skipped: the codec, height, audio track, and subtitle checks cannot be made with custom_args")
		return nil
	}

	if len(video) != 1 {
		return fmt.Errorf("the encoded file of %s has %d video streams, want one",
			title.SourceFileName, len(video))
	}

	// The expected height is what the plan predicted: the cap when the source
	// was taller, the source height otherwise. An unknown source height cannot
	// be checked.
	plan, planErr := ffmpeg.Resolve(spec.Preset, spec.Source, spec.Caps)
	if planErr != nil {
		return planErr
	}
	if plan.Height > 0 && video[0].Height != plan.Height {
		return fmt.Errorf("the encoded picture of %s is %d lines tall, want %d",
			title.SourceFileName, video[0].Height, plan.Height)
	}

	// A chain that was supposed to deinterlace but left the frame marked
	// interlaced encodes the comb teeth as detail, which no player can undo.
	if plan.Deinterlaced && isInterlacedOrder(video[0].FieldOrder) {
		writeLog(log, "warning: %s was deinterlaced but the encoded file is still marked %s",
			title.SourceFileName, video[0].FieldOrder)
	}

	audio := media.TracksOf(domain.TrackAudio)
	if len(audio) != len(spec.Audio) {
		return fmt.Errorf("the encoded file of %s has %d audio tracks, want %d",
			title.SourceFileName, len(audio), len(spec.Audio))
	}
	for i, want := range spec.Audio {
		got := audio[i]
		if got.Codec != want.Codec {
			return fmt.Errorf("audio track %d of %s is %s, want %s",
				i+1, title.SourceFileName, got.Codec, want.Codec)
		}
		if lang.Canonical(got.Language) != lang.Canonical(want.Language) {
			return fmt.Errorf("audio track %d of %s is %q, want %q",
				i+1, title.SourceFileName, got.Language, want.Language)
		}
		if got.Channels != want.Channels {
			// A mono or stereo source legitimately produces fewer channels
			// than a surround target asked for, so this is not a failure.
			writeLog(log, "warning: audio track %d of %s has %d channels, want %d",
				i+1, title.SourceFileName, got.Channels, want.Channels)
		}
	}

	if title.Media != nil {
		want := len(title.Media.TracksOf(domain.TrackSubtitle))
		got := len(media.TracksOf(domain.TrackSubtitle))
		if got < want {
			return fmt.Errorf("the encoded file of %s has %d subtitle tracks, want %d",
				title.SourceFileName, got, want)
		}
	}
	return nil
}

func writeLog(log io.Writer, format string, args ...any) {
	if log == nil {
		return
	}
	fmt.Fprintf(log, format+"\n", args...)
}

// isInterlacedOrder reports whether an ffprobe field order marks a frame as
// interlaced.
func isInterlacedOrder(order string) bool {
	switch strings.ToLower(strings.TrimSpace(order)) {
	case "tt", "bb", "tb", "bt", "tff", "bff":
		return true
	default:
		return false
	}
}

// publishTitleEvent reports that one title changed and that its disc changed,
// so the interface re-reads both.
func publishTitleEvent(bus event.Bus, discID string, titleID int64) {
	at := time.Now()
	bus.Publish(event.Event{Type: event.TitleChanged, DiscID: discID, TitleID: titleID, At: at})
	bus.Publish(event.Event{Type: event.DiscChanged, DiscID: discID, At: at})
}
