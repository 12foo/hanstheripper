// Package mapping holds the decisions of the analysis stage as pure
// functions: which title is the main feature, which title is which episode,
// which output path a title gets, and which audio tracks an encode produces.
//
// Nothing in this package starts a process or touches the database. The
// inputs are a parsed disc, stored metadata, and the configuration; the
// outputs are a plan or a reason why a human has to decide. That is what makes
// the recorded-disc fixtures useful as tests.
package mapping

import (
	"fmt"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/ffmpeg"
	"hanstheripper/internal/stub"
)

// Assignment is what one title of a disc becomes.
type Assignment struct {
	SourceFileName string
	Role           domain.Role
	// Episode is zero unless Role is RoleEpisode.
	Episode int
	// OutPath is the final library path, computed before anything is ripped
	// so that the interface can show it and the unique index can catch two
	// titles mapped to the same file.
	OutPath string
	// Trim is set only on split rows.
	Trim *domain.Trim
}

// Plan is the result of mapping one disc.
//
// A plan with Reason == domain.ReasonNone is fully resolved and the disc can
// go to the rip stage. Any other reason means the disc goes to needs_info and
// the operator resolves it; the assignments are then a pre-filled suggestion
// and must not be acted on until they are confirmed.
type Plan struct {
	Assignments []Assignment
	Reason      domain.NeedsReason
	Notes       []string
}

// Warning is a non-fatal result of planning, recorded in the log or shown in
// the interface. A warning never blocks the pipeline.
type Warning struct {
	Title   string
	Message string
}

// Movie plans a movie disc: the main feature, and everything else ignored.
func Movie(disc domain.DiscInfo, movie domain.Movie, cfg config.Config) (Plan, error) {
	return Plan{}, fmt.Errorf("mapping: plan movie %q: %w", movie.Title, stub.ErrNotImplemented)
}

// TV plans a television disc. alreadyAssigned is the highest episode number
// already assigned to this show and season by earlier discs, so that episode
// numbering continues instead of restarting at one.
func TV(disc domain.DiscInfo, show domain.Show, season domain.Season, cfg config.Config, alreadyAssigned int) (Plan, error) {
	return Plan{}, fmt.Errorf("mapping: plan %q season %d: %w", show.Name, season.Number, stub.ErrNotImplemented)
}

// StreamSelection decides, per track of one title, whether the MakeMKV
// selection rule keeps it. It returns a reason when the selection would
// produce a result that needs a human decision, for example when no audio
// track would survive.
func StreamSelection(tracks []domain.Track, cfg config.Config) (kept []bool, reason domain.NeedsReason, err error) {
	return nil, domain.ReasonNone, fmt.Errorf("mapping: resolve stream selection: %w", stub.ErrNotImplemented)
}

// Audio builds the audio tracks of one encode. For each kept language and
// each configured target it picks the best source track: a track whose
// channel count matches the target, otherwise the track with the most
// channels, preferring a lossless track on a tie.
func Audio(media domain.Media, langs []string, targets []config.AudioTarget) ([]ffmpeg.AudioTrack, []Warning, error) {
	return nil, nil, fmt.Errorf("mapping: build audio tracks: %w", stub.ErrNotImplemented)
}

// Split computes the trim ranges for a play-all title that is cut into
// episodes at chapter boundaries. It returns an error when the chapter count
// does not match the requested episode count instead of guessing boundaries;
// the operator adjusts them in the interface.
func Split(chapters []domain.Chapter, episodes int) ([]domain.Trim, error) {
	return nil, fmt.Errorf("mapping: split title into %d episodes: %w", episodes, stub.ErrNotImplemented)
}
