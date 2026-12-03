package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"hanstheripper/internal/exedir"
	"hanstheripper/internal/ffmpeg"
	"hanstheripper/internal/lang"
	"hanstheripper/internal/tool"
)

// AudioTarget describes one audio track that must exist in every encoded
// file, for every kept language. The encode stage builds one track per target
// per language and picks the best matching source track.
type AudioTarget struct {
	Codec    string `toml:"codec"`
	Channels int    `toml:"channels"`
	Bitrate  string `toml:"bitrate"`
	Default  bool   `toml:"default"`
	Title    string `toml:"title"`
}

// Video describes how the picture is encoded.
//
// It names one of the formats that ffmpeg.Presets offers, and the encoder owns
// the flags of those formats. The file therefore never carries ffmpeg options
// for the video, which is what lets the encoder reason about the result: it
// knows whether the picture may be filtered and how tall it may become.
type Video struct {
	// Format is the ID of one of ffmpeg.Presets, for example "hevc-quality".
	Format string `toml:"format"`
}

// Hardware is reserved for hardware-accelerated encoding.
//
// Nothing reads these fields yet. Enabling the flag is rejected rather than
// ignored, because a configuration file must not claim an acceleration the
// encoder does not perform. The fields exist now so that turning hardware
// support on later is a code change and not another change to the file format.
type Hardware struct {
	Enabled bool   `toml:"enabled"`
	Device  string `toml:"device"`
}

// Encode is how one encoded file is produced.
type Encode struct {
	Video Video `toml:"video"`
	// CustomArgs replaces every generated content argument when it is not
	// empty: the video format, the audio tracks, and the subtitles. The
	// encoder still adds the input, the trim, the chapter mapping, the
	// progress output, and the output path. The list must not contain "-i".
	CustomArgs []string `toml:"custom_args"`
	Hardware   Hardware `toml:"hardware"`
}

// Config is the whole configuration. The running process keeps one copy in a
// Store and replaces it when a new file is applied.
type Config struct {
	// Storage.
	DBPath     string `toml:"db_path"`
	StagingDir string `toml:"staging_dir"`
	MoviesRoot string `toml:"movies_root"`
	TVRoot     string `toml:"tv_root"`

	// Drive is the block device of the optical drive, for example /dev/sr0.
	// Reading a disc needs the device itself (MakeMKV) and, for hashing, a
	// read-only mount of it.
	Drive string `toml:"device"`

	// External tools.
	MakeMKVCon  string `toml:"makemkvcon"`
	MakeMKVHome string `toml:"makemkv_home"`
	FFmpeg      string `toml:"ffmpeg"`
	FFprobe     string `toml:"ffprobe"`
	TMDBAPIKey  string `toml:"tmdb_api_key"`
	// MakeMKVKey is the operator's MakeMKV activation key. It overrides the
	// beta key that the pipeline fetches from the MakeMKV forum when MakeMKV
	// rejects the stored key. An empty value leaves whatever key is already in
	// settings.conf in place, so a fetched beta key survives a restart.
	MakeMKVKey string `toml:"makemkv_key"`
	// DefaultLanguage is the language the interface starts in when neither a
	// stored choice nor the browser names one, and the language the automatic
	// lookup asks TMDB for. It is a TMDB language tag, an ISO 639-1 language
	// with an optional region, for example "en-US" or "de-DE". The titles the
	// lookup stores, and the library paths built from them, are in this
	// language. The manual search in the review view uses the interface
	// language instead.
	DefaultLanguage string `toml:"default_language"`

	// Behaviour.
	MinTitleSeconds int  `toml:"min_title_seconds"`
	EncodeWorkers   int  `toml:"encode_workers"`
	RipAllStreams   bool `toml:"rip_all_streams"`
	// AutomaticMapping is whether a scan searches TMDB for a movie disc and
	// applies the mapping when the metadata confirms the titles. With it off,
	// every new disc stays in review with the reason "mapping" and the
	// operator maps it by hand. The manual TMDB search in the review view is
	// not affected.
	AutomaticMapping bool `toml:"automatic_mapping"`

	// Language preferences, as ISO 639-2/B codes. They are normalized when
	// the configuration is loaded.
	AudioLangs    []string `toml:"audio_langs"`
	SubtitleLangs []string `toml:"subtitle_langs"`

	// Per-process timeouts. A timeout kills the whole process group.
	ProbeTimeout  time.Duration `toml:"probe_timeout"`
	InfoTimeout   time.Duration `toml:"info_timeout"`
	RipTimeout    time.Duration `toml:"rip_timeout"`
	EncodeTimeout time.Duration `toml:"encode_timeout"`

	// Encode is how the picture and the subtitles are produced. The audio is
	// described by AudioTargets below.
	Encode Encode `toml:"encode"`

	// AudioTargets is the set of audio tracks each encoded file must carry.
	AudioTargets []AudioTarget `toml:"audio_targets"`
}

// Default returns the configuration that a fresh installation starts from.
// Loading a file decodes on top of this value, so a key that is absent keeps
// its default and a key that is present, even when set to a zero value,
// overrides it.
//
// Every writable path is placed beside the executable, so the server runs out
// of the box from any working directory. The tool paths start at the system
// package manager's location; when a tool is not there, the operating system
// is asked for the path instead.
func Default() Config {
	base := exedir.Dir()

	return Config{
		DBPath:     filepath.Join(base, "hanstheripper.db"),
		StagingDir: filepath.Join(base, "staging"),
		MoviesRoot: filepath.Join(base, "completed", "movies"),
		TVRoot:     filepath.Join(base, "completed", "tv"),

		Drive: "/dev/sr0",

		MakeMKVCon:      tool.Resolve("makemkvcon", "/usr/bin/makemkvcon"),
		MakeMKVHome:     filepath.Join(base, "makemkv"),
		FFmpeg:          tool.Resolve("ffmpeg", "/usr/bin/ffmpeg"),
		FFprobe:         tool.Resolve("ffprobe", "/usr/bin/ffprobe"),
		TMDBAPIKey:      "",
		DefaultLanguage: "en-US",

		MinTitleSeconds:  600,
		EncodeWorkers:    1,
		RipAllStreams:    false,
		AutomaticMapping: true,

		AudioLangs:    []string{"eng", "ger"},
		SubtitleLangs: []string{"eng", "ger"},

		ProbeTimeout:  2 * time.Minute,
		InfoTimeout:   5 * time.Minute,
		RipTimeout:    6 * time.Hour,
		EncodeTimeout: 8 * time.Hour,

		Encode: Encode{
			Video: Video{Format: ffmpeg.DefaultPresetID},
		},

		AudioTargets: []AudioTarget{
			{
				Codec:    "aac",
				Channels: 2,
				Bitrate:  "192k",
				Default:  false,
				Title:    "Stereo",
			},
			{
				Codec:    "ac3",
				Channels: 6,
				Bitrate:  "640k",
				Default:  true,
				Title:    "5.1",
			},
		},
	}
}

// Normalize puts the configuration into the form the rest of the pipeline
// expects. Paths are trimmed, and language codes are lower-cased, converted
// to the ISO 639-2/B variant, and de-duplicated.
func (c *Config) Normalize() {
	c.DBPath = strings.TrimSpace(c.DBPath)
	c.StagingDir = strings.TrimSpace(c.StagingDir)
	c.MoviesRoot = strings.TrimSpace(c.MoviesRoot)
	c.TVRoot = strings.TrimSpace(c.TVRoot)
	c.Drive = strings.TrimSpace(c.Drive)
	c.MakeMKVCon = strings.TrimSpace(c.MakeMKVCon)
	c.MakeMKVHome = strings.TrimSpace(c.MakeMKVHome)
	c.FFmpeg = strings.TrimSpace(c.FFmpeg)
	c.FFprobe = strings.TrimSpace(c.FFprobe)
	c.MakeMKVKey = strings.TrimSpace(c.MakeMKVKey)
	c.DefaultLanguage = NormalizeLanguageTag(c.DefaultLanguage)

	c.AudioLangs = lang.CanonicalAll(c.AudioLangs)
	c.SubtitleLangs = lang.CanonicalAll(c.SubtitleLangs)

	c.Encode.Video.Format = strings.ToLower(strings.TrimSpace(c.Encode.Video.Format))
	c.Encode.CustomArgs = emptyToNil(c.Encode.CustomArgs)
	c.Encode.Hardware.Device = strings.TrimSpace(c.Encode.Hardware.Device)
}

// emptyToNil makes a list that is written as an empty table entry the same as
// one that was never mentioned. The writer emits "custom_args = []" for a list
// with no entries, and without this the loaded configuration would differ from
// the default one for no reason a reader cares about.
func emptyToNil(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	return values
}

// languageTagPattern is the shape of a TMDB language tag: an ISO 639-1
// language, optionally followed by a region of two upper-case letters or three
// digits. A tag without a region is accepted, and TMDB falls back to the
// original title where a translation is missing.
var languageTagPattern = regexp.MustCompile(`^[a-z]{2,3}(-[A-Z]{2}|-[0-9]{3})?$`)

// NormalizeLanguageTag returns a TMDB language tag in the form the API uses: a
// lower-case language and an upper-case region. A value that is not a tag at
// all survives normalization and is reported by ValidateLanguageTag, so a
// configuration error is named instead of being silently dropped.
func NormalizeLanguageTag(tag string) string {
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return ""
	}

	parts := strings.Split(tag, "-")
	parts[0] = strings.ToLower(parts[0])
	for i := 1; i < len(parts); i++ {
		parts[i] = strings.ToUpper(parts[i])
	}
	return strings.Join(parts, "-")
}

// ValidateLanguageTag reports whether tag is a TMDB language tag. The region is
// optional, because TMDB also translates per language, and a tag with no
// translation falls back to the original title rather than failing.
func ValidateLanguageTag(tag string) error {
	if !languageTagPattern.MatchString(tag) {
		return fmt.Errorf("%q is not a language tag such as \"en-US\" or \"de-DE\"", tag)
	}
	return nil
}

// Validate checks the rules that the pipeline relies on. It reports every
// problem at once instead of stopping at the first one.
func (c Config) Validate() error {
	var errs []error
	add := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}

	required := []struct {
		name  string
		value string
	}{
		{"db_path", c.DBPath},
		{"staging_dir", c.StagingDir},
		{"movies_root", c.MoviesRoot},
		{"tv_root", c.TVRoot},
		{"device", c.Drive},
		{"makemkvcon", c.MakeMKVCon},
		{"makemkv_home", c.MakeMKVHome},
		{"ffmpeg", c.FFmpeg},
		{"ffprobe", c.FFprobe},
	}
	for _, r := range required {
		if r.value == "" {
			add("%s must not be empty", r.name)
		}
	}

	if c.MinTitleSeconds <= 0 {
		add("min_title_seconds must be greater than zero")
	}
	if c.MakeMKVKey != "" && strings.ContainsAny(c.MakeMKVKey, "\r\n") {
		add("makemkv_key must not contain a line break")
	}
	if !languageTagPattern.MatchString(c.DefaultLanguage) {
		add("default_language: %v", ValidateLanguageTag(c.DefaultLanguage))
	}
	if c.EncodeWorkers < 1 {
		add("encode_workers must be at least 1")
	}
	if len(c.AudioLangs) == 0 {
		add("audio_langs must contain at least one language")
	}

	timeouts := []struct {
		name  string
		value time.Duration
	}{
		{"probe_timeout", c.ProbeTimeout},
		{"info_timeout", c.InfoTimeout},
		{"rip_timeout", c.RipTimeout},
		{"encode_timeout", c.EncodeTimeout},
	}
	for _, t := range timeouts {
		if t.value <= 0 {
			add("%s must be greater than zero", t.name)
		}
	}

	if len(c.AudioTargets) == 0 {
		add("audio_targets must contain at least one target")
	}
	defaults := 0
	for i, t := range c.AudioTargets {
		where := fmt.Sprintf("audio_targets[%d]", i)
		if t.Codec == "" {
			add("%s.codec must not be empty", where)
		}
		if t.Channels <= 0 {
			add("%s.channels must be greater than zero", where)
		}
		if t.Bitrate == "" {
			add("%s.bitrate must not be empty", where)
		}
		if t.Default {
			defaults++
		}
	}
	if defaults != 1 {
		add("exactly one audio target must set default = true, found %d", defaults)
	}

	presets, presetErr := ffmpeg.LoadPresets()
	if presetErr != nil {
		add("video presets: %v", presetErr)
	} else {
		formats := make([]string, len(presets))
		for i, preset := range presets {
			formats[i] = preset.ID
		}
		if !slices.Contains(formats, c.Encode.Video.Format) {
			add("encode.video.format must be one of %s, found %q", strings.Join(formats, ", "), c.Encode.Video.Format)
		}
	}

	if c.Encode.Hardware.Enabled {
		add("encode.hardware.enabled is not supported yet: hardware encoding is not implemented")
	}

	for _, arg := range c.Encode.CustomArgs {
		if arg == "-i" {
			add("encode.custom_args must not contain -i; the input file is supplied by the encoder")
		}
	}

	return errors.Join(errs...)
}
