package ffmpeg

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScaleHeight(t *testing.T) {
	cases := []struct {
		name         string
		sourceHeight int
		maxHeight    int
		want         int
	}{
		{"source above the cap is scaled down", 2160, 1080, 1080},
		{"source at the cap is kept", 1080, 1080, 0},
		{"source below the cap is never scaled up", 576, 1080, 0},
		{"no cap keeps the source resolution", 2160, 0, 0},
		{"an unknown source height is not scaled", 0, 1080, 0},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ScaleHeight(c.sourceHeight, c.maxHeight); got != c.want {
				t.Fatalf("ScaleHeight(%d, %d) = %d, want %d", c.sourceHeight, c.maxHeight, got, c.want)
			}
		})
	}
}

func TestPresetsAreWellFormed(t *testing.T) {
	presets, err := LoadPresets()
	if err != nil {
		t.Fatalf("LoadPresets: %v", err)
	}

	seen := make(map[string]bool)
	for _, preset := range presets {
		if preset.ID == "" {
			t.Error("a preset has no ID")
		}
		if seen[preset.ID] {
			t.Errorf("preset %q appears twice", preset.ID)
		}
		seen[preset.ID] = true

		if !preset.isDeclarative() {
			if len(preset.Args) == 0 {
				t.Errorf("preset %q has neither a codec nor arguments", preset.ID)
			}
			for _, arg := range append(append([]string{}, preset.Args...), preset.ScalingArgs...) {
				if arg == "-i" {
					t.Errorf("preset %q contains -i, which the encoder supplies", preset.ID)
				}
			}
			// A cap without scaling arguments would promise a height it never
			// produces, and scaling arguments without a cap would never be used.
			if (preset.MaxHeight > 0) != (len(preset.ScalingArgs) > 0) {
				t.Errorf("preset %q has max_height %d and %d scaling arguments; both or neither are expected",
					preset.ID, preset.MaxHeight, len(preset.ScalingArgs))
			}
		}
		if preset.MaxHeight%2 != 0 {
			t.Errorf("preset %q has an odd height cap %d", preset.ID, preset.MaxHeight)
		}
	}

	if _, ok := PresetByID(DefaultPresetID); !ok {
		t.Fatalf("the default preset %q is not in the list", DefaultPresetID)
	}
	if _, ok := PresetByID("no-such-format"); ok {
		t.Error("PresetByID accepted an unknown ID")
	}
}

func fakeBinary(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func TestProberReady(t *testing.T) {
	path := fakeBinary(t, t.TempDir(), "ffprobe", "true")

	prober := NewProber(nil, Options{Binary: path})
	if err := prober.IsReady(); err != nil {
		t.Fatalf("IsReady: %v", err)
	}
}

func TestProberIsNotReadyForMissingBinary(t *testing.T) {
	prober := NewProber(nil, Options{Binary: filepath.Join(t.TempDir(), "absent")})
	if err := prober.IsReady(); err == nil {
		t.Fatal("IsReady accepted a binary that does not exist")
	}
}

func TestEncoderReady(t *testing.T) {
	path := fakeBinary(t, t.TempDir(), "ffmpeg", "true")

	encoder := NewEncoder(nil, nil, Options{Binary: path})
	if err := encoder.IsReady(); err != nil {
		t.Fatalf("IsReady: %v", err)
	}
}

func TestEncoderIsNotReadyForMissingBinary(t *testing.T) {
	encoder := NewEncoder(nil, nil, Options{Binary: filepath.Join(t.TempDir(), "absent")})
	if err := encoder.IsReady(); err == nil {
		t.Fatal("IsReady accepted a binary that does not exist")
	}
}

func TestProberReportsVersion(t *testing.T) {
	path := fakeBinary(t, t.TempDir(), "ffprobe", "echo 'ffprobe version test'")

	prober := NewProber(nil, Options{Binary: path})
	version, err := prober.Version(context.Background())
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	if version != "ffprobe version test" {
		t.Fatalf("Version = %q, want %q", version, "ffprobe version test")
	}
}

func TestEncoderReportsVersion(t *testing.T) {
	path := fakeBinary(t, t.TempDir(), "ffmpeg", "echo 'ffmpeg version test'")

	encoder := NewEncoder(nil, nil, Options{Binary: path})
	version, err := encoder.Version(context.Background())
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	if version != "ffmpeg version test" {
		t.Fatalf("Version = %q, want %q", version, "ffmpeg version test")
	}
}

func TestCheckPresetRunsThePreset(t *testing.T) {
	path := fakeBinary(t, t.TempDir(), "ffmpeg", "exit 0")
	// The default preset is a GPU format. A machine without an NVIDIA device
	// would refuse it, so the check runs against the software format here.
	preset, ok := PresetByID("hevc-sw-1080p")
	if !ok {
		t.Fatalf("missing preset %q", "hevc-sw-1080p")
	}

	if err := CheckPreset(context.Background(), path, preset); err != nil {
		t.Fatalf("CheckPreset: %v", err)
	}
}

func TestCheckPresetRefusesHardwareWithoutAGPU(t *testing.T) {
	path := fakeBinary(t, t.TempDir(), "ffmpeg", "exit 0")
	preset, ok := PresetByID(DefaultPresetID)
	if !ok {
		t.Fatalf("missing default preset %q", DefaultPresetID)
	}

	// The check reads the cached capabilities of this machine. On a machine
	// without an NVIDIA device the hardware format has to be refused with a
	// message that names the reason instead of a failed encode hours later.
	if CachedCapabilities().NVENC() {
		t.Skip("this machine reports an NVIDIA device")
	}
	err := CheckPreset(context.Background(), path, preset)
	if err == nil || !strings.Contains(err.Error(), "NVIDIA") {
		t.Fatalf("CheckPreset = %v, want a message about the missing device", err)
	}
}

func TestCheckPresetReportsTheFFmpegError(t *testing.T) {
	path := fakeBinary(t, t.TempDir(), "ffmpeg", "echo 'Unknown encoder' >&2\nexit 1")
	preset, ok := PresetByID("hevc-sw-1080p")
	if !ok {
		t.Fatalf("missing preset %q", "hevc-sw-1080p")
	}

	err := CheckPreset(context.Background(), path, preset)
	if err == nil {
		t.Fatal("CheckPreset accepted a failing ffmpeg")
	}
	if !strings.Contains(err.Error(), "Unknown encoder") {
		t.Fatalf("error does not include ffmpeg output: %v", err)
	}
}
