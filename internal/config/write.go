package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// WriteFile writes c to path. The file is written to a temporary name in
// the same directory, flushed, and renamed, so a crash or a full disk cannot
// leave a half-written configuration behind.
func WriteFile(path string, c Config) error {
	var buf bytes.Buffer
	if err := Write(&buf, c); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".hanstheripper-*.toml")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// Write writes c as a commented TOML file. The output is deterministic, so it
// can be used both for `hanstheripper config init` and in tests.
//
// Write does not validate. A caller that has a Config from Load can rely on
// it being valid; a caller that builds one by hand should call Validate
// first, because writing an invalid configuration only moves the failure to
// the next startup.
func Write(out io.Writer, c Config) error {
	w := &writer{w: out}

	w.line("# hanstheripper configuration.")
	w.line("#")
	w.line("# Changes are applied at runtime while no pipeline work is running.")
	w.line("# db_path requires a restart.")
	w.line("# Values shown are the defaults of a fresh installation, except where")
	w.line("# this file was written from a different configuration.")
	w.line("#")
	w.line("# Language codes are ISO 639-2/B. The /T variants (deu, fra, ...) are")
	w.line("# normalized to these when the file is read. default_language is the")
	w.line("# exception: it is a TMDB language tag such as en-US.")
	w.line("#")
	w.line("# tmdb_api_key is required and is not shipped with a default.")
	w.line("# makemkv_key is optional. When it is empty, a beta key is fetched from")
	w.line("# the MakeMKV forum if MakeMKV rejects the key that is in settings.conf.")

	w.line("")
	w.line("# --- storage ---------------------------------------------------------")
	w.line("")
	w.line("db_path     = %s", quote(c.DBPath))
	w.line("staging_dir = %s", quote(c.StagingDir))
	w.line("movies_root = %s", quote(c.MoviesRoot))
	w.line("tv_root     = %s", quote(c.TVRoot))

	w.line("")
	w.line("# --- drive -----------------------------------------------------------")
	w.line("")
	w.line("# Block device of the optical drive. Hashing a disc mounts it read-only")
	w.line("# through udisks and unmounts it again; MakeMKV reads the device itself.")
	w.line("device = %s", quote(c.Drive))

	w.line("")
	w.line("# --- external tools --------------------------------------------------")
	w.line("")
	w.line("makemkvcon  = %s", quote(c.MakeMKVCon))
	w.line("# Directory that MakeMKV uses as HOME. The selection rule and the key")
	w.line("# are written to .MakeMKV/settings.conf below it.")
	w.line("makemkv_home = %s", quote(c.MakeMKVHome))
	w.line("ffmpeg      = %s", quote(c.FFmpeg))
	w.line("ffprobe     = %s", quote(c.FFprobe))
	w.line("tmdb_api_key = %s", quote(c.TMDBAPIKey))
	w.line("# MakeMKV activation key. Overrides the beta key fetched from the forum.")
	w.line("# Leave it empty to keep the key that is already in settings.conf.")
	w.line("makemkv_key = %s", quote(c.MakeMKVKey))
	w.line("")
	w.line("# Default language, as a TMDB tag. The interface starts in it when neither")
	w.line("# a stored choice nor the browser names a language, and the automatic")
	w.line("# lookup asks TMDB for it. The titles that lookup stores, and the library")
	w.line("# paths built from them, are in this language.")
	w.line("# The manual search in the review view uses the interface language.")
	w.line("default_language = %s", quote(c.DefaultLanguage))

	w.line("")
	w.line("# --- behaviour -------------------------------------------------------")
	w.line("")
	w.line("# automatic_mapping searches TMDB for a movie disc during a scan and maps")
	w.line("# it when the runtime confirms the titles. When it is off, every disc waits")
	w.line("# in review and the operator maps it by hand. The manual TMDB search in the")
	w.line("# review view is always available.")
	w.line("automatic_mapping = %s", strconv.FormatBool(c.AutomaticMapping))
	w.line("min_title_seconds = %d", c.MinTitleSeconds)
	w.line("encode_workers    = %d", c.EncodeWorkers)
	w.line("rip_all_streams   = %s", strconv.FormatBool(c.RipAllStreams))

	w.line("")
	w.line("# --- languages -------------------------------------------------------")
	w.line("")
	w.line("audio_langs    = %s", quoteSlice(c.AudioLangs))
	w.line("subtitle_langs = %s", quoteSlice(c.SubtitleLangs))

	w.line("")
	w.line("# --- timeouts --------------------------------------------------------")
	w.line("")
	w.line("# Each external process runs with its own timeout and its own process")
	w.line("# group. The whole group is killed when the timeout expires.")
	w.line("probe_timeout  = %s", quoteDuration(c.ProbeTimeout))
	w.line("info_timeout   = %s", quoteDuration(c.InfoTimeout))
	w.line("rip_timeout    = %s", quoteDuration(c.RipTimeout))
	w.line("encode_timeout = %s", quoteDuration(c.EncodeTimeout))

	w.line("")
	w.line("# --- encoding --------------------------------------------------------")
	w.line("")
	w.line("# The video format is the ID of one of the formats the encoder offers.")
	w.line("# A format is an ffmpeg argument list: the codec, the quality, the encoder")
	w.line("# speed, the height cap, and the flags that scale the picture down to it.")
	w.line("# The flags live in the encoder, so this file only names a format, and a")
	w.line("# shorter source is never scaled up.")
	w.line("#")
	w.line("# custom_args replaces every generated content argument when the list is")
	w.line("# not empty: the video format, the audio tracks, and the subtitles. The")
	w.line("# encoder still adds the input, the trim, the chapters, the progress")
	w.line("# output, and the output path. It must not contain -i.")
	w.line("[encode]")
	w.line("custom_args = %s", quoteSlice(c.Encode.CustomArgs))

	w.line("")
	w.line("[encode.video]")
	w.line("format = %s", quote(c.Encode.Video.Format))

	w.line("")
	w.line("# Reserved for hardware-accelerated encoding. Nothing reads these fields")
	w.line("# yet, and enabling them is rejected.")
	w.line("[encode.hardware]")
	w.line("enabled = %s", strconv.FormatBool(c.Encode.Hardware.Enabled))
	w.line("device  = %s", quote(c.Encode.Hardware.Device))

	w.line("")
	w.line("# --- audio targets ---------------------------------------------------")
	w.line("")
	w.line("# Every encoded file carries one track per target, for each kept")
	w.line("# language. Exactly one target sets default = true.")
	if len(c.AudioTargets) == 0 {
		w.line("")
		w.line("audio_targets = []")
		return w.err
	}
	for i, target := range c.AudioTargets {
		if i > 0 {
			w.line("")
		}
		w.line("[[audio_targets]]")
		w.line("codec    = %s", quote(target.Codec))
		w.line("channels = %d", target.Channels)
		w.line("bitrate  = %s", quote(target.Bitrate))
		w.line("default  = %s", strconv.FormatBool(target.Default))
		w.line("title    = %s", quote(target.Title))
	}

	return w.err
}

type writer struct {
	w   io.Writer
	err error
}

func (w *writer) line(format string, args ...any) {
	if w.err != nil {
		return
	}
	_, w.err = fmt.Fprintf(w.w, format+"\n", args...)
}

// FormatDuration renders a duration the way the configuration file writes it.
// Go's own form adds empty components ("6h0m0s"); the file uses the shorter
// form that still parses back to the same value.
func FormatDuration(d time.Duration) string {
	if d <= 0 || d%time.Second != 0 {
		return d.String()
	}
	hours := d / time.Hour
	minutes := (d % time.Hour) / time.Minute
	seconds := (d % time.Minute) / time.Second

	var b strings.Builder
	if hours > 0 {
		fmt.Fprintf(&b, "%dh", hours)
	}
	if minutes > 0 {
		fmt.Fprintf(&b, "%dm", minutes)
	}
	if seconds > 0 {
		fmt.Fprintf(&b, "%ds", seconds)
	}
	if b.Len() == 0 {
		return "0s"
	}
	return b.String()
}

func quoteDuration(d time.Duration) string {
	return quote(FormatDuration(d))
}

func quoteSlice(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = quote(v)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// quote writes s as a TOML basic string. Go's strconv.Quote is not used
// because it can emit \x escapes, which TOML does not accept.
func quote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
