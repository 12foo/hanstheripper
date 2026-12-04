package ffmpeg

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/execx"
	"hanstheripper/internal/tool"
)

// Probe implements Prober. It runs ffprobe once and turns the JSON report into
// the media description the pipeline stores. The report is stored after a rip
// and again after an encode, so it describes what actually exists rather than
// what a driver intended.
//
// The runner is used rather than a plain exec.Command so that a stuck ffprobe
// is killed with its process group when the context ends, like every other
// external process in the pipeline.
func (p *prober) Probe(ctx context.Context, path string) (domain.Media, error) {
	if path == "" {
		return domain.Media{}, fmt.Errorf("ffprobe: no input path")
	}
	bin, err := tool.Open("ffprobe", p.opts.Binary)
	if err != nil {
		return domain.Media{}, fmt.Errorf("ffprobe: %s: %w", path, err)
	}

	var stdout, stderr strings.Builder
	exit, err := p.runner.Run(ctx, execx.Cmd{
		Path: bin.Path,
		Args: []string{
			"-v", "error",
			"-print_format", "json",
			"-show_format",
			"-show_streams",
			"-show_chapters",
			path,
		},
		Env: []string{"LC_ALL=C"},
	}, execx.SinkFunc{
		OnStdout: func(line []byte) {
			stdout.Write(line)
			stdout.WriteByte('\n')
		},
		OnStderr: func(line []byte) {
			stderr.Write(line)
			stderr.WriteByte('\n')
		},
	})
	if err != nil {
		return domain.Media{}, fmt.Errorf("ffprobe: %s: %w", path, err)
	}
	if exit.Code != 0 {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			return domain.Media{}, fmt.Errorf("ffprobe: %s: exited with status %d", path, exit.Code)
		}
		return domain.Media{}, fmt.Errorf("ffprobe: %s: exited with status %d: %s", path, exit.Code, detail)
	}

	media, err := parseProbeOutput([]byte(stdout.String()))
	if err != nil {
		return domain.Media{}, fmt.Errorf("ffprobe: %s: %w", path, err)
	}
	// ffprobe does not report a size for every container. The file itself
	// does, and the staging disk has already written it by the time a rip is
	// verified.
	if media.SizeBytes == 0 {
		if info, statErr := os.Stat(path); statErr == nil {
			media.SizeBytes = info.Size()
		}
	}
	return media, nil
}

// probeOutput is the part of ffprobe's JSON report the pipeline reads.
type probeOutput struct {
	Format struct {
		Duration string `json:"duration"`
		Size     string `json:"size"`
	} `json:"format"`
	Streams []struct {
		CodecType   string            `json:"codec_type"`
		CodecName   string            `json:"codec_name"`
		Profile     string            `json:"profile"`
		Channels    int               `json:"channels"`
		Width       int               `json:"width"`
		Height      int               `json:"height"`
		FieldOrder  string            `json:"field_order"`
		PixFmt      string            `json:"pix_fmt"`
		Duration    string            `json:"duration"`
		Tags        map[string]string `json:"tags"`
		Disposition struct {
			Default int `json:"default"`
			Forced  int `json:"forced"`
		} `json:"disposition"`
	} `json:"streams"`
	Chapters []struct {
		StartTime string            `json:"start_time"`
		Tags      map[string]string `json:"tags"`
	} `json:"chapters"`
}

func parseProbeOutput(data []byte) (domain.Media, error) {
	var report probeOutput
	if err := json.Unmarshal(data, &report); err != nil {
		return domain.Media{}, fmt.Errorf("decode report: %w", err)
	}

	var media domain.Media
	media.Duration = parseSeconds(report.Format.Duration)
	if size, err := strconv.ParseInt(report.Format.Size, 10, 64); err == nil {
		media.SizeBytes = size
	}

	for _, stream := range report.Streams {
		track := domain.Track{
			Kind:       trackKind(stream.CodecType),
			Codec:      stream.CodecName,
			Language:   stream.Tags["language"],
			Title:      stream.Tags["title"],
			Channels:   stream.Channels,
			Width:      stream.Width,
			Height:     stream.Height,
			FieldOrder: stream.FieldOrder,
			PixFmt:     stream.PixFmt,
			Lossless:   isLossless(stream.CodecName, stream.Profile),
			Forced:     stream.Disposition.Forced != 0,
			Default:    stream.Disposition.Default != 0,
		}
		if track.Kind == "" {
			continue
		}
		// Some containers report the duration per stream and not for the
		// format. The longest stream is the best available answer then.
		if duration := parseSeconds(stream.Duration); duration > media.Duration {
			media.Duration = duration
		}
		media.Tracks = append(media.Tracks, track)
	}

	for _, chapter := range report.Chapters {
		media.Chapters = append(media.Chapters, domain.Chapter{
			Title: chapter.Tags["title"],
			Start: parseSeconds(chapter.StartTime),
		})
	}
	return media, nil
}

func trackKind(codecType string) domain.TrackKind {
	switch codecType {
	case "video":
		return domain.TrackVideo
	case "audio":
		return domain.TrackAudio
	case "subtitle":
		return domain.TrackSubtitle
	default:
		return ""
	}
}

func parseSeconds(value string) time.Duration {
	seconds, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || seconds <= 0 {
		return 0
	}
	return time.Duration(seconds * float64(time.Second))
}

// isLossless names the codecs an ffprobe report can identify as lossless. The
// profile matters for DTS, where the same codec name covers a lossy core and
// a lossless extension.
func isLossless(codec, profile string) bool {
	switch codec {
	case "truehd", "mlp", "flac":
		return true
	case "pcm_s16le", "pcm_s24le", "pcm_s32le", "pcm_bluray", "pcm_dvd":
		return true
	case "dts":
		return strings.Contains(strings.ToUpper(profile), "MA")
	default:
		return false
	}
}
