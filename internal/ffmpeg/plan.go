package ffmpeg

import (
	"fmt"
	"strconv"
	"strings"
)

// Source is what the encoder needs to know about the picture it is given. It
// is filled from the ffprobe result of the ripped file. A zero value means
// "not known", and an unknown property is never assumed in favour of the
// hardware: a source this package cannot classify is encoded the way it was
// before hardware support existed.
type Source struct {
	// Codec is the ffprobe codec name of the video stream, for example
	// "h264", "hevc", or "mpeg2video".
	Codec string
	// PixFmt is the ffprobe pixel format, for example "yuv420p" or
	// "yuv420p10le". It decides the bit depth.
	PixFmt string
	// Height is the height of the picture. Zero means it is not known, and
	// nothing is scaled then.
	Height int
	// FieldOrder is the ffprobe field order: "progressive", "tt", "bb", or
	// "tb". An empty value or "unknown" is treated as progressive, because
	// deinterlacing a progressive source would blur it.
	FieldOrder string
}

// Interlaced reports whether the source stores fields rather than frames.
func (s Source) Interlaced() bool {
	switch strings.ToLower(strings.TrimSpace(s.FieldOrder)) {
	case "tt", "bb", "tb", "bt", "tff", "bff":
		return true
	default:
		return false
	}
}

// Plan is the resolved form of a preset for one source on one machine. It is
// what BuildArgs emits, and Explain says in one line which decisions produced
// it, so an encode log answers "which decode ran, and why" without reading the
// argument list.
type Plan struct {
	// InputArgs go before -i. They are what moves decoding onto the GPU.
	InputArgs []string
	// FilterChain is the value of -vf, or empty when no filter runs.
	FilterChain string
	// VideoArgs are the video output flags.
	VideoArgs []string
	// Height is the height the picture should have in the output; zero when
	// it cannot be predicted.
	Height int
	// Deinterlaced says that the chain removed the interlace, which the
	// verification uses to notice a chain that failed to do so.
	Deinterlaced bool
	// Hardware says that NVENC produced the picture.
	Hardware bool
	// Explain is a short human-readable account of the decisions.
	Explain string
}

// isDeclarative reports whether the preset describes an outcome rather than
// carrying the argument list itself. A declarative preset has a codec and an
// encoder family; an operator-written one has Args.
func (p Preset) isDeclarative() bool { return len(p.Args) == 0 && p.Codec != "" }

// Resolve turns a preset plus the properties of one source into the argument
// list for that source. It is a pure function: the same inputs always produce
// the same plan, which is what makes it testable without a GPU.
//
// The rule for a hardware preset is "as much on the GPU as the hardware
// allows": the decode runs in NVDEC when the card covers the codec and the
// stream is progressive 8-bit, and the scaling runs in scale_cuda when the
// source is taller than the cap. Only a source the card cannot decode falls
// back to a CPU decode; the encoding itself is always NVENC, because a preset
// that says hardware must not silently become libx265.
//
// The rule for a software preset is the opposite and deliberate: nothing runs
// on the GPU, so the file does not depend on which graphics card happens to be
// installed.
func Resolve(preset Preset, source Source, caps Capabilities) (Plan, error) {
	if len(preset.Args) > 0 {
		return operatorPlan(preset, source)
	}

	switch preset.Codec {
	case "copy":
		return Plan{
			VideoArgs: []string{"-c:v", "copy"},
			Explain:   "video is copied",
		}, nil
	case "hevc", "h264":
	case "":
		return Plan{}, fmt.Errorf("preset %q names no codec", preset.ID)
	default:
		return Plan{}, fmt.Errorf("preset %q names the unknown codec %q", preset.ID, preset.Codec)
	}

	switch preset.Encoder {
	case EncoderSoftware:
		return softwarePlan(preset, source)
	case EncoderHardware:
		return hardwarePlan(preset, source, caps)
	case "":
		return Plan{}, fmt.Errorf("preset %q names no encoder", preset.ID)
	default:
		return Plan{}, fmt.Errorf("preset %q names the unknown encoder %q", preset.ID, preset.Encoder)
	}
}

// scaleHeight is the height the chain has to scale to, or zero when the
// picture is kept. It is ScaleHeight with the target resolution folded in.
func (p Preset) scaleHeight(sourceHeight int) int {
	return ScaleHeight(sourceHeight, p.MaxHeight)
}

// outputHeight is the height the picture has in the output, as far as it can
// be predicted from the source.
func outputHeight(preset Preset, source Source) int {
	if source.Height <= 0 {
		return 0
	}
	if scaled := preset.scaleHeight(source.Height); scaled > 0 {
		return scaled
	}
	return source.Height
}

func (p Preset) softwareEncoder() string {
	if p.Codec == "h264" {
		return "libx264"
	}
	return "libx265"
}

func (p Preset) hardwareEncoder() string {
	if p.Codec == "h264" {
		return "h264_nvenc"
	}
	return "hevc_nvenc"
}

// softwarePlan encodes on the CPU. The filters are the software ones, and the
// deinterlace comes before the scale, because scaling an interlaced picture
// blends two fields that were captured at different moments.
func softwarePlan(preset Preset, source Source) (Plan, error) {
	plan := Plan{Height: outputHeight(preset, source)}

	var filters []string
	if source.Interlaced() {
		filters = append(filters, deinterlaceFilter)
		plan.Deinterlaced = true
	}
	if scaled := preset.scaleHeight(source.Height); scaled > 0 {
		filters = append(filters, "scale=-2:"+strconv.Itoa(scaled))
	}
	plan.FilterChain = strings.Join(filters, ",")

	plan.VideoArgs = []string{
		"-c:v", preset.softwareEncoder(),
		"-crf", strconv.Itoa(preset.Quality.CRF),
		"-preset", preset.Speed,
	}
	plan.Explain = fmt.Sprintf(
		"%s on the CPU, crf %d, preset %s%s",
		preset.softwareEncoder(), preset.Quality.CRF, preset.Speed, describeFilters(filters))
	return plan, nil
}

// hardwarePlan encodes with NVENC and moves as much of the rest onto the GPU
// as this machine allows.
func hardwarePlan(preset Preset, source Source, caps Capabilities) (Plan, error) {
	if !caps.NVENC() {
		return Plan{}, fmt.Errorf(
			"preset %q encodes with NVENC, but this machine reports no NVIDIA device",
			preset.ID)
	}

	plan := Plan{Height: outputHeight(preset, source), Hardware: true}
	scaled := preset.scaleHeight(source.Height)

	var filters []string
	var reasons []string

	// The decode stays on the CPU for an interlaced source on purpose. The
	// interlaced discs are DVDs, whose MPEG-2 decode costs a fraction of a
	// core, and a deinterlacer in system memory keeps one well-understood
	// filter chain instead of two. NVENC accepts system-memory frames, so
	// nothing has to be uploaded.
	gpuDecode := caps.supportsNVDEC(source.Codec, source.PixFmt) && !source.Interlaced()

	switch {
	case gpuDecode:
		plan.InputArgs = []string{"-hwaccel", "cuda", "-hwaccel_output_format", "cuda"}
		reasons = append(reasons, source.Codec+" decoded on the GPU")
		if scaled > 0 {
			// The frames are in CUDA memory, so the scaler has to be the
			// CUDA one. A software scale would need a download and an upload
			// and would leave the expensive half on the CPU.
			filters = append(filters, "scale_cuda=-2:"+strconv.Itoa(scaled)+":interp_algo=bicubic")
		}
	case source.Interlaced():
		reasons = append(reasons, source.Codec+" decoded on the CPU (interlaced)")
		filters = append(filters, deinterlaceFilter)
		plan.Deinterlaced = true
		if scaled > 0 {
			filters = append(filters, "scale=-2:"+strconv.Itoa(scaled))
		}
		if tenBit, known := bitDepth(source.PixFmt); known {
			if tenBit && !caps.supportsTenBitEncode() {
				reasons = append(reasons, "10-bit converted to 8-bit")
				filters = append(filters, "format=yuv420p")
			}
		}
	case !caps.supportsNVDEC(source.Codec, source.PixFmt):
		// The card cannot decode this stream. Only the decode moves back to
		// the CPU; the picture is still produced by NVENC.
		reasons = append(reasons, source.Codec+" decoded on the CPU (not supported by this card)")
		if scaled > 0 {
			filters = append(filters, "scale=-2:"+strconv.Itoa(scaled))
		}
		if tenBit, known := bitDepth(source.PixFmt); known {
			if tenBit && !caps.supportsTenBitEncode() {
				reasons = append(reasons, "10-bit converted to 8-bit")
				filters = append(filters, "format=yuv420p")
			}
		}
	}

	plan.FilterChain = strings.Join(filters, ",")
	plan.VideoArgs = []string{
		"-c:v", preset.hardwareEncoder(),
		"-preset", caps.nvencPreset(preset.Speed),
		"-cq", strconv.Itoa(preset.Quality.CQ),
		"-b:v", "0",
	}
	plan.Explain = fmt.Sprintf("%s, cq %d, preset %s; %s%s",
		preset.hardwareEncoder(), preset.Quality.CQ, caps.nvencPreset(preset.Speed),
		strings.Join(reasons, ", "), describeFilters(filters))
	return plan, nil
}

// deinterlaceFilter keeps one frame per frame, so the frame count and the file
// size stay what they were. deint=all is deliberate: a stream that flags its
// fields per frame would otherwise be deinterlaced only partly.
const deinterlaceFilter = "bwdif=mode=send_frame:deint=all"

// nvencPreset turns the preset's speed name into a name this NVENC generation
// accepts. Maxwell and Pascal only know the legacy names, so "auto" resolves
// to "medium" there and to "p5" on Turing and later. A speed the operator
// wrote out is passed through unchanged, because the operator may know the
// card better than this table does.
func (c Capabilities) nvencPreset(speed string) string {
	speed = strings.TrimSpace(speed)
	if speed == "" {
		if c.modernNVENC() {
			return "p5"
		}
		return "medium"
	}
	if speed != "auto" {
		return speed
	}
	if c.modernNVENC() {
		return "p5"
	}
	return "medium"
}

// operatorPlan emits a preset whose arguments the operator wrote. Nothing is
// derived, because the whole point of that escape hatch is that this package
// does not interpret the list.
func operatorPlan(preset Preset, source Source) (Plan, error) {
	plan := Plan{VideoArgs: preset.Args, Explain: "operator-written arguments"}
	if len(preset.ScalingArgs) == 0 {
		return plan, nil
	}
	if preset.scaleHeight(source.Height) == 0 {
		return plan, nil
	}
	chain, err := filterChainOf(preset.ScalingArgs)
	if err != nil {
		return Plan{}, fmt.Errorf("preset %q: %w", preset.ID, err)
	}
	plan.FilterChain = chain
	plan.Height = outputHeight(preset, source)
	return plan, nil
}

// filterChainOf turns an argument list such as ["-vf", "scale=-2:1080"] into
// the filter chain. A list without -vf cannot be applied and is an error
// rather than silently ignored.
func filterChainOf(args []string) (string, error) {
	for i, arg := range args {
		if arg != "-vf" && arg != "-filter:v" {
			continue
		}
		if i+1 >= len(args) {
			return "", fmt.Errorf("%s has no value", arg)
		}
		return args[i+1], nil
	}
	return "", fmt.Errorf("the scaling arguments have no -vf")
}

func describeFilters(filters []string) string {
	if len(filters) == 0 {
		return ""
	}
	return ", filter " + strings.Join(filters, ",")
}
