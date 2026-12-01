// Package ffmpeg builds ffmpeg argument lists and runs ffmpeg and ffprobe.
//
// Two things are kept apart on purpose. BuildArgs is a pure function that
// turns an EncodeSpec into an argument list and can be tested with fixed
// expected output. The driver only executes what BuildArgs produced and
// parses progress. Nothing in this package decides which audio track to use;
// that is mapping.Audio's job.
//
// The video formats live in presets.json. The file is embedded in the binary,
// and a presets.json next to the executable takes precedence, so an operator
// can add or change a format without rebuilding. The configuration file stores
// the ID of one of them and never stores flags itself. An operator whose format
// is not in the file writes the whole encode argument list into the
// configuration, and the generated content arguments are then skipped.
package ffmpeg

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/execx"
	"hanstheripper/internal/stub"
	"hanstheripper/internal/tool"
)

// Prober runs ffprobe on a file. It is used to verify a rip, to plan the
// encode, and to verify the encoded file.
type Prober interface {
	// IsReady reports whether the ffprobe executable can be used.
	IsReady() error
	// Version reports the version of the ffprobe executable.
	Version(ctx context.Context) (string, error)
	Probe(ctx context.Context, path string) (domain.Media, error)
}

// Encoder runs one ffmpeg invocation for one input file.
type Encoder interface {
	// IsReady reports whether the ffmpeg executable can be used.
	IsReady() error
	// Version reports the version of the ffmpeg executable.
	Version(ctx context.Context) (string, error)
	// CheckPreset runs a short synthetic encode with the preset.
	CheckPreset(ctx context.Context, preset Preset) error
	Encode(ctx context.Context, spec EncodeSpec) (EncodeResult, error)
}

// AudioTrack is one audio track to produce. On the input side it names the
// source track to copy from, so Source is the zero-based position among the
// audio tracks of the input, which is what the generated "-map 0:a:N" refers
// to. The container index that ffprobe reports is not used.
//
// Language does double duty: every subtitle stream in that language is copied
// into the output as well, because a subtitle track costs almost no space and
// a file without subtitles in its own audio language is a worse file.
type AudioTrack struct {
	Source   int
	Codec    string
	Channels int
	Bitrate  string
	Language string
	Title    string
	Default  bool
}

// Preset is one video format: the flags that encode the picture, the height
// cap the format asks for, and the flags that do the scaling.
//
// The cap is information for the encoder, not a flag: the arguments carry the
// concrete height. It exists so that a shorter source is never scaled up,
// which would add work and no detail.
type Preset struct {
	// ID is the value the configuration file stores, for example
	// "hevc-quality".
	ID string `json:"id"`
	// Name is the complete label shown in the editor. Hardware and software
	// formats are distinguished by the icon at its start.
	Name string `json:"name"`
	// Args are the video flags emitted for this format.
	Args []string `json:"args"`
	// MaxHeight is the tallest picture the format wants. Zero keeps the
	// source resolution.
	MaxHeight int `json:"max_height"`
	// ScalingArgs are emitted after Args when the source is taller than
	// MaxHeight.
	ScalingArgs []string `json:"scaling_args"`
}

// DefaultPresetID is the format a fresh configuration names.
const DefaultPresetID = "hevc-quality"

// EncodeSpec is everything one ffmpeg invocation needs. The argument lists
// are already validated and contain no "-i"; the single input is In.
type EncodeSpec struct {
	In  string
	Out string
	// Trim is nil for a full-length title and set for a split row. A trim
	// maps to -ss before -i and -t for the duration.
	Trim *domain.Trim
	// SourceHeight is the height of the first video stream of In, as ffprobe
	// reported it. It decides whether the preset's scaling arguments are
	// used; zero means the height is unknown, and nothing is scaled then.
	SourceHeight int
	// Preset is the video format to encode with. It is ignored when
	// CustomArgs is not empty.
	Preset Preset
	// CustomArgs, when not empty, replace every generated content argument:
	// the video format, the audio flags, and the subtitle rule. The encoder
	// still adds the input, the trim, the chapter mapping, the progress
	// output, and the output path, because an argument list without them
	// does not run.
	CustomArgs []string
	// Audio is one track per audio target and kept language, in the order the
	// output should carry them.
	Audio []AudioTrack
	// MapChapters is true for full-length titles and false for split rows,
	// where ffmpeg would otherwise keep the source chapter timestamps.
	MapChapters bool
	Log         io.Writer
	Progress    func(domain.Progress)
}

// EncodeResult is the outcome of one successful encode, including the ffprobe
// run that verifies the output.
type EncodeResult struct {
	Path  string
	Media domain.Media
}

// Options is the configuration the drivers need.
type Options struct {
	// Binary is the ffmpeg or ffprobe executable, depending on the
	// constructor.
	Binary string
}

// NewProber returns a Prober that runs opts.Binary, which must be ffprobe.
// Construction cannot fail; IsReady reports whether the binary can be used.
func NewProber(runner execx.Runner, opts Options) Prober {
	return &prober{runner: runner, opts: opts}
}

// NewEncoder returns an Encoder that runs opts.Binary, which must be ffmpeg.
// Construction cannot fail; IsReady reports whether the binary can be used.
func NewEncoder(runner execx.Runner, opts Options) Encoder {
	return &encoder{runner: runner, opts: opts}
}

type prober struct {
	runner execx.Runner
	opts   Options
}

var _ Prober = (*prober)(nil)

func (p *prober) IsReady() error {
	return tool.Ready("ffprobe", p.opts.Binary)
}

func (p *prober) Version(ctx context.Context) (string, error) {
	bin, err := tool.Open("ffprobe", p.opts.Binary)
	if err != nil {
		return "", err
	}
	return bin.Version(ctx, "-version")
}

func (p *prober) Probe(ctx context.Context, path string) (domain.Media, error) {
	return domain.Media{}, fmt.Errorf("ffprobe: %s: %w", path, stub.ErrNotImplemented)
}

type encoder struct {
	runner execx.Runner
	opts   Options
}

var _ Encoder = (*encoder)(nil)

func (e *encoder) IsReady() error {
	return tool.Ready("ffmpeg", e.opts.Binary)
}

func (e *encoder) Version(ctx context.Context) (string, error) {
	bin, err := tool.Open("ffmpeg", e.opts.Binary)
	if err != nil {
		return "", err
	}
	return bin.Version(ctx, "-version")
}

func (e *encoder) CheckPreset(ctx context.Context, preset Preset) error {
	return CheckPreset(ctx, e.opts.Binary, preset)
}

func (e *encoder) Encode(ctx context.Context, spec EncodeSpec) (EncodeResult, error) {
	return EncodeResult{}, fmt.Errorf("ffmpeg: %s: %w", spec.In, stub.ErrNotImplemented)
}

// CheckPreset runs a very short encode with the preset's video arguments
// against a synthetic input. It reports an error when ffmpeg cannot use the
// encoder, the container, or the scaling arguments on this system.
//
// The check does not prove that a real title will encode. It exercises the
// preset itself, not the stream layout of a particular source file.
func CheckPreset(ctx context.Context, binary string, preset Preset) error {
	bin, err := tool.Open("ffmpeg", binary)
	if err != nil {
		return err
	}

	dir, err := os.MkdirTemp("", "hanstheripper-ffmpeg-check-")
	if err != nil {
		return fmt.Errorf("ffmpeg preset %q: %w", preset.ID, err)
	}
	defer os.RemoveAll(dir)

	// A capped preset needs a taller source, otherwise its scaling arguments
	// would not run and a broken filter would go unnoticed.
	width, height := 640, 360
	if preset.MaxHeight > 0 {
		height = preset.MaxHeight + 2
	}

	inputPath := filepath.Join(dir, "input.mkv")
	outputPath := filepath.Join(dir, "output.mkv")
	source := fmt.Sprintf("testsrc2=size=%dx%d:rate=1", width, height)

	inputArgs := []string{
		"-hide_banner", "-nostdin", "-v", "error", "-xerror", "-y",
		"-f", "lavfi", "-i", source,
		"-frames:v", "1",
		"-c:v", "mpeg4",
		"-f", "matroska", inputPath,
	}
	if err := runCheck(ctx, bin, inputArgs); err != nil {
		return fmt.Errorf("ffmpeg preset %q: synthetic input: %w", preset.ID, err)
	}

	args := []string{
		"-hide_banner", "-nostdin", "-v", "error", "-xerror", "-y",
		"-i", inputPath,
		"-frames:v", "1",
	}
	args = append(args, preset.Args...)
	args = append(args, preset.ScalingArgs...)
	args = append(args, "-f", "matroska", outputPath)

	if err := runCheck(ctx, bin, args); err != nil {
		return fmt.Errorf("ffmpeg preset %q: %w", preset.ID, err)
	}
	return nil
}

func runCheck(ctx context.Context, bin *tool.Tool, args []string) error {
	output, err := bin.Output(ctx, args...)
	if err == nil {
		return nil
	}
	if detail := strings.TrimSpace(string(output)); detail != "" {
		return fmt.Errorf("%w: %s", err, detail)
	}
	return err
}

// ScaleHeight returns the height the picture must be scaled to, or zero when
// it is kept as it is.
//
// A source that is not taller than the cap is never scaled up: upscaling adds
// work and no detail, and a 576-line source is the resolution it is. A format
// that cannot be filtered must therefore keep its cap at zero, which is what
// the copy format in Presets does and what the configuration checks.
func ScaleHeight(sourceHeight, maxHeight int) int {
	if sourceHeight <= 0 || maxHeight <= 0 {
		return 0
	}
	if sourceHeight <= maxHeight {
		return 0
	}
	return maxHeight
}

// BuildArgs returns the argument list for spec.Out and writes only to
// spec.Out+".tmp.mkv"; the caller renames it once Encode has verified it.
//
// The generated order is fixed: input, trim, video (including the scaling
// arguments that ScaleHeight decided on), audio (grouped by language and then
// by target), subtitles, chapters, progress, output. With spec.CustomArgs set,
// the video, audio, and subtitle arguments are replaced by that list and the
// remaining arguments stay.
//
// The subtitle argument is generated rather than configured: every subtitle
// stream whose language matches one of the audio tracks is copied. A language
// without subtitle streams simply contributes none.
func BuildArgs(spec EncodeSpec) ([]string, error) {
	return nil, fmt.Errorf("ffmpeg: build arguments: %w", stub.ErrNotImplemented)
}

// ValidateSpec checks the rules the encoder relies on: exactly one default
// audio target, no "-i" in the custom argument list, and a non-empty output
// path. It is called at startup for the configured lists and again for every
// spec.
func ValidateSpec(spec EncodeSpec) error {
	return fmt.Errorf("ffmpeg: validate spec: %w", stub.ErrNotImplemented)
}
