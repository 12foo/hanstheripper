package ffmpeg

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Capabilities describes what the graphics hardware of this machine can do.
// It is the only place that knows which vendor's encoder is used: a preset
// names an encoder family and a codec, and the machine decides which flags
// that family needs.
//
// Only NVIDIA is modelled. A machine without an NVIDIA device reports no
// capability, and a preset that asks for hardware encoding then fails with a
// message instead of silently encoding on the CPU. The QSV and AMF formats
// that older preset lists offered are kept as operator-written argument lists,
// which is what they were.
type Capabilities struct {
	// ComputeCapability is the CUDA compute capability of the first NVIDIA
	// device, for example 5.2 for a GTX 960. Zero means no NVIDIA device.
	ComputeCapability float64
	// Device names the device the capability came from, for the log.
	Device string
}

// NVENC reports whether the machine can encode with NVENC at all.
func (c Capabilities) NVENC() bool { return c.ComputeCapability > 0 }

// modernNVENC reports whether the NVENC generation accepts the Turing-era
// preset names ("p1" to "p7"), tuning info, and multipass. Maxwell and Pascal
// cards accept only the legacy names ("hq", "slow", "medium", ...).
func (c Capabilities) modernNVENC() bool { return c.ComputeCapability >= 7.5 }

// supportsNVDEC reports whether the card can decode the given source in
// hardware. The answer has to be conservative: ffmpeg does not fall back to
// the CPU when hardware decode fails to initialise, the whole run fails. An
// unknown pixel format is therefore not decoded in hardware.
func (c Capabilities) supportsNVDEC(codec, pixFmt string) bool {
	if !c.NVENC() {
		return false
	}
	tenBit, known := bitDepth(pixFmt)
	if !known {
		return false
	}
	switch codec {
	case "h264", "mpeg2video", "vc1", "mpeg1video", "mpeg4":
		// These are 8-bit formats; a 10-bit report is unexpected and is not
		// trusted to the hardware.
		return !tenBit
	case "hevc":
		if tenBit {
			// HEVC Main10 decoding arrived with Pascal. A GTX 960 is
			// Maxwell and must decode those in software.
			return c.ComputeCapability >= 6.0
		}
		return true
	default:
		return false
	}
}

// supportsTenBitEncode reports whether the card can take a 10-bit picture into
// NVENC. Maxwell and Pascal cannot; Turing and later can.
func (c Capabilities) supportsTenBitEncode() bool { return c.ComputeCapability >= 7.5 }

// bitDepth reads the bit depth out of an ffprobe pixel format name such as
// "yuv420p", "yuv420p10le", or "nv12". The second result is false for a format
// this package does not recognise.
func bitDepth(pixFmt string) (tenBit bool, known bool) {
	name := strings.ToLower(strings.TrimSpace(pixFmt))
	if name == "" || name == "unknown" {
		return false, false
	}
	switch name {
	case "yuv420p", "yuv422p", "yuv444p", "nv12", "nv21", "nv16", "yuvj420p", "yuvj422p", "yuvj444p":
		return false, true
	case "yuv420p10le", "yuv422p10le", "yuv444p10le", "p010le", "p010", "yuv420p12le", "yuv422p12le":
		return true, true
	default:
		// A format with a bit-depth suffix is still readable.
		if strings.Contains(name, "10le") || strings.Contains(name, "12le") || strings.HasPrefix(name, "p0") {
			return true, true
		}
		if strings.Contains(name, "9le") || strings.Contains(name, "14le") || strings.Contains(name, "16le") {
			return true, true
		}
		return false, false
	}
}

// DetectCapabilities asks the system for the graphics hardware. A machine
// without nvidia-smi, or one whose nvidia-smi fails, reports no capability.
// The call is bounded by a short timeout because it runs on the startup path
// and on every format check.
func DetectCapabilities() Capabilities {
	return detectCapabilities(nvidiaSMIPath(), 5*time.Second)
}

func nvidiaSMIPath() string {
	path, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return ""
	}
	return path
}

// detectCapabilities runs the capability query. It is a separate function so
// that a test can point it at a script instead of the real driver.
func detectCapabilities(binary string, timeout time.Duration) Capabilities {
	if binary == "" {
		return Capabilities{}
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// compute_cap is reported by current drivers. The query fails on an old
	// driver or on a machine whose driver is not loaded, which both mean "no
	// hardware encoding" for this pipeline.
	output, err := exec.CommandContext(ctx, binary,
		"--query-gpu=name,compute_cap", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return Capabilities{}
	}
	return parseCapabilities(string(output))
}

// parseCapabilities reads the "name, compute_cap" lines nvidia-smi prints.
// The first device is used; a multi-GPU machine encodes on the device ffmpeg
// picks, and picking the first is the same assumption ffmpeg makes.
func parseCapabilities(output string) Capabilities {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, capability, ok := strings.Cut(line, ",")
		if !ok {
			continue
		}
		value, err := strconv.ParseFloat(strings.TrimSpace(capability), 64)
		if err != nil || value <= 0 {
			continue
		}
		return Capabilities{
			ComputeCapability: value,
			Device:            strings.TrimSpace(name),
		}
	}
	return Capabilities{}
}

func (c Capabilities) String() string {
	if !c.NVENC() {
		return "no hardware encoder"
	}
	generation := "legacy NVENC"
	if c.modernNVENC() {
		generation = "modern NVENC"
	}
	return fmt.Sprintf("%s, compute capability %.1f, %s", c.Device, c.ComputeCapability, generation)
}

// capabilityCache holds the detection result of one process. The machine does
// not gain a graphics card while the server runs, and the query runs on every
// format check.
var capabilityCache struct {
	once  sync.Once
	value Capabilities
}

// CachedCapabilities returns the detection result, running the query once per
// process. The configuration editor and every encode see the same answer.
func CachedCapabilities() Capabilities {
	capabilityCache.once.Do(func() {
		capabilityCache.value = DetectCapabilities()
	})
	return capabilityCache.value
}
