package ffmpeg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testPresetJSON = `[
  {
    "id": "test",
    "name": "🐌 test · source",
    "args": ["-c:v", "mpeg4"],
    "max_height": 0,
    "scaling_args": []
  }
]`

func TestLoadPresetsFallsBackToEmbedded(t *testing.T) {
	presets, err := loadPresets(filepath.Join(t.TempDir(), "absent.json"), []byte(testPresetJSON))
	if err != nil {
		t.Fatalf("loadPresets: %v", err)
	}
	if len(presets) != 1 || presets[0].ID != "test" {
		t.Fatalf("presets = %+v, want the embedded test preset", presets)
	}
}

func TestLoadPresetsUsesFileNextToTheBinary(t *testing.T) {
	path := filepath.Join(t.TempDir(), presetsFileName)
	if err := os.WriteFile(path, []byte(testPresetJSON), 0o644); err != nil {
		t.Fatalf("write presets: %v", err)
	}

	presets, err := loadPresets(path, []byte(`[]`))
	if err != nil {
		t.Fatalf("loadPresets: %v", err)
	}
	if len(presets) != 1 || presets[0].ID != "test" {
		t.Fatalf("presets = %+v, want the disk preset", presets)
	}
}

func TestLoadPresetsRejectsUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), presetsFileName)
	body := strings.Replace(testPresetJSON, `"scaling_args": []`, `"scaling_args": [], "hardware": true`, 1)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write presets: %v", err)
	}

	if _, err := loadPresets(path, []byte(`[]`)); err == nil {
		t.Fatal("loadPresets accepted an unknown field")
	}
}

func TestLoadPresetsRejectsDuplicateIDs(t *testing.T) {
	body := `[
	  {"id":"same","name":"first","args":["-c:v","copy"],"max_height":0,"scaling_args":[]},
	  {"id":"same","name":"second","args":["-c:v","copy"],"max_height":0,"scaling_args":[]}
	]`
	if _, err := parsePresets([]byte(body)); err == nil {
		t.Fatal("parsePresets accepted duplicate IDs")
	}
}
