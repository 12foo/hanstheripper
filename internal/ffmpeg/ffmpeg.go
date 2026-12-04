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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/execx"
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

// Preset is one video format as the operator describes it: which codec, which
// encoder family, how good, how fast, and how tall. It does not carry ffmpeg
// flags. Resolve turns a preset plus the source plus the machine's capabilities
// into the argument list, so one entry covers every graphics card and both
// the hardware and the software path.
type Preset struct {
	// ID is the value the configuration file stores, for example
	// "hevc-1080p".
	ID string `json:"id"`
	// Name is the complete label shown in the editor.
	Name string `json:"name"`
	// Codec is "hevc", "h264", or "copy".
	Codec string `json:"codec"`
	// Encoder is "hardware" or "software". A software preset stays on the
	// CPU even on a machine with a graphics card, because the operator asked
	// for that; a hardware preset uses the GPU wherever the card allows it.
	Encoder EncoderFamily `json:"encoder"`
	// MaxHeight is the tallest picture the format wants. Zero keeps the
	// source resolution.
	MaxHeight int `json:"max_height"`
	// Quality carries the numbers for both paths. CRF is what libx265 and
	// libx264 are given, CQ what NVENC is given; they are the same number so
	// that choosing hardware is not silently a quality change.
	Quality Quality `json:"quality"`
	// Speed is the encoder's speed name: "medium" for the software
	// encoders, a number or "auto" for NVENC. "auto" resolves to the
	// fastest preset this card's NVENC generation supports.
	Speed string `json:"speed"`
	// Args, when not empty, are the whole video argument list written by the
	// operator. Resolve emits them unchanged and derives nothing, which keeps
	// a hand-written format working exactly as it did before presets became
	// declarative.
	Args []string `json:"args,omitempty"`
	// ScalingArgs belong to an operator-written format and supply the -vf
	// value that runs when the source is taller than MaxHeight.
	ScalingArgs []string `json:"scaling_args,omitempty"`
}

// EncoderFamily names which processor produces the picture.
type EncoderFamily string

const (
	// EncoderSoftware keeps every stage on the CPU.
	EncoderSoftware EncoderFamily = "software"
	// EncoderHardware puts the picture on the graphics card.
	EncoderHardware EncoderFamily = "hardware"
)

// Quality is the quality setting of a preset on both paths.
type Quality struct {
	// CRF is the constant rate factor of libx265 and libx264.
	CRF int `json:"crf"`
	// CQ is the constant quantiser of NVENC.
	CQ int `json:"cq"`
}

// UnmarshalJSON accepts both the object form and a bare number, so that a
// hand-written preset can say 22 where this package expects the pair.
func (q *Quality) UnmarshalJSON(data []byte) error {
	type plain Quality
	var object plain
	if err := json.Unmarshal(data, &object); err == nil {
		*q = Quality(object)
		return nil
	}
	var number int
	if err := json.Unmarshal(data, &number); err != nil {
		return fmt.Errorf("quality must be a number or an object with crf and cq")
	}
	*q = Quality{CRF: number, CQ: number}
	return nil
}

// DefaultPresetID is the format a fresh configuration names.
const DefaultPresetID = "hevc-1080p"

// EncodeSpec is everything one ffmpeg invocation needs. The argument lists
// are already validated and contain no "-i"; the single input is In.
type EncodeSpec struct {
	In  string
	Out string
	// Trim is nil for a full-length title and set for a split row. A trim
	// maps to -ss before -i and -t for the duration.
	Trim *domain.Trim
	// Expected is the duration the output should have: the title duration
	// for a full-length title and the trim duration for a split row. The
	// encoder reports progress against it, and the caller verifies the
	// encoded file against it.
	Expected time.Duration
	// Source describes the picture in In: codec, pixel format, height, and
	// field order, as ffprobe reported them. Resolve uses it to decide what
	// runs on the GPU and whether the picture has to be deinterlaced.
	Source Source
	// Caps is what the machine's graphics hardware can do. A zero value
	// encodes a hardware preset with an error instead of silently falling
	// back to the CPU.
	Caps Capabilities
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
	// Path is the temporary file ffmpeg wrote. The caller verifies the
	// result and renames it to the output path; the rename is what makes the
	// file the one the publisher picks up.
	Path string
	// Media is what ffprobe reported about the temporary file.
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
	if runner == nil {
		runner = execx.ExecRunner{}
	}
	return &prober{runner: runner, opts: opts}
}

// NewEncoder returns an Encoder that runs opts.Binary, which must be ffmpeg.
// The prober is used to inspect the encoded file before Encode returns; a nil
// prober makes Encode fail instead of returning an unchecked result.
// Construction cannot fail; IsReady reports whether the binary can be used.
func NewEncoder(runner execx.Runner, prober Prober, opts Options) Encoder {
	if runner == nil {
		runner = execx.ExecRunner{}
	}
	return &encoder{runner: runner, prober: prober, opts: opts}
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

type encoder struct {
	runner execx.Runner
	prober Prober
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
	bin, err := tool.Open("ffmpeg", e.opts.Binary)
	if err != nil {
		return EncodeResult{}, fmt.Errorf("ffmpeg: %s: %w", spec.In, err)
	}
	args, err := BuildArgs(spec)
	if err != nil {
		return EncodeResult{}, fmt.Errorf("ffmpeg: %s: %w", spec.In, err)
	}

	temporary := TemporaryPath(spec.Out)
	if spec.Log != nil {
		if len(spec.CustomArgs) == 0 {
			// The plan says which decode ran and why, next to the command
			// line that carries it out. Without it, a slower-than-expected
			// encode means reading the arguments.
			if plan, planErr := Resolve(spec.Preset, spec.Source, spec.Caps); planErr == nil {
				fmt.Fprintf(spec.Log, "plan: %s\n", plan.Explain)
			}
		}
		fmt.Fprintf(spec.Log, "ffmpeg %s\n", strings.Join(args, " "))
	}

	var stderrTail []string
	exit, err := e.runner.Run(ctx, execx.Cmd{
		Path: bin.Path,
		Args: args,
		Env:  []string{"LC_ALL=C"},
	}, execx.SinkFunc{
		OnStdout: progressSink(spec),
		OnStderr: func(line []byte) {
			text := string(line)
			if spec.Log != nil {
				fmt.Fprintln(spec.Log, text)
			}
			stderrTail = appendTail(stderrTail, text, errorDetailLines)
		},
	})
	if err != nil {
		return EncodeResult{}, fmt.Errorf("ffmpeg: %s: %w", spec.In, err)
	}
	if exit.Code != 0 {
		if detail := strings.Join(stderrTail, "; "); detail != "" {
			return EncodeResult{}, fmt.Errorf("ffmpeg: %s: exited with status %d: %s",
				spec.In, exit.Code, detail)
		}
		return EncodeResult{}, fmt.Errorf("ffmpeg: %s: exited with status %d", spec.In, exit.Code)
	}

	// The output is probed before the caller renames it, so a file that
	// ffmpeg claimed to write but did not finish cannot reach the library.
	if e.prober == nil {
		return EncodeResult{}, fmt.Errorf("ffmpeg: %s: no ffprobe is configured", spec.In)
	}
	media, err := e.prober.Probe(ctx, temporary)
	if err != nil {
		return EncodeResult{}, fmt.Errorf("ffmpeg: %s: %w", spec.In, err)
	}
	return EncodeResult{Path: temporary, Media: media}, nil
}

// CheckPreset runs a very short encode with the preset's video arguments
// against a synthetic input. It reports an error when ffmpeg cannot use the
// encoder, the container, or the scaling arguments on this system.
//
// The check does not prove that a real title will encode. It exercises the
// preset itself, not the stream layout of a particular source file. For a
// declarative preset it tries both paths that the source can take: the
// hardware path on a progressive source, which also proves that scale_cuda and
// NVENC initialise on this card, and the software path on an interlaced one,
// which is the chain a DVD gets.
func CheckPreset(ctx context.Context, binary string, preset Preset) error {
	if !preset.isDeclarative() {
		return checkOperatorPreset(ctx, binary, preset)
	}

	caps := CachedCapabilities()
	if preset.Encoder == EncoderHardware && !caps.NVENC() {
		return fmt.Errorf("preset %q encodes on the GPU, but this machine reports no NVIDIA device", preset.ID)
	}

	// A capped preset needs a taller source, otherwise its scaling arguments
	// would not run and a broken filter would go unnoticed.
	height := 576
	if preset.MaxHeight > 0 {
		height = preset.MaxHeight + 2
	}

	cases := []struct {
		name   string
		source Source
	}{
		{"progressive", Source{Codec: sourceCodecFor(preset.Codec), PixFmt: "yuv420p", Height: height, FieldOrder: "progressive"}},
		{"interlaced", Source{Codec: sourceCodecFor(preset.Codec), PixFmt: "yuv420p", Height: height, FieldOrder: "tt"}},
	}

	for _, c := range cases {
		if err := checkPlan(ctx, binary, preset, c.source, caps); err != nil {
			return fmt.Errorf("ffmpeg preset %q: %s source: %w", preset.ID, c.name, err)
		}
	}
	return nil
}

// sourceCodecFor names a synthetic video codec that the hardware path can
// decode, so that the check exercises the GPU decode rather than the fallback
// branch.
func sourceCodecFor(codec string) string {
	if codec == "h264" {
		return "h264"
	}
	return "hevc"
}

// checkPlan runs one synthetic encode through the plan that Resolve produces
// for the given source.
func checkPlan(ctx context.Context, binary string, preset Preset, source Source, caps Capabilities) error {
	bin, err := tool.Open("ffmpeg", binary)
	if err != nil {
		return err
	}

	dir, err := os.MkdirTemp("", "hanstheripper-ffmpeg-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	inputPath := filepath.Join(dir, "input.mkv")
	outputPath := filepath.Join(dir, "output.mkv")
	inputArgs := []string{
		"-hide_banner", "-nostdin", "-v", "error", "-xerror", "-y",
		"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=640x%d:rate=1", source.Height),
		"-frames:v", "1",
		"-c:v", "mpeg4",
		"-f", "matroska", inputPath,
	}
	if err := runCheck(ctx, bin, inputArgs); err != nil {
		return fmt.Errorf("synthetic input: %w", err)
	}

	plan, err := Resolve(preset, source, caps)
	if err != nil {
		return err
	}

	args := []string{"-hide_banner", "-nostdin", "-v", "error", "-xerror", "-y"}
	args = append(args, plan.InputArgs...)
	args = append(args, "-i", inputPath, "-frames:v", "1")
	args = append(args, plan.VideoArgs...)
	if plan.FilterChain != "" {
		args = append(args, "-vf", plan.FilterChain)
	}
	args = append(args, "-f", "matroska", outputPath)

	if err := runCheck(ctx, bin, args); err != nil {
		return err
	}
	return nil
}

// checkOperatorPreset runs a short encode with an argument list the operator
// wrote. Nothing is resolved, because the list is the whole decision.
func checkOperatorPreset(ctx context.Context, binary string, preset Preset) error {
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
	if err := ValidateSpec(spec); err != nil {
		return nil, err
	}

	args := []string{"-nostdin", "-y"}
	if spec.Trim != nil {
		// -ss before -i makes ffmpeg seek instead of decoding everything up
		// to the start, and -t bounds how much input is read after the seek.
		args = append(args, "-ss", seconds(spec.Trim.Start), "-t", seconds(spec.Trim.Duration))
	}

	if len(spec.CustomArgs) > 0 {
		args = append(args, "-i", spec.In)
		// The operator's list is the whole content argument list. Only the
		// arguments no list can do without are added below.
		args = append(args, spec.CustomArgs...)
	} else {
		plan, err := Resolve(spec.Preset, spec.Source, spec.Caps)
		if err != nil {
			return nil, err
		}
		// The input arguments come before -i on purpose: that is where the
		// decoder is chosen.
		args = append(args, plan.InputArgs...)
		args = append(args, "-i", spec.In)
		args = append(args, "-map", "0:v:0")
		args = append(args, plan.VideoArgs...)
		if plan.FilterChain != "" {
			args = append(args, "-vf", plan.FilterChain)
		}
		args = appendAudioArgs(args, spec.Audio)
		// The rip already filtered the subtitle streams by language, so every
		// subtitle stream that is left is copied.
		args = append(args, "-map", "0:s?", "-c:s", "copy")
	}

	chapters := "0"
	if !spec.MapChapters {
		chapters = "-1"
	}
	args = append(args, "-map_chapters", chapters, "-progress", "pipe:1", "-nostats", TemporaryPath(spec.Out))
	return args, nil
}

// ValidateSpec checks the rules the encoder relies on: exactly one default
// audio target, no "-i" in the custom argument list, and a non-empty output
// path. It is called at startup for the configured lists and again for every
// spec.
func ValidateSpec(spec EncodeSpec) error {
	var errs []error

	if strings.TrimSpace(spec.In) == "" {
		errs = append(errs, errors.New("the input path is empty"))
	}
	if strings.TrimSpace(spec.Out) == "" {
		errs = append(errs, errors.New("the output path is empty"))
	}
	if spec.Trim != nil {
		if spec.Trim.Start < 0 {
			errs = append(errs, fmt.Errorf("the trim starts at %s", spec.Trim.Start))
		}
		if spec.Trim.Duration <= 0 {
			errs = append(errs, fmt.Errorf("the trim lasts %s", spec.Trim.Duration))
		}
	}

	if len(spec.CustomArgs) == 0 && spec.Preset.Codec == "" && len(spec.Preset.Args) == 0 {
		errs = append(errs, errors.New("the video format names neither a codec nor arguments"))
	}
	for _, arg := range spec.CustomArgs {
		if arg == "-i" {
			errs = append(errs, errors.New("custom_args must not contain -i; the input file is supplied by the encoder"))
		}
	}

	defaults := 0
	for i, track := range spec.Audio {
		where := fmt.Sprintf("audio track %d", i)
		if track.Source < 0 {
			errs = append(errs, fmt.Errorf("%s has source %d", where, track.Source))
		}
		if track.Codec == "" {
			errs = append(errs, fmt.Errorf("%s has no codec", where))
		}
		if track.Channels <= 0 {
			errs = append(errs, fmt.Errorf("%s has %d channels", where, track.Channels))
		}
		if track.Bitrate == "" {
			errs = append(errs, fmt.Errorf("%s has no bitrate", where))
		}
		if track.Language == "" {
			errs = append(errs, fmt.Errorf("%s has no language", where))
		}
		if track.Default {
			defaults++
		}
	}
	if len(spec.Audio) > 0 && defaults != 1 {
		errs = append(errs, fmt.Errorf("exactly one audio track must be the default, found %d", defaults))
	}

	return errors.Join(errs...)
}

// TemporaryPath returns the name ffmpeg writes. It carries the output
// extension so that ffmpeg picks the same container as for the final name,
// and it sits beside the output so the rename stays in one directory.
func TemporaryPath(out string) string { return out + ".tmp.mkv" }

// appendAudioArgs emits the audio group. One -map per track names the source
// track by its position among the input's audio tracks; the -c:a:N, -ac:a:N,
// and -b:a:N flags name the output track by the same position.
func appendAudioArgs(args []string, tracks []AudioTrack) []string {
	for i, track := range tracks {
		n := strconv.Itoa(i)
		args = append(args,
			"-map", "0:a:"+strconv.Itoa(track.Source),
			"-c:a:"+n, track.Codec,
			"-ac:a:"+n, strconv.Itoa(track.Channels),
			"-b:a:"+n, track.Bitrate,
			"-metadata:s:a:"+n, "language="+track.Language,
		)
		if track.Title != "" {
			args = append(args, "-metadata:s:a:"+n, "title="+track.Title)
		}
		disposition := "0"
		if track.Default {
			disposition = "default"
		}
		args = append(args, "-disposition:a:"+n, disposition)
	}
	return args
}

// seconds formats a duration for an ffmpeg time argument. Milliseconds are
// the finest precision a trim needs and ffmpeg accepts a decimal number of
// seconds everywhere a time is expected.
func seconds(d time.Duration) string {
	return strconv.FormatFloat(d.Seconds(), 'f', 3, 64)
}

// errorDetailLines is how many stderr lines are kept for the error message. A
// failing ffmpeg explains itself in the last few lines; the whole log would
// make the message unreadable in the interface.
const errorDetailLines = 10

func appendTail(tail []string, line string, limit int) []string {
	tail = append(tail, line)
	if len(tail) > limit {
		tail = tail[len(tail)-limit:]
	}
	return tail
}

// progressSink turns ffmpeg's -progress output into progress reports. The
// line format is one key=value pair per line; out_time_us is the output
// position in microseconds. out_time is the same value in clock notation and
// is read when a build does not report the microseconds.
func progressSink(spec EncodeSpec) func([]byte) {
	return func(line []byte) {
		if spec.Progress == nil {
			return
		}
		key, value, ok := strings.Cut(string(line), "=")
		if !ok {
			return
		}

		var done time.Duration
		switch key {
		case "out_time_us":
			microseconds, err := strconv.ParseInt(value, 10, 64)
			if err != nil || microseconds < 0 {
				return
			}
			done = time.Duration(microseconds) * time.Microsecond
		case "out_time":
			parsed, ok := parseClock(value)
			if !ok {
				return
			}
			done = parsed
		default:
			return
		}

		spec.Progress(domain.Progress{Stage: domain.StageEncode, Done: done, Total: spec.Expected})
	}
}

// parseClock reads ffmpeg's HH:MM:SS.ffffff notation.
func parseClock(value string) (time.Duration, bool) {
	parts := strings.Split(value, ":")
	if len(parts) != 3 {
		return 0, false
	}
	hours, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, false
	}
	minutes, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return 0, false
	}
	secondsPart, err := strconv.ParseFloat(parts[2], 64)
	if err != nil {
		return 0, false
	}
	return time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute +
		time.Duration(secondsPart*float64(time.Second)), true
}
