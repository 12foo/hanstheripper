package ffmpeg

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/execx"
)

// scriptedRunner returns prepared line output instead of running a process.
type scriptedRunner struct {
	stdout   []string
	stderr   []string
	exit     int
	err      error
	gotCmd   execx.Cmd
	probeRun bool
}

func (r *scriptedRunner) Run(ctx context.Context, cmd execx.Cmd, sink execx.Sink) (execx.Exit, error) {
	r.gotCmd = cmd
	r.probeRun = true
	for _, line := range r.stdout {
		sink.Stdout([]byte(line))
	}
	for _, line := range r.stderr {
		sink.Stderr([]byte(line))
	}
	return execx.Exit{Code: r.exit}, r.err
}

func testProber(t *testing.T, runner execx.Runner) Prober {
	t.Helper()
	// The configured binary has to exist for tool.Open to accept it. The
	// runner never executes it.
	path := fakeBinary(t, t.TempDir(), "ffprobe", "true")
	return NewProber(runner, Options{Binary: path})
}

func TestProbeParsesTheReport(t *testing.T) {
	runner := &scriptedRunner{stdout: []string{`{
		"format": {"duration": "3600.500000", "size": "1234"},
		"streams": [
			{"codec_type": "video", "codec_name": "h264", "profile": "High",
			 "width": 1920, "height": 1080},
			{"codec_type": "audio", "codec_name": "truehd", "channels": 8,
			 "tags": {"language": "eng", "title": "Surround"}, "disposition": {"default": 1}},
			{"codec_type": "subtitle", "codec_name": "subrip",
			 "tags": {"language": "ger"}, "disposition": {"forced": 1}},
			{"codec_type": "attachment", "codec_name": "ttf"}
		],
		"chapters": [
			{"start_time": "0.000000", "tags": {"title": "Start"}},
			{"start_time": "600.000000", "tags": {"title": "Chapter two"}}
		]
	}`}}

	media, err := testProber(t, runner).Probe(context.Background(), "/tmp/film.mkv")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if !runner.probeRun {
		t.Fatal("Probe did not run ffprobe")
	}
	if got, want := media.Duration, time.Hour+500*time.Millisecond; got != want {
		t.Errorf("duration = %v, want %v", got, want)
	}
	if media.SizeBytes != 1234 {
		t.Errorf("size = %d, want 1234", media.SizeBytes)
	}
	if len(media.Tracks) != 3 {
		t.Fatalf("got %d tracks, want 3 (the attachment is not a media stream)", len(media.Tracks))
	}

	video := media.TracksOf(domain.TrackVideo)
	if len(video) != 1 || video[0].Width != 1920 || video[0].Height != 1080 {
		t.Errorf("video tracks = %+v", video)
	}

	audio := media.TracksOf(domain.TrackAudio)
	if len(audio) != 1 {
		t.Fatalf("got %d audio tracks, want 1", len(audio))
	}
	if audio[0].Language != "eng" || audio[0].Title != "Surround" || audio[0].Channels != 8 {
		t.Errorf("audio track = %+v", audio[0])
	}
	if !audio[0].Lossless || !audio[0].Default || audio[0].Forced {
		t.Errorf("audio flags = %+v", audio[0])
	}

	subtitles := media.TracksOf(domain.TrackSubtitle)
	if len(subtitles) != 1 || !subtitles[0].Forced || subtitles[0].Language != "ger" {
		t.Errorf("subtitle tracks = %+v", subtitles)
	}

	if len(media.Chapters) != 2 || media.Chapters[1].Title != "Chapter two" {
		t.Errorf("chapters = %+v", media.Chapters)
	}
	if media.Chapters[1].Start != 10*time.Minute {
		t.Errorf("chapter start = %v, want 10m", media.Chapters[1].Start)
	}
}

func TestProbeFallsBackToTheLongestStreamDuration(t *testing.T) {
	runner := &scriptedRunner{stdout: []string{`{
		"format": {},
		"streams": [
			{"codec_type": "video", "duration": "120.0"},
			{"codec_type": "audio", "duration": "119.5"}
		]
	}`}}

	media, err := testProber(t, runner).Probe(context.Background(), "/tmp/short.mkv")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if media.Duration != 2*time.Minute {
		t.Errorf("duration = %v, want 2m", media.Duration)
	}
}

func TestProbeReportsAFailingFFprobe(t *testing.T) {
	runner := &scriptedRunner{exit: 1, stderr: []string{"Invalid data found when processing input"}}

	_, err := testProber(t, runner).Probe(context.Background(), "/tmp/broken.mkv")
	if err == nil {
		t.Fatal("Probe accepted a failing ffprobe")
	}
	if !strings.Contains(err.Error(), "Invalid data") {
		t.Fatalf("error does not include ffprobe output: %v", err)
	}
}

func TestProbeReportsABrokenReport(t *testing.T) {
	runner := &scriptedRunner{stdout: []string{"not json"}}

	_, err := testProber(t, runner).Probe(context.Background(), "/tmp/broken.mkv")
	if err == nil {
		t.Fatal("Probe accepted output that is not JSON")
	}
}

func TestProbeReportsTheRunnerError(t *testing.T) {
	runner := &scriptedRunner{err: errors.New("killed")}

	_, err := testProber(t, runner).Probe(context.Background(), "/tmp/broken.mkv")
	if err == nil || !strings.Contains(err.Error(), "killed") {
		t.Fatalf("Probe error = %v, want the runner error", err)
	}
}

func TestProbeRejectsAnEmptyPath(t *testing.T) {
	runner := &scriptedRunner{}
	if _, err := testProber(t, runner).Probe(context.Background(), ""); err == nil {
		t.Fatal("Probe accepted an empty path")
	}
}
