package ffmpeg

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/tool"
)

// fixedProber returns one prepared probe result instead of running ffprobe.
type fixedProber struct {
	media domain.Media
	err   error
	path  string
}

func (p *fixedProber) IsReady() error                              { return nil }
func (p *fixedProber) Version(ctx context.Context) (string, error) { return "ffprobe fake", nil }

func (p *fixedProber) Probe(ctx context.Context, path string) (domain.Media, error) {
	p.path = path
	return p.media, p.err
}

func testEncoder(t *testing.T, runner *scriptedRunner, prober Prober) Encoder {
	t.Helper()
	// The configured binary has to exist for tool.Open to accept it. The
	// runner never executes it.
	path := fakeBinary(t, t.TempDir(), "ffmpeg", "true")
	return NewEncoder(runner, prober, Options{Binary: path})
}

func testAudioTracks() []AudioTrack {
	return []AudioTrack{
		{Source: 0, Codec: "aac", Channels: 2, Bitrate: "192k", Language: "eng", Title: "Stereo"},
		{Source: 0, Codec: "ac3", Channels: 6, Bitrate: "640k", Language: "eng", Title: "5.1", Default: true},
	}
}

func TestBuildArgsGeneratesTheDocumentedCommand(t *testing.T) {
	spec := EncodeSpec{
		In:  "/staging/picture.mkv",
		Out: "/staging/out/film.mkv",
		Source: Source{
			Codec: "mpeg2video", PixFmt: "yuv420p", Height: 1080, FieldOrder: "progressive",
		},
		Caps:        testCapabilities(),
		Preset:      testHardwarePreset(),
		Audio:       testAudioTracks(),
		MapChapters: true,
	}

	args, err := BuildArgs(spec)
	if err != nil {
		t.Fatalf("BuildArgs: %v", err)
	}

	want := []string{
		"-nostdin", "-y",
		"-hwaccel", "cuda", "-hwaccel_output_format", "cuda",
		"-i", "/staging/picture.mkv",
		"-map", "0:v:0",
		"-c:v", "hevc_nvenc", "-preset", "p5", "-cq", "22", "-b:v", "0",
		"-map", "0:a:0", "-c:a:0", "aac", "-ac:a:0", "2", "-b:a:0", "192k",
		"-metadata:s:a:0", "language=eng", "-metadata:s:a:0", "title=Stereo",
		"-disposition:a:0", "0",
		"-map", "0:a:0", "-c:a:1", "ac3", "-ac:a:1", "6", "-b:a:1", "640k",
		"-metadata:s:a:1", "language=eng", "-metadata:s:a:1", "title=5.1",
		"-disposition:a:1", "default",
		"-map", "0:s?", "-c:s", "copy",
		"-map_chapters", "0",
		"-progress", "pipe:1", "-nostats",
		"/staging/out/film.mkv.tmp.mkv",
	}
	if !slices.Equal(args, want) {
		t.Fatalf("BuildArgs =\n%v\nwant\n%v", args, want)
	}
}

// testCapabilities is a Turing-class card, which accepts the modern NVENC
// preset names and decodes 8-bit HEVC.
func testCapabilities() Capabilities {
	return Capabilities{ComputeCapability: 7.5, Device: "test card"}
}

// testHardwarePreset is a declarative format at the 1080p cap.
func testHardwarePreset() Preset {
	return Preset{
		ID:        "hevc-1080p",
		Name:      "test",
		Codec:     "hevc",
		Encoder:   EncoderHardware,
		MaxHeight: 1080,
		Quality:   Quality{CRF: 22, CQ: 22},
		Speed:     "auto",
	}
}

func TestBuildArgsScalesOnlyWhenTheSourceIsTaller(t *testing.T) {
	preset := testHardwarePreset()

	tall := EncodeSpec{
		In: "/in.mkv", Out: "/out.mkv", Caps: testCapabilities(),
		Source:      Source{Codec: "hevc", PixFmt: "yuv420p", Height: 2160},
		Preset:      preset,
		Audio:       []AudioTrack{{Source: 0, Codec: "aac", Channels: 2, Bitrate: "192k", Language: "eng", Default: true}},
		MapChapters: true,
	}
	args, err := BuildArgs(tall)
	if err != nil {
		t.Fatalf("BuildArgs: %v", err)
	}
	if !slices.Contains(args, "scale_cuda=-2:1080:interp_algo=bicubic") {
		t.Errorf("the GPU scaler is missing for a taller source: %v", args)
	}

	short := tall
	short.Source.Height = 720
	args, err = BuildArgs(short)
	if err != nil {
		t.Fatalf("BuildArgs: %v", err)
	}
	if slices.Contains(args, "-vf") {
		t.Errorf("a shorter source was scaled: %v", args)
	}
}

func TestBuildArgsKeepsThePictureWhenTheFormatCopies(t *testing.T) {
	spec := EncodeSpec{
		In: "/in.mkv", Out: "/out.mkv",
		Source:      Source{Codec: "hevc", PixFmt: "yuv420p", Height: 2160},
		Preset:      Preset{ID: "copy", Codec: "copy"},
		Audio:       []AudioTrack{{Source: 0, Codec: "aac", Channels: 2, Bitrate: "192k", Language: "eng", Default: true}},
		MapChapters: true,
	}

	args, err := BuildArgs(spec)
	if err != nil {
		t.Fatalf("BuildArgs: %v", err)
	}
	if slices.Contains(args, "-vf") {
		t.Errorf("the copy format was filtered: %v", args)
	}
}

func TestBuildArgsTrimsBeforeTheInput(t *testing.T) {
	trim := domain.Trim{Start: 10 * time.Minute, Duration: 5 * time.Minute}
	spec := EncodeSpec{
		In: "/in.mkv", Out: "/out.mkv",
		Trim:        &trim,
		Source:      Source{Codec: "mpeg2video", PixFmt: "yuv420p", Height: 1080},
		Caps:        testCapabilities(),
		Preset:      testHardwarePreset(),
		Audio:       []AudioTrack{{Source: 0, Codec: "aac", Channels: 2, Bitrate: "192k", Language: "eng", Default: true}},
		MapChapters: false,
	}

	args, err := BuildArgs(spec)
	if err != nil {
		t.Fatalf("BuildArgs: %v", err)
	}
	// The hardware arguments sit between the trim and the input: the trim
	// seeks, the hardware arguments choose the decoder, and -i opens the
	// file.
	at := slices.Index(args, "-i")
	if got := args[at-4 : at+1]; !slices.Equal(got, []string{"-hwaccel", "cuda", "-hwaccel_output_format", "cuda", "-i"}) {
		t.Errorf("the hardware arguments are not directly before -i: %v", got)
	}
	if got := args[at-8 : at-4]; !slices.Equal(got, []string{"-ss", "600.000", "-t", "300.000"}) {
		t.Errorf("the trim before the hardware arguments is %v", got)
	}
	chapterAt := slices.Index(args, "-map_chapters")
	if chapterAt < 0 || args[chapterAt+1] != "-1" {
		t.Errorf("a split row must not map the source chapters: %v", args)
	}
}

func TestBuildArgsPrefersTheOperatorArguments(t *testing.T) {
	spec := EncodeSpec{
		In:          "/in.mkv",
		Out:         "/out.mkv",
		CustomArgs:  []string{"-map", "0:v:0", "-c:v", "copy", "-an"},
		Audio:       testAudioTracks(),
		MapChapters: true,
	}

	args, err := BuildArgs(spec)
	if err != nil {
		t.Fatalf("BuildArgs: %v", err)
	}

	end := slices.Index(args, "-map_chapters")
	if end < 0 {
		t.Fatalf("the chapter mapping is missing: %v", args)
	}
	want := []string{
		"-nostdin", "-y", "-i", "/in.mkv",
		"-map", "0:v:0", "-c:v", "copy", "-an",
	}
	if got := args[:end]; !slices.Equal(got, want) {
		t.Errorf("custom args produced\n%v\nwant\n%v", got, want)
	}
	if slices.Contains(args, "0:s?") {
		t.Errorf("the generated subtitle rule survived custom args: %v", args)
	}
}

func TestBuildArgsOmitsAnEmptyAudioTitle(t *testing.T) {
	spec := EncodeSpec{
		In: "/in.mkv", Out: "/out.mkv",
		Source:      Source{Codec: "hevc", PixFmt: "yuv420p", Height: 1080},
		Caps:        testCapabilities(),
		Preset:      testHardwarePreset(),
		Audio:       []AudioTrack{{Source: 1, Codec: "aac", Channels: 2, Bitrate: "192k", Language: "ger", Default: true}},
		MapChapters: true,
	}

	args, err := BuildArgs(spec)
	if err != nil {
		t.Fatalf("BuildArgs: %v", err)
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "title=") {
			t.Errorf("an empty track title was written: %v", args)
		}
	}
	if !slices.Contains(args, "0:a:1") {
		t.Errorf("the source track position was lost: %v", args)
	}
}

func TestValidateSpec(t *testing.T) {
	preset := testHardwarePreset()
	audio := []AudioTrack{{Source: 0, Codec: "aac", Channels: 2, Bitrate: "192k", Language: "eng", Default: true}}
	valid := EncodeSpec{In: "/in.mkv", Out: "/out.mkv", Preset: preset, Caps: testCapabilities(), Audio: audio}

	cases := []struct {
		name    string
		spec    EncodeSpec
		wantErr string
	}{
		{"valid", valid, ""},
		{"no input", EncodeSpec{Out: "/out.mkv", Preset: preset, Audio: audio}, "input path is empty"},
		{"no output", EncodeSpec{In: "/in.mkv", Preset: preset, Audio: audio}, "output path is empty"},
		{"no format", EncodeSpec{In: "/in.mkv", Out: "/out.mkv", Audio: audio}, "neither a codec nor arguments"},
		{"two defaults", EncodeSpec{In: "/in.mkv", Out: "/out.mkv", Preset: preset,
			Audio: []AudioTrack{audio[0], audio[0]}}, "exactly one"},
		{"no default", EncodeSpec{In: "/in.mkv", Out: "/out.mkv", Preset: preset,
			Audio: []AudioTrack{{Source: 0, Codec: "aac", Channels: 2, Bitrate: "192k", Language: "eng"}}},
			"exactly one"},
		{"own input", EncodeSpec{In: "/in.mkv", Out: "/out.mkv", Preset: preset,
			CustomArgs: []string{"-i", "/other.mkv"}, Audio: audio}, "must not contain -i"},
		{"no language", EncodeSpec{In: "/in.mkv", Out: "/out.mkv", Preset: preset,
			Audio: []AudioTrack{{Source: 0, Codec: "aac", Channels: 2, Bitrate: "192k", Default: true}}},
			"no language"},
		{"bad trim", EncodeSpec{In: "/in.mkv", Out: "/out.mkv", Preset: preset, Audio: audio,
			Trim: &domain.Trim{Start: -time.Second, Duration: time.Minute}}, "starts at"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := ValidateSpec(c.spec)
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateSpec: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("ValidateSpec = %v, want an error containing %q", err, c.wantErr)
			}
		})
	}
}

func TestEncodeReportsProgressAndProbesTheOutput(t *testing.T) {
	runner := &scriptedRunner{stdout: []string{
		"frame=1",
		"out_time_us=2500000",
		"progress=continue",
	}}
	prober := &fixedProber{media: domain.Media{Duration: 5 * time.Second}}
	encoder := testEncoder(t, runner, prober)

	var progress []domain.Progress
	var log strings.Builder
	spec := EncodeSpec{
		In: "/in.mkv", Out: "/out.mkv", Expected: 5 * time.Second,
		Preset: testHardwarePreset(),
		Caps:   testCapabilities(),
		Audio:  testAudioTracks(), MapChapters: true,
		Log:      &log,
		Progress: func(report domain.Progress) { progress = append(progress, report) },
	}

	result, err := encoder.Encode(context.Background(), spec)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if result.Path != TemporaryPath(spec.Out) {
		t.Errorf("result path = %q, want the temporary name", result.Path)
	}
	if result.Media.Duration != 5*time.Second {
		t.Errorf("media = %+v", result.Media)
	}
	if prober.path != TemporaryPath(spec.Out) {
		t.Errorf("ffprobe ran on %q, want the temporary name", prober.path)
	}
	if got := runner.gotCmd.Args[len(runner.gotCmd.Args)-1]; got != TemporaryPath(spec.Out) {
		t.Errorf("ffmpeg wrote to %q, want the temporary name", got)
	}

	if len(progress) != 1 {
		t.Fatalf("got %d progress reports, want 1", len(progress))
	}
	if progress[0].Done != 2500*time.Millisecond || progress[0].Total != 5*time.Second {
		t.Errorf("progress = %+v", progress[0])
	}
	if progress[0].Stage != domain.StageEncode {
		t.Errorf("progress stage = %q", progress[0].Stage)
	}

	if !strings.Contains(log.String(), "ffmpeg -nostdin") {
		t.Errorf("the log does not carry the command line: %q", log.String())
	}
	if strings.Contains(log.String(), "out_time_us") {
		t.Errorf("the raw progress was written to the log: %q", log.String())
	}
}

func TestEncodeReadsTheClockWhenMicrosecondsAreMissing(t *testing.T) {
	runner := &scriptedRunner{stdout: []string{"out_time=00:01:02.500000"}}
	encoder := testEncoder(t, runner, &fixedProber{})

	var progress []domain.Progress
	spec := EncodeSpec{
		In: "/in.mkv", Out: "/out.mkv", Expected: time.Minute,
		Preset: testHardwarePreset(), Caps: testCapabilities(),
		Audio: testAudioTracks(), MapChapters: true,
		Progress: func(report domain.Progress) { progress = append(progress, report) },
	}
	if _, err := encoder.Encode(context.Background(), spec); err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(progress) != 1 || progress[0].Done != time.Minute+2500*time.Millisecond {
		t.Fatalf("progress = %+v", progress)
	}
}

func TestEncodeReportsTheFFmpegError(t *testing.T) {
	runner := &scriptedRunner{exit: 1, stderr: []string{
		"[libx265 @ 0x1] Unable to open encoder",
		"Conversion failed!",
	}}
	encoder := testEncoder(t, runner, &fixedProber{})
	spec := EncodeSpec{
		In: "/in.mkv", Out: "/out.mkv", Expected: time.Minute,
		Preset: testHardwarePreset(), Caps: testCapabilities(),
		Audio: testAudioTracks(), MapChapters: true,
	}

	_, err := encoder.Encode(context.Background(), spec)
	if err == nil {
		t.Fatal("Encode accepted a failing ffmpeg")
	}
	if !strings.Contains(err.Error(), "Conversion failed!") {
		t.Fatalf("error does not include ffmpeg's last words: %v", err)
	}
}

func TestEncodeReportsAFailingProbe(t *testing.T) {
	encoder := testEncoder(t, &scriptedRunner{}, &fixedProber{err: errors.New("no video stream")})
	spec := EncodeSpec{
		In: "/in.mkv", Out: "/out.mkv", Expected: time.Minute,
		Preset: testHardwarePreset(), Caps: testCapabilities(),
		Audio: testAudioTracks(), MapChapters: true,
	}

	_, err := encoder.Encode(context.Background(), spec)
	if err == nil || !strings.Contains(err.Error(), "no video stream") {
		t.Fatalf("Encode error = %v, want the probe error", err)
	}
}

func TestEncodeRequiresAProber(t *testing.T) {
	encoder := testEncoder(t, &scriptedRunner{}, nil)
	spec := EncodeSpec{
		In: "/in.mkv", Out: "/out.mkv", Expected: time.Minute,
		Preset: testHardwarePreset(), Caps: testCapabilities(),
		Audio: testAudioTracks(), MapChapters: true,
	}

	if _, err := encoder.Encode(context.Background(), spec); err == nil {
		t.Fatal("Encode returned a result without probing it")
	}
}

// TestEncodeWithTheSystemFFmpeg runs one real encode. It proves that the
// generated arguments are accepted by the ffmpeg on this machine and that the
// output is what the argument list claims. It is skipped when ffmpeg or
// ffprobe is not installed.
func TestEncodeWithTheSystemFFmpeg(t *testing.T) {
	ffmpegPath := tool.Resolve("ffmpeg", "/usr/bin/ffmpeg")
	if err := tool.Ready("ffmpeg", ffmpegPath); err != nil {
		t.Skipf("ffmpeg is not available: %v", err)
	}
	ffprobePath := tool.Resolve("ffprobe", "/usr/bin/ffprobe")
	if err := tool.Ready("ffprobe", ffprobePath); err != nil {
		t.Skipf("ffprobe is not available: %v", err)
	}

	dir := t.TempDir()
	input := filepath.Join(dir, "input.mkv")
	make := exec.Command(ffmpegPath,
		"-hide_banner", "-nostdin", "-v", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=10:duration=1",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1",
		"-c:v", "mpeg4", "-c:a", "aac", "-shortest",
		input,
	)
	if output, err := make.CombinedOutput(); err != nil {
		t.Fatalf("build the test input: %v: %s", err, output)
	}

	preset, ok := PresetByID("avc-sw-source")
	if !ok {
		t.Fatalf("missing preset %q", "avc-sw-source")
	}

	encoder := NewEncoder(nil, NewProber(nil, Options{Binary: ffprobePath}), Options{Binary: ffmpegPath})
	out := filepath.Join(dir, "output.mkv")
	spec := EncodeSpec{
		In:       input,
		Out:      out,
		Source:   Source{Codec: "mpeg4", PixFmt: "yuv420p", Height: 240},
		Expected: time.Second,
		Preset:   preset,
		Audio: []AudioTrack{
			{Source: 0, Codec: "aac", Channels: 1, Bitrate: "128k", Language: "eng", Title: "Mono", Default: true},
		},
		MapChapters: false,
	}

	result, err := encoder.Encode(context.Background(), spec)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if _, err := os.Stat(result.Path); err != nil {
		t.Fatalf("the encoded file does not exist: %v", err)
	}
	if got := result.Media.Duration; got < 900*time.Millisecond || got > 1100*time.Millisecond {
		t.Errorf("duration = %s, want about 1s", got)
	}

	video := result.Media.TracksOf(domain.TrackVideo)
	if len(video) != 1 || video[0].Height != 240 {
		t.Errorf("video tracks = %+v", video)
	}
	audio := result.Media.TracksOf(domain.TrackAudio)
	if len(audio) != 1 || audio[0].Codec != "aac" || audio[0].Language != "eng" || audio[0].Channels != 1 {
		t.Errorf("audio tracks = %+v", audio)
	}
}
