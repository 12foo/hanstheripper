package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/ffmpeg"
	"hanstheripper/internal/pipeline"
	"hanstheripper/internal/tool"
)

// configData is the configuration as the editor sees it. Durations are
// strings ("6h") because that is how they are written in the file, and the
// TMDB and MakeMKV keys are never sent to the browser: the editor gets a
// boolean instead and an empty field means "keep the stored key".
type configData struct {
	DBPath     string `json:"db_path"`
	StagingDir string `json:"staging_dir"`
	MoviesRoot string `json:"movies_root"`
	TVRoot     string `json:"tv_root"`
	Device     string `json:"device"`

	MakeMKVCon  string `json:"makemkvcon"`
	MakeMKVHome string `json:"makemkv_home"`
	FFmpeg      string `json:"ffmpeg"`
	FFprobe     string `json:"ffprobe"`
	TMDBAPIKey  string `json:"tmdb_api_key"`
	TMDBKeySet  bool   `json:"tmdb_api_key_set"`
	MakeMKVKey  string `json:"makemkv_key"`
	MakeMKVSet  bool   `json:"makemkv_key_set"`

	// DefaultLanguage is the language the interface starts in when nothing
	// more specific is known, and the language the automatic lookup stores
	// titles in.
	DefaultLanguage string `json:"default_language"`

	MinTitleSeconds  int  `json:"min_title_seconds"`
	EncodeWorkers    int  `json:"encode_workers"`
	RipAllStreams    bool `json:"rip_all_streams"`
	AutomaticMapping bool `json:"automatic_mapping"`

	AudioLangs    []string `json:"audio_langs"`
	SubtitleLangs []string `json:"subtitle_langs"`

	ProbeTimeout  string `json:"probe_timeout"`
	InfoTimeout   string `json:"info_timeout"`
	RipTimeout    string `json:"rip_timeout"`
	EncodeTimeout string `json:"encode_timeout"`

	Encode encodeData `json:"encode"`

	AudioTargets []audioTargetData `json:"audio_targets"`
}

// presetData is one video format as the editor sees it. The argument lists are
// sent along so that the interface can show what a format does without
// repeating the encoder's table in JavaScript.
type presetData struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Args        []string `json:"args"`
	MaxHeight   int      `json:"max_height"`
	ScalingArgs []string `json:"scaling_args"`
}

// encodeData mirrors config.Encode. The editor shows the video format and the
// custom argument list; the hardware table is carried through untouched until
// hardware support exists.
type encodeData struct {
	Video      videoData    `json:"video"`
	CustomArgs []string     `json:"custom_args"`
	Hardware   hardwareData `json:"hardware"`
}

type videoData struct {
	Format string `json:"format"`
}

type hardwareData struct {
	Enabled bool   `json:"enabled"`
	Device  string `json:"device"`
}

type audioTargetData struct {
	Codec    string `json:"codec"`
	Channels int    `json:"channels"`
	Bitrate  string `json:"bitrate"`
	Default  bool   `json:"default"`
	Title    string `json:"title"`
}

// toolStatus tells the editor which parts of the form it can offer. The
// checks use the configuration that is being shown, so saving a broken tool
// path makes the relevant controls disappear immediately.
type toolStatus struct {
	FFmpeg  bool `json:"ffmpeg"`
	MakeMKV bool `json:"makemkv"`
}

type configResponse struct {
	Path            string       `json:"path"`
	RestartRequired bool         `json:"restart_required"`
	LoadError       string       `json:"load_error,omitempty"`
	Config          configData   `json:"config"`
	EncodePresets   []presetData `json:"encode_presets"`
	Tools           toolStatus   `json:"tools"`
}

func (s *server) getConfig(w http.ResponseWriter, r *http.Request) {
	presets, err := ffmpeg.LoadPresets()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error":    "could not load the video presets",
			"problems": []string{err.Error()},
		})
		return
	}

	current := s.currentConfig()
	response := configResponse{
		Path:          s.opts.ConfigPath,
		EncodePresets: presetDataOf(presets),
		Tools:         toolStatusOf(current),
	}

	loaded, err := config.Load(s.opts.ConfigPath)
	if err != nil {
		// The file on disk cannot be read. Show what the server is running
		// with, and say that saving will replace the file.
		response.Config = configToData(current)
		response.LoadError = err.Error()
		response.RestartRequired = true
		writeJSON(w, http.StatusOK, response)
		return
	}

	response.Config = configToData(loaded)
	response.Tools = toolStatusOf(loaded)
	response.RestartRequired = !sameConfig(loaded, current)
	writeJSON(w, http.StatusOK, response)
}

func (s *server) currentConfig() config.Config {
	if s.opts.Config == nil {
		return config.Config{}
	}
	return s.opts.Config.Current()
}

// getLanguage answers the default language alone. The interface asks for it
// before its first render, and that start-up step needs nothing else from the
// configuration. A server without a readable configuration answers with an
// empty value, which the interface reads as "no preference".
func (s *server) getLanguage(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"default_language": s.currentConfig().DefaultLanguage,
	})
}

func toolStatusOf(c config.Config) toolStatus {
	return toolStatus{
		FFmpeg:  tool.Ready("ffmpeg", c.FFmpeg) == nil,
		MakeMKV: tool.Ready("makemkvcon", c.MakeMKVCon) == nil,
	}
}

func (s *server) checkVideoFormat(w http.ResponseWriter, r *http.Request) {
	format := strings.TrimSpace(r.URL.Query().Get("format"))
	presets, err := ffmpeg.LoadPresets()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error":    "could not load the video presets",
			"problems": []string{err.Error()},
		})
		return
	}

	var preset ffmpeg.Preset
	found := false
	for _, candidate := range presets {
		if candidate.ID == format {
			preset = candidate
			found = true
			break
		}
	}
	if !found {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error": fmt.Sprintf("unknown video format %q", format),
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	var encoder ffmpeg.Encoder
	if s.opts.App != nil {
		encoder = s.opts.App.Encoder()
	}

	var checkErr error
	if encoder != nil {
		checkErr = encoder.CheckPreset(ctx, preset)
	} else {
		checkErr = ffmpeg.CheckPreset(ctx, s.currentConfig().FFmpeg, preset)
	}

	response := map[string]any{"format": preset.ID, "ok": checkErr == nil}
	if checkErr != nil {
		response["error"] = checkErr.Error()
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *server) putConfig(w http.ResponseWriter, r *http.Request) {
	if s.opts.ConfigPath == "" {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error": "no configuration file is configured for this server",
		})
		return
	}

	current := s.currentConfig()

	var body configData
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":    "invalid request body",
			"problems": []string{err.Error()},
		})
		return
	}

	cfg, problems := body.toConfig()

	if cfg.TMDBAPIKey == "" {
		// An empty field means "keep the stored key".
		if stored, err := config.Load(s.opts.ConfigPath); err == nil {
			cfg.TMDBAPIKey = stored.TMDBAPIKey
		} else {
			cfg.TMDBAPIKey = current.TMDBAPIKey
		}
	}
	if cfg.MakeMKVKey == "" {
		// The MakeMKV key follows the same rule: an empty field keeps the
		// stored key, and the beta key that a rip fetched is not in this file
		// at all.
		if stored, err := config.Load(s.opts.ConfigPath); err == nil {
			cfg.MakeMKVKey = stored.MakeMKVKey
		} else {
			cfg.MakeMKVKey = current.MakeMKVKey
		}
	}

	cfg.Normalize()
	if len(problems) == 0 {
		if err := cfg.Validate(); err != nil {
			problems = splitProblems(err)
		}
	}
	if len(problems) > 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":    "invalid configuration",
			"problems": problems,
		})
		return
	}

	// db_path and device are the restart-only settings: the database is
	// opened and the drive is opened once, at startup. Everything else is
	// applied to the running process, and the old value of a restart-only
	// setting stays in force until the next start.
	restartRequired := cfg.DBPath != current.DBPath || cfg.Drive != current.Drive
	applyCfg := cfg
	if restartRequired {
		applyCfg.DBPath = current.DBPath
		applyCfg.Drive = current.Drive
	}
	changed := !sameConfig(applyCfg, current)
	applied := false

	if changed && s.opts.App != nil {
		if err := s.opts.App.Reload(applyCfg); err != nil {
			switch {
			case errors.Is(err, pipeline.ErrWorkersRunning):
				writeJSON(w, http.StatusConflict, map[string]any{
					"error":    "configuration was not saved or applied because the pipeline is processing work",
					"problems": []string{err.Error()},
				})
				return
			case errors.Is(err, pipeline.ErrRestartRequired):
				restartRequired = true
			default:
				writeJSON(w, http.StatusInternalServerError, map[string]any{
					"error":    "could not apply the configuration",
					"problems": []string{err.Error()},
				})
				return
			}
		} else {
			applied = true
		}
	}

	if err := config.WriteFile(s.opts.ConfigPath, cfg); err != nil {
		if applied {
			// The file could not be replaced. Put the running process back on
			// the configuration that matches the file.
			_ = s.opts.App.Reload(current)
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error":    "could not write the configuration file",
			"problems": []string{err.Error()},
		})
		return
	}

	if changed && !applied {
		restartRequired = true
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"saved":            true,
		"restart_required": restartRequired,
	})
}

func presetDataOf(presets []ffmpeg.Preset) []presetData {
	// The slice is built here rather than from ffmpeg.Presets directly so
	// that the JSON field names stay in one place.
	result := make([]presetData, len(presets))
	for i, preset := range presets {
		// Empty lists are sent as [] rather than null, so the editor can
		// iterate over them without a guard.
		args := preset.Args
		if args == nil {
			args = []string{}
		}
		scaling := preset.ScalingArgs
		if scaling == nil {
			scaling = []string{}
		}

		result[i] = presetData{
			ID:          preset.ID,
			Name:        preset.Name,
			Args:        args,
			MaxHeight:   preset.MaxHeight,
			ScalingArgs: scaling,
		}
	}
	return result
}

func configToData(c config.Config) configData {
	targets := make([]audioTargetData, len(c.AudioTargets))
	for i, target := range c.AudioTargets {
		targets[i] = audioTargetData{
			Codec:    target.Codec,
			Channels: target.Channels,
			Bitrate:  target.Bitrate,
			Default:  target.Default,
			Title:    target.Title,
		}
	}

	return configData{
		DBPath:           c.DBPath,
		StagingDir:       c.StagingDir,
		MoviesRoot:       c.MoviesRoot,
		TVRoot:           c.TVRoot,
		Device:           c.Drive,
		MakeMKVCon:       c.MakeMKVCon,
		MakeMKVHome:      c.MakeMKVHome,
		FFmpeg:           c.FFmpeg,
		FFprobe:          c.FFprobe,
		TMDBAPIKey:       "",
		TMDBKeySet:       c.TMDBAPIKey != "",
		MakeMKVKey:       "",
		MakeMKVSet:       c.MakeMKVKey != "",
		DefaultLanguage:  c.DefaultLanguage,
		MinTitleSeconds:  c.MinTitleSeconds,
		EncodeWorkers:    c.EncodeWorkers,
		RipAllStreams:    c.RipAllStreams,
		AutomaticMapping: c.AutomaticMapping,
		AudioLangs:       c.AudioLangs,
		SubtitleLangs:    c.SubtitleLangs,
		ProbeTimeout:     config.FormatDuration(c.ProbeTimeout),
		InfoTimeout:      config.FormatDuration(c.InfoTimeout),
		RipTimeout:       config.FormatDuration(c.RipTimeout),
		EncodeTimeout:    config.FormatDuration(c.EncodeTimeout),
		Encode: encodeData{
			Video:      videoData{Format: c.Encode.Video.Format},
			CustomArgs: c.Encode.CustomArgs,
			Hardware: hardwareData{
				Enabled: c.Encode.Hardware.Enabled,
				Device:  c.Encode.Hardware.Device,
			},
		},
		AudioTargets: targets,
	}
}

// toConfig converts the editor payload. Duration strings that do not parse
// are reported as problems rather than becoming a zero timeout, which would
// read as "no limit" in the config file.
func (d configData) toConfig() (config.Config, []string) {
	cfg := config.Config{
		DBPath:           d.DBPath,
		StagingDir:       d.StagingDir,
		MoviesRoot:       d.MoviesRoot,
		TVRoot:           d.TVRoot,
		Drive:            d.Device,
		MakeMKVCon:       d.MakeMKVCon,
		MakeMKVHome:      d.MakeMKVHome,
		FFmpeg:           d.FFmpeg,
		FFprobe:          d.FFprobe,
		TMDBAPIKey:       d.TMDBAPIKey,
		MakeMKVKey:       d.MakeMKVKey,
		DefaultLanguage:  d.DefaultLanguage,
		MinTitleSeconds:  d.MinTitleSeconds,
		EncodeWorkers:    d.EncodeWorkers,
		RipAllStreams:    d.RipAllStreams,
		AutomaticMapping: d.AutomaticMapping,
		AudioLangs:       d.AudioLangs,
		SubtitleLangs:    d.SubtitleLangs,
		Encode: config.Encode{
			Video:      config.Video{Format: d.Encode.Video.Format},
			CustomArgs: d.Encode.CustomArgs,
			Hardware: config.Hardware{
				Enabled: d.Encode.Hardware.Enabled,
				Device:  d.Encode.Hardware.Device,
			},
		},
	}

	var problems []string
	durations := []struct {
		name string
		raw  string
		dst  *time.Duration
	}{
		{"probe_timeout", d.ProbeTimeout, &cfg.ProbeTimeout},
		{"info_timeout", d.InfoTimeout, &cfg.InfoTimeout},
		{"rip_timeout", d.RipTimeout, &cfg.RipTimeout},
		{"encode_timeout", d.EncodeTimeout, &cfg.EncodeTimeout},
	}
	for _, duration := range durations {
		value, err := time.ParseDuration(strings.TrimSpace(duration.raw))
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", duration.name, err))
			continue
		}
		*duration.dst = value
	}

	targets := make([]config.AudioTarget, len(d.AudioTargets))
	for i, target := range d.AudioTargets {
		targets[i] = config.AudioTarget{
			Codec:    target.Codec,
			Channels: target.Channels,
			Bitrate:  target.Bitrate,
			Default:  target.Default,
			Title:    target.Title,
		}
	}
	cfg.AudioTargets = targets

	return cfg, problems
}

// configFingerprint is a hash of the canonical TOML representation. Two
// configurations are the same when they produce the same file, which is the
// comparison the operator cares about.
func configFingerprint(c config.Config) (string, error) {
	var buf bytes.Buffer
	if err := config.Write(&buf, c); err != nil {
		return "", err
	}
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:]), nil
}

// sameConfig reports whether two configurations produce the same file. A
// configuration that cannot be written is reported as different rather than as
// equal, so that a failure never reads as "nothing changed".
func sameConfig(a, b config.Config) bool {
	left, leftErr := configFingerprint(a)
	right, rightErr := configFingerprint(b)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return left == right
}

func splitProblems(err error) []string {
	if err == nil {
		return nil
	}
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		var problems []string
		for _, item := range joined.Unwrap() {
			problems = append(problems, item.Error())
		}
		return problems
	}
	return strings.Split(strings.TrimSpace(err.Error()), "\n")
}
