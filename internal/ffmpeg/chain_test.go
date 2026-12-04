package ffmpeg

import (
	"os/exec"
	"strings"
	"testing"
)

// capped is a software H.265 preset at the given height cap. It exists so that
// the deinterlace-then-scale order is exercised without keeping a lower-quality
// format in the shipped table.
func capped(height int) Preset {
	preset := swPreset()
	preset.ID = "capped"
	preset.MaxHeight = height
	return preset
}

// TestResolveChainsRunOnTheRealFFmpeg builds the plan for each source class
// and runs the generated arguments against a synthetic source with the ffmpeg
// in the repository. It proves that the filter chains this package emits are
// accepted, which unit tests on the argument list alone cannot.
//
// The GPU chains are not covered: this machine has no NVIDIA device, and a
// missing device is exactly what the resolver refuses. They are exercised by
// the format check on the machine that has one.
func TestResolveChainsRunOnTheRealFFmpeg(t *testing.T) {
	bin := "../../ffmpeg702/ffmpeg"
	if err := exec.Command(bin, "-version").Run(); err != nil {
		t.Skipf("the bundled ffmpeg is not runnable: %v", err)
	}

	cases := []struct {
		name   string
		preset Preset
		source Source
	}{
		{"progressive at the cap", swPreset(), Source{Codec: "h264", PixFmt: "yuv420p", Height: 1080}},
		{"interlaced dvd", swPreset(), Source{Codec: "mpeg2video", PixFmt: "yuv420p", Height: 576, FieldOrder: "tt"}},
		{"interlaced and scaled", capped(720), Source{Codec: "mpeg2video", PixFmt: "yuv420p", Height: 1080, FieldOrder: "bb"}},
		{"uhd downscaled", swPreset(), Source{Codec: "hevc", PixFmt: "yuv420p", Height: 2160}},
		{"h264 software", swPreset(), Source{Codec: "h264", PixFmt: "yuv420p", Height: 1080}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			plan, err := Resolve(c.preset, c.source, Capabilities{})
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}

			args := []string{"-hide_banner", "-v", "error", "-y",
				"-f", "lavfi", "-i", "testsrc2=size=320x240:rate=1",
				"-frames:v", "2"}
			args = append(args, plan.VideoArgs...)
			if plan.FilterChain != "" {
				args = append(args, "-vf", plan.FilterChain)
			}
			args = append(args, "-f", "null", "-")

			if output, err := exec.Command(bin, args...).CombinedOutput(); err != nil {
				t.Fatalf("ffmpeg rejected the plan %q: %v: %s",
					plan.Explain, err, strings.TrimSpace(string(output)))
			}
		})
	}
}
