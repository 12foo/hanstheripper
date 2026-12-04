package ffmpeg

import (
	"strings"
	"testing"
)

// A GTX 960 is Maxwell: it decodes 8-bit H.264, HEVC, MPEG-2 and VC-1, but not
// 10-bit HEVC, and its NVENC knows only the legacy preset names.
func maxwell() Capabilities { return Capabilities{ComputeCapability: 5.2, Device: "GTX 960"} }

// A Turing card accepts the modern preset names and decodes 10-bit HEVC.
func turing() Capabilities { return Capabilities{ComputeCapability: 7.5, Device: "RTX card"} }

func hwPreset() Preset {
	return Preset{
		ID: "hevc-1080p", Codec: "hevc", Encoder: EncoderHardware,
		MaxHeight: 1080, Quality: Quality{CRF: 22, CQ: 22}, Speed: "auto",
	}
}

func swPreset() Preset {
	return Preset{
		ID: "hevc-sw-1080p", Codec: "hevc", Encoder: EncoderSoftware,
		MaxHeight: 1080, Quality: Quality{CRF: 22, CQ: 22}, Speed: "medium",
	}
}

func TestResolveProgressiveSourceOnTheGPU(t *testing.T) {
	plan, err := Resolve(hwPreset(), Source{Codec: "h264", PixFmt: "yuv420p", Height: 1080}, maxwell())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	want := []string{"-hwaccel", "cuda", "-hwaccel_output_format", "cuda"}
	if strings.Join(plan.InputArgs, " ") != strings.Join(want, " ") {
		t.Errorf("input args = %v, want %v", plan.InputArgs, want)
	}
	// A source at the cap needs no filter at all, so the decoded frames go
	// from NVDEC to NVENC without leaving the card.
	if plan.FilterChain != "" {
		t.Errorf("filter chain = %q, want none", plan.FilterChain)
	}
	if !plan.Hardware {
		t.Error("the plan is not marked as hardware encoded")
	}
	if plan.Height != 1080 {
		t.Errorf("height = %d, want 1080", plan.Height)
	}
	// The card is Maxwell, so the legacy preset name is used.
	if !contains(plan.VideoArgs, "medium") {
		t.Errorf("video args = %v, want the legacy preset name", plan.VideoArgs)
	}
}

func TestResolveUsesTheModernPresetNameOnNewerCards(t *testing.T) {
	plan, err := Resolve(hwPreset(), Source{Codec: "h264", PixFmt: "yuv420p", Height: 1080}, turing())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !contains(plan.VideoArgs, "p5") {
		t.Errorf("video args = %v, want p5", plan.VideoArgs)
	}
}

func TestResolveScalesInCudaMemory(t *testing.T) {
	plan, err := Resolve(hwPreset(), Source{Codec: "hevc", PixFmt: "yuv420p", Height: 2160}, turing())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !strings.Contains(plan.FilterChain, "scale_cuda=-2:1080") {
		t.Errorf("filter chain = %q, want the CUDA scaler", plan.FilterChain)
	}
	// The scaler must not need a download, which would put the work back on
	// the CPU.
	if strings.Contains(plan.FilterChain, "hwdownload") {
		t.Errorf("filter chain downloads for a software scale: %q", plan.FilterChain)
	}
	if plan.Height != 1080 {
		t.Errorf("height = %d, want 1080", plan.Height)
	}
}

func TestResolveKeepsInterlacedSourcesOnTheCPU(t *testing.T) {
	plan, err := Resolve(hwPreset(), Source{Codec: "mpeg2video", PixFmt: "yuv420p", Height: 576, FieldOrder: "tt"}, maxwell())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(plan.InputArgs) != 0 {
		t.Errorf("an interlaced source was decoded in hardware: %v", plan.InputArgs)
	}
	if !strings.Contains(plan.FilterChain, "bwdif") {
		t.Errorf("filter chain = %q, want bwdif", plan.FilterChain)
	}
	// send_frame keeps the frame count, which keeps the file size.
	if !strings.Contains(plan.FilterChain, "mode=send_frame") {
		t.Errorf("filter chain = %q, want send_frame", plan.FilterChain)
	}
	if strings.Contains(plan.FilterChain, "scale") {
		t.Errorf("a 576-line source at a 1080 cap was scaled: %q", plan.FilterChain)
	}
	if !plan.Deinterlaced {
		t.Error("the plan does not record the deinterlace")
	}
	if !plan.Hardware {
		t.Error("an interlaced source must still be encoded with NVENC")
	}
}

func TestResolveFallsBackToTheCPUForTenBitOnMaxwell(t *testing.T) {
	plan, err := Resolve(hwPreset(), Source{Codec: "hevc", PixFmt: "yuv420p10le", Height: 2160}, maxwell())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(plan.InputArgs) != 0 {
		t.Errorf("a 10-bit HEVC source was decoded in hardware on Maxwell: %v", plan.InputArgs)
	}
	// The decode moved to the CPU; the picture is still produced by NVENC.
	if !contains(plan.VideoArgs, "hevc_nvenc") {
		t.Errorf("video args = %v, want hevc_nvenc", plan.VideoArgs)
	}
	if !strings.Contains(plan.FilterChain, "format=yuv420p") {
		t.Errorf("filter chain = %q, want a conversion to 8-bit", plan.FilterChain)
	}
	if !strings.Contains(plan.FilterChain, "scale=-2:1080") {
		t.Errorf("filter chain = %q, want a software scale", plan.FilterChain)
	}
	if !strings.Contains(plan.Explain, "not supported by this card") {
		t.Errorf("explanation = %q, want the reason", plan.Explain)
	}
}

func TestResolveDecodesTenBitOnTuring(t *testing.T) {
	plan, err := Resolve(hwPreset(), Source{Codec: "hevc", PixFmt: "yuv420p10le", Height: 2160}, turing())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(plan.InputArgs) == 0 {
		t.Error("a 10-bit HEVC source was not decoded in hardware on Turing")
	}
	if strings.Contains(plan.FilterChain, "format=yuv420p") {
		t.Errorf("a Turing card can keep 10-bit: %q", plan.FilterChain)
	}
}

func TestResolveRefusesHardwareWithoutAGPU(t *testing.T) {
	if _, err := Resolve(hwPreset(), Source{Codec: "h264", PixFmt: "yuv420p", Height: 1080}, Capabilities{}); err == nil {
		t.Fatal("Resolve accepted a hardware preset without an NVIDA device")
	}
}

func TestResolveSoftwareStaysOnTheCPU(t *testing.T) {
	plan, err := Resolve(swPreset(), Source{Codec: "h264", PixFmt: "yuv420p", Height: 1080}, turing())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(plan.InputArgs) != 0 {
		t.Errorf("a software preset used hardware decode: %v", plan.InputArgs)
	}
	if plan.Hardware {
		t.Error("a software preset was marked as hardware encoded")
	}
	if !contains(plan.VideoArgs, "libx265") {
		t.Errorf("video args = %v, want libx265", plan.VideoArgs)
	}
	if !contains(plan.VideoArgs, "22") {
		t.Errorf("video args = %v, want the configured crf", plan.VideoArgs)
	}
}

func TestResolveSoftwareDeinterlacesInSoftware(t *testing.T) {
	plan, err := Resolve(swPreset(), Source{Codec: "mpeg2video", PixFmt: "yuv420p", Height: 576, FieldOrder: "bb"}, maxwell())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !strings.HasPrefix(plan.FilterChain, "bwdif") {
		t.Errorf("filter chain = %q, want bwdif first", plan.FilterChain)
	}
	if !contains(plan.VideoArgs, "libx265") {
		t.Errorf("video args = %v", plan.VideoArgs)
	}
}

func TestResolveDeinterlacesBeforeScaling(t *testing.T) {
	plan, err := Resolve(swPreset(), Source{Codec: "mpeg2video", PixFmt: "yuv420p", Height: 1080, FieldOrder: "tt"}, maxwell())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.FilterChain != "bwdif=mode=send_frame:deint=all" {
		t.Errorf("a source at the cap was filtered: %q", plan.FilterChain)
	}

	tall := Preset{ID: "cap", Codec: "hevc", Encoder: EncoderSoftware, MaxHeight: 720, Quality: Quality{CRF: 22}, Speed: "medium"}
	plan, err = Resolve(tall, Source{Codec: "mpeg2video", PixFmt: "yuv420p", Height: 1080, FieldOrder: "tt"}, maxwell())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if stringIndex(plan.FilterChain, "bwdif") > stringIndex(plan.FilterChain, "scale") {
		t.Errorf("the scale runs before the deinterlace: %q", plan.FilterChain)
	}
}

func TestResolveCopyPreset(t *testing.T) {
	plan, err := Resolve(Preset{ID: "copy", Codec: "copy"}, Source{Height: 1080}, maxwell())
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !contains(plan.VideoArgs, "copy") {
		t.Errorf("video args = %v", plan.VideoArgs)
	}
}

func TestResolveOperatorPreset(t *testing.T) {
	preset := Preset{
		ID: "mine", MaxHeight: 1080,
		Args:        []string{"-c:v", "libx265", "-crf", "20"},
		ScalingArgs: []string{"-vf", "scale=-2:1080"},
	}

	plan, err := Resolve(preset, Source{Height: 2160}, Capabilities{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !contains(plan.VideoArgs, "libx265") {
		t.Errorf("video args = %v", plan.VideoArgs)
	}
	if plan.FilterChain != "scale=-2:1080" {
		t.Errorf("filter chain = %q", plan.FilterChain)
	}

	// A source at the cap is not scaled, exactly as before.
	plan, err = Resolve(preset, Source{Height: 1080}, Capabilities{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if plan.FilterChain != "" {
		t.Errorf("a source at the cap was scaled: %q", plan.FilterChain)
	}
}

func TestResolveRejectsAnIncompletePreset(t *testing.T) {
	cases := []struct {
		name   string
		preset Preset
	}{
		{"no codec", Preset{ID: "x", Encoder: EncoderSoftware}},
		{"no encoder", Preset{ID: "x", Codec: "hevc"}},
		{"unknown codec", Preset{ID: "x", Codec: "vp9", Encoder: EncoderSoftware}},
		{"unknown encoder", Preset{ID: "x", Codec: "hevc", Encoder: "vaapi"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := Resolve(c.preset, Source{}, maxwell()); err == nil {
				t.Fatal("Resolve accepted an incomplete preset")
			}
		})
	}
}

func TestBitDepth(t *testing.T) {
	cases := []struct {
		pixFmt string
		tenBit bool
		known  bool
	}{
		{"yuv420p", false, true},
		{"nv12", false, true},
		{"yuv420p10le", true, true},
		{"p010le", true, true},
		{"", false, false},
		{"unknown", false, false},
		{"vaapi_vld", false, false},
	}
	for _, c := range cases {
		tenBit, known := bitDepth(c.pixFmt)
		if tenBit != c.tenBit || known != c.known {
			t.Errorf("bitDepth(%q) = %v, %v; want %v, %v", c.pixFmt, tenBit, known, c.tenBit, c.known)
		}
	}
}

func TestSourceInterlaced(t *testing.T) {
	cases := map[string]bool{
		"progressive": false,
		"":            false,
		"unknown":     false,
		"tt":          true,
		"bb":          true,
		"tff":         true,
		"bff":         true,
	}
	for order, want := range cases {
		if got := (Source{FieldOrder: order}).Interlaced(); got != want {
			t.Errorf("Interlaced(%q) = %v, want %v", order, got, want)
		}
	}
}

func TestParseCapabilities(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   float64
	}{
		{"maxwell", "NVIDIA GeForce GTX 960, 5.2\n", 5.2},
		{"turing", "NVIDIA GeForce RTX 2070, 7.5\n", 7.5},
		{"several devices", "NVIDIA GeForce GTX 960, 5.2\nNVIDIA GeForce GTX 1050, 6.1\n", 5.2},
		{"no device", "", 0},
		{"unexpected output", "[N/A]\n", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := parseCapabilities(c.output).ComputeCapability; got != c.want {
				t.Fatalf("compute capability = %v, want %v", got, c.want)
			}
		})
	}
}

func TestCapabilitiesSelectThePresetName(t *testing.T) {
	cases := []struct {
		caps  Capabilities
		speed string
		want  string
	}{
		{maxwell(), "auto", "medium"},
		{turing(), "auto", "p5"},
		{maxwell(), "", "medium"},
		{turing(), "", "p5"},
		// A speed the operator wrote out is passed through unchanged.
		{maxwell(), "slow", "slow"},
		{turing(), "p7", "p7"},
	}
	for _, c := range cases {
		if got := c.caps.nvencPreset(c.speed); got != c.want {
			t.Errorf("nvencPreset(%q) on %.1f = %q, want %q", c.speed, c.caps.ComputeCapability, got, c.want)
		}
	}
}

func TestDecodeSupport(t *testing.T) {
	cases := []struct {
		name  string
		caps  Capabilities
		codec string
		pix   string
		want  bool
	}{
		{"h264 8-bit on Maxwell", maxwell(), "h264", "yuv420p", true},
		{"mpeg2 on Maxwell", maxwell(), "mpeg2video", "yuv420p", true},
		{"vc1 on Maxwell", maxwell(), "vc1", "yuv420p", true},
		{"hevc 8-bit on Maxwell", maxwell(), "hevc", "yuv420p", true},
		{"hevc 10-bit on Maxwell", maxwell(), "hevc", "yuv420p10le", false},
		{"hevc 10-bit on Turing", turing(), "hevc", "yuv420p10le", true},
		{"unknown codec", maxwell(), "vp9", "yuv420p", false},
		{"unknown pixel format", maxwell(), "hevc", "", false},
		{"no GPU", Capabilities{}, "h264", "yuv420p", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.caps.supportsNVDEC(c.codec, c.pix); got != c.want {
				t.Fatalf("supportsNVDEC = %v, want %v", got, c.want)
			}
		})
	}
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func stringIndex(haystack, needle string) int {
	return strings.Index(haystack, needle)
}
