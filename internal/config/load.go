package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
)

// Load reads a configuration file on top of Default, normalizes it, and
// validates it. A file that does not exist is not an error: the server starts
// from Default, which is what makes it usable without `config init`.
//
// Unknown keys are an error: a misspelled key would otherwise be silently
// ignored and the default would be used instead, which is exactly the kind of
// failure that is hard to notice.
func Load(path string) (Config, error) {
	cfg := Default()

	md, err := toml.DecodeFile(path, &cfg)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg.Normalize()
			if err := cfg.Validate(); err != nil {
				return Config{}, fmt.Errorf("config %s: %w", path, err)
			}
			return cfg, nil
		}
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, key := range undecoded {
			keys[i] = key.String()
		}
		// The two argument lists, the removed encode keys, and the renamed
		// default language are named here instead of only being called unknown,
		// because the file needs a decision, not a spelling fix.
		replaced := map[string]string{
			"metadata_language":       "default_language",
			"ffmpeg_video_args":       "[encode.video] format",
			"ffmpeg_subtitle_args":    "the subtitle rule (subtitles are copied for the audio languages)",
			"encode.video.codec":      "[encode.video] format",
			"encode.video.quality":    "[encode.video] format",
			"encode.video.preset":     "[encode.video] format",
			"encode.video.max_height": "[encode.video] format",
			"encode.video.extra_args": "encode.custom_args",
		}
		for _, key := range keys {
			if replacement, ok := replaced[key]; ok {
				return Config{}, fmt.Errorf("config %s: %s was replaced by %s", path, key, replacement)
			}
			if strings.HasPrefix(key, "encode.subtitles") {
				return Config{}, fmt.Errorf("config %s: %s was removed: subtitles are copied for the audio languages", path, key)
			}
		}
		return Config{}, fmt.Errorf("config %s: unknown keys: %s", path, strings.Join(keys, ", "))
	}

	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}
