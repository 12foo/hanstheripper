package ffmpeg

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"hanstheripper/internal/exedir"
)

// presetsFileName is the file embedded in the binary and, when present beside
// the executable, the live copy that takes precedence.
const presetsFileName = "presets.json"

//go:embed presets.json
var embeddedPresets []byte

// LoadPresets reads the video formats from presets.json. A file beside the
// executable wins over the embedded copy, so a changed file is used on the
// next read without rebuilding the binary.
func LoadPresets() ([]Preset, error) {
	return loadPresets(filepath.Join(exedir.Dir(), presetsFileName), embeddedPresets)
}

func loadPresets(path string, embedded []byte) ([]Preset, error) {
	data, err := os.ReadFile(path)
	source := path
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		data = embedded
		source = "embedded " + presetsFileName
	}

	presets, err := parsePresets(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	return presets, nil
}

func parsePresets(data []byte) ([]Preset, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	var presets []Preset
	if err := decoder.Decode(&presets); err != nil {
		return nil, err
	}

	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, errors.New("trailing data after the preset list")
		}
		return nil, err
	}

	if err := validatePresets(presets); err != nil {
		return nil, err
	}
	return presets, nil
}

func validatePresets(presets []Preset) error {
	if len(presets) == 0 {
		return errors.New("the preset list is empty")
	}

	seen := make(map[string]bool, len(presets))
	for i, preset := range presets {
		where := fmt.Sprintf("preset %d", i)
		if preset.ID == "" {
			return fmt.Errorf("%s has no id", where)
		}
		where = fmt.Sprintf("preset %q", preset.ID)
		if seen[preset.ID] {
			return fmt.Errorf("%s appears twice", where)
		}
		seen[preset.ID] = true

		if preset.Name == "" {
			return fmt.Errorf("%s has no name", where)
		}
		if preset.MaxHeight < 0 || preset.MaxHeight%2 != 0 {
			return fmt.Errorf("%s has an invalid height cap %d", where, preset.MaxHeight)
		}

		if !preset.isDeclarative() {
			// An operator-written format keeps the rules it always had.
			if len(preset.Args) == 0 {
				return fmt.Errorf("%s has no args and no codec", where)
			}
			for _, arg := range append(append([]string{}, preset.Args...), preset.ScalingArgs...) {
				if arg == "-i" {
					return fmt.Errorf("%s contains -i, which the encoder supplies", where)
				}
			}
			if (preset.MaxHeight > 0) != (len(preset.ScalingArgs) > 0) {
				return fmt.Errorf(
					"%s has max_height %d and %d scaling arguments; both or neither are expected",
					where, preset.MaxHeight, len(preset.ScalingArgs),
				)
			}
			continue
		}

		switch preset.Codec {
		case "hevc", "h264":
			if preset.Encoder != EncoderHardware && preset.Encoder != EncoderSoftware {
				return fmt.Errorf("%s has codec %q and encoder %q; an encoder is required", where, preset.Codec, preset.Encoder)
			}
			if preset.Quality.CRF <= 0 || preset.Quality.CQ <= 0 {
				return fmt.Errorf("%s has crf %d and cq %d; both must be set", where, preset.Quality.CRF, preset.Quality.CQ)
			}
			if preset.Speed == "" {
				return fmt.Errorf("%s has no speed", where)
			}
		case "copy":
			if preset.Encoder != "" {
				return fmt.Errorf("%s copies the video and names the encoder %q", where, preset.Encoder)
			}
		default:
			return fmt.Errorf("%s has the unknown codec %q", where, preset.Codec)
		}
	}
	return nil
}

// PresetByID returns the format with the given ID, or false when the loaded
// preset list does not contain it.
func PresetByID(id string) (Preset, bool) {
	presets, err := LoadPresets()
	if err != nil {
		return Preset{}, false
	}
	for _, preset := range presets {
		if preset.ID == id {
			return preset, true
		}
	}
	return Preset{}, false
}
