package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"hanstheripper/internal/exedir"
	"hanstheripper/internal/ffmpeg"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestLoadDefaults(t *testing.T) {
	path := writeFile(t, `
# Only the key that has no default is present.
tmdb_api_key = "key"
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Default()
	want.TMDBAPIKey = "key"
	if !reflect.DeepEqual(cfg, want) {
		t.Fatalf("Load returned\n%+v\nwant\n%+v", cfg, want)
	}
}

func TestLoadMissingFileUsesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent.toml")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load of a missing file: %v", err)
	}
	if want := Default(); !reflect.DeepEqual(cfg, want) {
		t.Fatalf("Load of a missing file returned\n%+v\nwant\n%+v", cfg, want)
	}
}

func TestDefaultPathsAreBesideExecutable(t *testing.T) {
	base := exedir.Dir()
	cfg := Default()

	got := map[string]string{
		"db_path":      cfg.DBPath,
		"staging_dir":  cfg.StagingDir,
		"movies_root":  cfg.MoviesRoot,
		"tv_root":      cfg.TVRoot,
		"makemkv_home": cfg.MakeMKVHome,
	}
	want := map[string]string{
		"db_path":      filepath.Join(base, "hanstheripper.db"),
		"staging_dir":  filepath.Join(base, "staging"),
		"movies_root":  filepath.Join(base, "completed", "movies"),
		"tv_root":      filepath.Join(base, "completed", "tv"),
		"makemkv_home": filepath.Join(base, "makemkv"),
	}
	for name, wantPath := range want {
		if got[name] != wantPath {
			t.Errorf("%s = %q, want %q", name, got[name], wantPath)
		}
	}
}

func TestLoadRoundTrip(t *testing.T) {
	want := Default()
	want.TMDBAPIKey = "abc123"
	want.MakeMKVKey = "M-operator-key"
	want.EncodeWorkers = 3
	want.RipAllStreams = true
	want.AutomaticMapping = false
	want.MinTitleSeconds = 900
	want.AudioLangs = []string{"eng", "ger", "fre"}
	want.SubtitleLangs = []string{"eng"}
	want.DefaultLanguage = "de-DE"
	want.RipTimeout = 90 * time.Minute
	want.Encode.Video = Video{Format: "avc-quality-1080p"}
	want.Encode.CustomArgs = []string{"-c:v", "libx265", "-tune", "film"}
	want.Encode.Hardware = Hardware{Device: "/dev/dri/renderD128"}
	want.AudioTargets = []AudioTarget{
		{Codec: "aac", Channels: 2, Bitrate: "160k", Title: `Stereo "main"`},
		{Codec: "eac3", Channels: 6, Bitrate: "768k", Default: true, Title: "5.1"},
	}
	want.Normalize()

	var buf strings.Builder
	if err := Write(&buf, want); err != nil {
		t.Fatalf("Write: %v", err)
	}
	path := writeFile(t, buf.String())

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load after Write: %v\n%s", err, buf.String())
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip mismatch:\ngot  %+v\nwant %+v\n%s", got, want, buf.String())
	}
}

func TestLoadNormalizesLanguages(t *testing.T) {
	path := writeFile(t, `
tmdb_api_key = "key"
audio_langs = ["ENG", "deu", "ger", "fra"]
subtitle_langs = ["DEU", "eng", "eng"]
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := []string{"eng", "ger", "fre"}; !reflect.DeepEqual(cfg.AudioLangs, want) {
		t.Errorf("AudioLangs = %v, want %v", cfg.AudioLangs, want)
	}
	if want := []string{"ger", "eng"}; !reflect.DeepEqual(cfg.SubtitleLangs, want) {
		t.Errorf("SubtitleLangs = %v, want %v", cfg.SubtitleLangs, want)
	}
}

func TestLoadNormalizesDefaultLanguage(t *testing.T) {
	path := writeFile(t, `
default_language = " DE-de "
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.DefaultLanguage; got != "de-DE" {
		t.Errorf("default_language = %q, want de-DE", got)
	}
}

func TestLoadRejectsUnknownKey(t *testing.T) {
	path := writeFile(t, `
tmdb_api_key = "key"
encode_worker = 2
`)
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load accepted an unknown key")
	}
	if !strings.Contains(err.Error(), "encode_worker") {
		t.Fatalf("error does not name the unknown key: %v", err)
	}
}

func TestLoadReportsEveryProblem(t *testing.T) {
	path := writeFile(t, `
db_path      = ""
tmdb_api_key = ""
default_language = "german"
makemkv_key = "key\nother"
encode_workers = 0
min_title_seconds = 0
probe_timeout = "0s"

[encode]
custom_args = ["-i", "input.mkv"]

[encode.video]
format = "av1-quality"

[encode.hardware]
enabled = true

[[audio_targets]]
codec    = "aac"
channels = 2
bitrate  = "192k"
default  = true

[[audio_targets]]
codec    = "ac3"
channels = 6
bitrate  = "640k"
default  = true
`)
	_, err := Load(path)
	if err == nil {
		t.Fatal("Load accepted an invalid configuration")
	}
	for _, want := range []string{
		"db_path must not be empty",
		"makemkv_key must not contain a line break",
		"default_language: \"german\" is not a language tag",
		"encode_workers must be at least 1",
		"min_title_seconds",
		"probe_timeout",
		"exactly one audio target",
		"encode.video.format must be one of",
		"encode.hardware.enabled is not supported yet",
		"encode.custom_args must not contain -i",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not contain %q:\n%v", want, err)
		}
	}
}

func TestLoadExplainsReplacedKeys(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{
			"renamed default language",
			`metadata_language = "de-DE"`,
			[]string{"metadata_language", "replaced by", "default_language"},
		},
		{
			"old argument list",
			`ffmpeg_video_args = ["-c:v", "libx265"]`,
			[]string{"ffmpeg_video_args", "replaced by", "[encode.video]"},
		},
		{
			"old video settings",
			"[encode.video]\nquality = 22",
			[]string{"encode.video.quality", "replaced by", "[encode.video] format"},
		},
		{
			"removed subtitle table",
			"[encode.subtitles]\nmode = \"copy\"",
			[]string{"encode.subtitles", "removed", "copied for the audio languages"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := writeFile(t, c.body+"\n")
			_, err := Load(path)
			if err == nil {
				t.Fatal("Load accepted a configuration from before the encode rework")
			}
			for _, want := range c.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error does not contain %q: %v", want, err)
				}
			}
		})
	}
}

func TestValidateRejectsUnknownFormat(t *testing.T) {
	cfg := Default()
	cfg.TMDBAPIKey = "key"
	cfg.Encode.Video.Format = "av1-quality"
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted an unknown video format")
	}
	if !strings.Contains(err.Error(), "encode.video.format must be one of") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidateAcceptsEveryFormat(t *testing.T) {
	presets, err := ffmpeg.LoadPresets()
	if err != nil {
		t.Fatalf("LoadPresets: %v", err)
	}
	for _, preset := range presets {
		cfg := Default()
		cfg.TMDBAPIKey = "key"
		cfg.Encode.Video.Format = preset.ID
		if err := cfg.Validate(); err != nil {
			t.Errorf("format %q is offered but rejected: %v", preset.ID, err)
		}
	}
}

func TestValidateRejectsInputInCustomArgs(t *testing.T) {
	cfg := Default()
	cfg.TMDBAPIKey = "key"
	cfg.Encode.CustomArgs = []string{"-i", "input.mkv"}
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted a custom argument list with -i")
	}
	if !strings.Contains(err.Error(), "must not contain -i") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDefaultEncodeSettings(t *testing.T) {
	cfg := Default()
	want := Video{Format: ffmpeg.DefaultPresetID}
	if !reflect.DeepEqual(cfg.Encode.Video, want) {
		t.Fatalf("default video = %+v, want %+v", cfg.Encode.Video, want)
	}
	if len(cfg.Encode.CustomArgs) != 0 {
		t.Fatalf("default custom args = %v, want none", cfg.Encode.CustomArgs)
	}
	if cfg.Encode.Hardware.Enabled {
		t.Fatal("default configuration enables hardware encoding")
	}
}

func TestValidateAcceptsDefault(t *testing.T) {
	cfg := Default()
	cfg.TMDBAPIKey = "key"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default configuration is invalid: %v", err)
	}
}

func TestValidateRejectsEmptyAudioTargets(t *testing.T) {
	cfg := Default()
	cfg.TMDBAPIKey = "key"
	cfg.AudioTargets = nil
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted an empty audio target list")
	}
	if !strings.Contains(err.Error(), "audio_targets must contain at least one target") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidateRejectsDefaultLanguageThatIsNotATag(t *testing.T) {
	cfg := Default()
	cfg.TMDBAPIKey = "key"
	cfg.DefaultLanguage = "german"
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate accepted a default language that is not a tag")
	}
	if !strings.Contains(err.Error(), "is not a language tag") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestDefaultDefaultLanguage(t *testing.T) {
	if got := Default().DefaultLanguage; got != "en-US" {
		t.Fatalf("default default_language = %q, want en-US", got)
	}
}

func TestWriteFileRoundTripAndPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	want := Default()
	want.TMDBAPIKey = "key"
	want.Normalize()

	if err := WriteFile(path, want); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("mode = %o, want 600", got)
	}

	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load after WriteFile: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip mismatch:\ngot  %+v\nwant %+v", got, want)
	}
}

func TestWriteEmptyAudioTargets(t *testing.T) {
	cfg := Default()
	cfg.AudioTargets = nil

	var buf strings.Builder
	if err := Write(&buf, cfg); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !strings.Contains(buf.String(), "audio_targets = []") {
		t.Fatalf("empty target list is not written as an empty array:\n%s", buf.String())
	}
	if strings.Contains(buf.String(), "[[audio_targets]]") {
		t.Fatalf("empty target list produced a table:\n%s", buf.String())
	}
}

func TestQuote(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"plain", `"plain"`},
		{`with "quotes"`, `"with \"quotes\""`},
		{`back\slash`, `"back\\slash"`},
		{"tab\there", `"tab\there"`},
		{"bell\x07", `"bell\u0007"`},
	}
	for _, tt := range tests {
		if got := quote(tt.in); got != tt.want {
			t.Errorf("quote(%q) = %s, want %s", tt.in, got, tt.want)
		}
	}
}

func TestFormatDuration(t *testing.T) {
	tests := []struct {
		in   time.Duration
		want string
	}{
		{0, "0s"},
		{45 * time.Second, "45s"},
		{2 * time.Minute, "2m"},
		{90 * time.Minute, "1h30m"},
		{6 * time.Hour, "6h"},
		{1500 * time.Millisecond, "1.5s"},
	}
	for _, tt := range tests {
		if got := FormatDuration(tt.in); got != tt.want {
			t.Errorf("FormatDuration(%v) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
