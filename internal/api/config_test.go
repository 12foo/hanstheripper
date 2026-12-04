package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"hanstheripper/internal/config"
	"hanstheripper/internal/ffmpeg"
	"hanstheripper/internal/pipeline"
)

func runningConfig(t *testing.T) config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.TMDBAPIKey = "secret-key"
	cfg.MakeMKVKey = "M-operator-key"
	cfg.StagingDir = t.TempDir()
	return cfg
}

func newHandler(t *testing.T, cfg config.Config, path string) http.Handler {
	t.Helper()
	store := config.NewStore(cfg)
	app := pipeline.NewApp(pipeline.Deps{Config: store})
	return New(Options{App: app, Config: store, ConfigPath: path})
}

func do(t *testing.T, handler http.Handler, method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()

	var reader *strings.Reader
	if body == nil {
		reader = strings.NewReader("")
	} else {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("encode request: %v", err)
		}
		reader = strings.NewReader(string(encoded))
	}

	rec := httptest.NewRecorder()
	request := httptest.NewRequest(method, path, reader)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	handler.ServeHTTP(rec, request)

	var decoded map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
			t.Fatalf("decode response %q: %v", rec.Body.String(), err)
		}
	}
	return rec, decoded
}

func getConfig(t *testing.T, handler http.Handler) map[string]any {
	t.Helper()
	rec, body := do(t, handler, http.MethodGet, "/api/config", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/config = %d, body %s", rec.Code, rec.Body.String())
	}
	return body
}

func dataOf(t *testing.T, response map[string]any) map[string]any {
	t.Helper()
	data, ok := response["config"].(map[string]any)
	if !ok {
		t.Fatalf("response has no config object: %v", response)
	}
	return data
}

func TestGetConfigMasksSecret(t *testing.T) {
	cfg := runningConfig(t)
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	if err := config.WriteFile(path, cfg); err != nil {
		t.Fatalf("write config: %v", err)
	}

	body := getConfig(t, newHandler(t, cfg, path))
	data := dataOf(t, body)

	if got := data["tmdb_api_key"]; got != "" {
		t.Errorf("tmdb_api_key = %v, want empty", got)
	}
	if got := data["tmdb_api_key_set"]; got != true {
		t.Errorf("tmdb_api_key_set = %v, want true", got)
	}
	if got := data["makemkv_key"]; got != "" {
		t.Errorf("makemkv_key = %v, want empty", got)
	}
	if got := data["makemkv_key_set"]; got != true {
		t.Errorf("makemkv_key_set = %v, want true", got)
	}
	if got := data["default_language"]; got != "en-US" {
		t.Errorf("default_language = %v, want en-US", got)
	}
	if got := body["restart_required"]; got != false {
		t.Errorf("restart_required = %v, want false", got)
	}
	if got := data["encode_workers"]; got != float64(1) {
		t.Errorf("encode_workers = %v, want 1", got)
	}
	if got := data["automatic_mapping"]; got != true {
		t.Errorf("automatic_mapping = %v, want true", got)
	}
}

func TestGetConfigUsesDefaultsWhenFileIsMissing(t *testing.T) {
	cfg := config.Default()
	path := filepath.Join(t.TempDir(), "absent.toml")

	body := getConfig(t, newHandler(t, cfg, path))

	if _, ok := body["load_error"]; ok {
		t.Errorf("load_error is set for a missing file: %v", body["load_error"])
	}
	if got := body["restart_required"]; got != false {
		t.Errorf("restart_required = %v, want false", got)
	}
	if got := dataOf(t, body)["db_path"]; got != cfg.DBPath {
		t.Errorf("db_path = %v, want %q", got, cfg.DBPath)
	}
}

func TestGetConfigFallsBackWhenFileIsBroken(t *testing.T) {
	cfg := runningConfig(t)
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	if err := os.WriteFile(path, []byte("this is not toml = ["), 0o600); err != nil {
		t.Fatalf("write broken config: %v", err)
	}

	body := getConfig(t, newHandler(t, cfg, path))

	if got := body["load_error"]; got == nil || got == "" {
		t.Error("load_error is empty, want the parse error")
	}
	if got := body["restart_required"]; got != true {
		t.Errorf("restart_required = %v, want true", got)
	}
	if got := dataOf(t, body)["staging_dir"]; got != cfg.StagingDir {
		t.Errorf("staging_dir = %v, want the running value %q", got, cfg.StagingDir)
	}
}

func TestPutConfigWritesAndKeepsStoredKey(t *testing.T) {
	cfg := runningConfig(t)
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	if err := config.WriteFile(path, cfg); err != nil {
		t.Fatalf("write config: %v", err)
	}
	handler := newHandler(t, cfg, path)

	body := getConfig(t, handler)
	data := dataOf(t, body)
	data["encode_workers"] = 4
	data["automatic_mapping"] = false
	data["audio_langs"] = []string{"eng"}
	data["tmdb_api_key"] = ""
	data["makemkv_key"] = ""

	rec, response := do(t, handler, http.MethodPut, "/api/config", data)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d, body %s", rec.Code, rec.Body.String())
	}
	if got := response["saved"]; got != true {
		t.Errorf("saved = %v, want true", got)
	}
	if got := response["restart_required"]; got != false {
		t.Errorf("restart_required = %v, want false", got)
	}

	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if loaded.EncodeWorkers != 4 {
		t.Errorf("encode_workers = %d, want 4", loaded.EncodeWorkers)
	}
	if loaded.AutomaticMapping {
		t.Error("automatic_mapping = true, want false")
	}
	if loaded.TMDBAPIKey != "secret-key" {
		t.Errorf("tmdb key = %q, want the stored key to survive an empty field", loaded.TMDBAPIKey)
	}
	if loaded.MakeMKVKey != "M-operator-key" {
		t.Errorf("makemkv key = %q, want the stored key to survive an empty field", loaded.MakeMKVKey)
	}
	if got := strings.Join(loaded.AudioLangs, ","); got != "eng" {
		t.Errorf("audio_langs = %s, want eng", got)
	}
}

func TestPutConfigRoundTripsDefaultLanguage(t *testing.T) {
	cfg := runningConfig(t)
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	if err := config.WriteFile(path, cfg); err != nil {
		t.Fatalf("write config: %v", err)
	}
	handler := newHandler(t, cfg, path)

	data := dataOf(t, getConfig(t, handler))
	data["default_language"] = "de-DE"

	rec, _ := do(t, handler, http.MethodPut, "/api/config", data)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d, body %s", rec.Code, rec.Body.String())
	}

	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if loaded.DefaultLanguage != "de-DE" {
		t.Errorf("default_language = %q, want de-DE", loaded.DefaultLanguage)
	}
}

func TestGetLanguageAnswersTheDefaultLanguage(t *testing.T) {
	cfg := runningConfig(t)
	cfg.DefaultLanguage = "de-DE"
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	if err := config.WriteFile(path, cfg); err != nil {
		t.Fatalf("write config: %v", err)
	}
	handler := newHandler(t, cfg, path)

	rec, body := do(t, handler, http.MethodGet, "/api/language", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/language = %d, body %s", rec.Code, rec.Body.String())
	}
	if got := body["default_language"]; got != "de-DE" {
		t.Errorf("default_language = %v, want de-DE", got)
	}
}

func TestPutConfigAcceptsANewMakeMKVKey(t *testing.T) {
	cfg := runningConfig(t)
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	if err := config.WriteFile(path, cfg); err != nil {
		t.Fatalf("write config: %v", err)
	}
	handler := newHandler(t, cfg, path)

	data := dataOf(t, getConfig(t, handler))
	data["makemkv_key"] = "T-new-beta-key"
	rec, _ := do(t, handler, http.MethodPut, "/api/config", data)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d, body %s", rec.Code, rec.Body.String())
	}

	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if loaded.MakeMKVKey != "T-new-beta-key" {
		t.Errorf("makemkv key = %q, want the entered key", loaded.MakeMKVKey)
	}
}

func TestPutConfigRoundTripsEncodeSettings(t *testing.T) {
	cfg := runningConfig(t)
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	if err := config.WriteFile(path, cfg); err != nil {
		t.Fatalf("write config: %v", err)
	}
	handler := newHandler(t, cfg, path)

	data := dataOf(t, getConfig(t, handler))
	encode, ok := data["encode"].(map[string]any)
	if !ok {
		t.Fatalf("config has no encode object: %v", data)
	}
	encode["video"].(map[string]any)["format"] = "avc-sw-1080p"
	encode["custom_args"] = []string{"-c:v", "libx265", "-tune", "film"}

	rec, _ := do(t, handler, http.MethodPut, "/api/config", data)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d, body %s", rec.Code, rec.Body.String())
	}

	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	want := config.Encode{
		Video:      config.Video{Format: "avc-sw-1080p"},
		CustomArgs: []string{"-c:v", "libx265", "-tune", "film"},
	}
	if !reflect.DeepEqual(loaded.Encode, want) {
		t.Fatalf("encode settings did not survive the round trip:\ngot  %+v\nwant %+v", loaded.Encode, want)
	}
}

func TestGetConfigOffersTheVideoFormats(t *testing.T) {
	cfg := runningConfig(t)
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	if err := config.WriteFile(path, cfg); err != nil {
		t.Fatalf("write config: %v", err)
	}

	body := getConfig(t, newHandler(t, cfg, path))

	presets, ok := body["encode_presets"].([]any)
	if !ok || len(presets) == 0 {
		t.Fatalf("response has no encode_presets list: %v", body)
	}
	want, err := ffmpeg.LoadPresets()
	if err != nil {
		t.Fatalf("load presets: %v", err)
	}
	for i, preset := range presets {
		entry, ok := preset.(map[string]any)
		if !ok {
			t.Fatalf("preset %d is not an object: %v", i, preset)
		}
		if got := entry["id"]; got != want[i].ID {
			t.Errorf("preset %d id = %v, want %q", i, got, want[i].ID)
		}
		if got := entry["name"]; got != want[i].Name {
			t.Errorf("preset %d name = %v, want %q", i, got, want[i].Name)
		}
		if got := entry["codec"]; got != want[i].Codec {
			t.Errorf("preset %d codec = %v, want %q", i, got, want[i].Codec)
		}
		if got := entry["encoder"]; got != string(want[i].Encoder) {
			t.Errorf("preset %d encoder = %v, want %q", i, got, want[i].Encoder)
		}
	}
}

func TestGetConfigReportsMissingTools(t *testing.T) {
	cfg := runningConfig(t)
	dir := t.TempDir()
	cfg.FFmpeg = filepath.Join(dir, "missing-ffmpeg")
	cfg.MakeMKVCon = filepath.Join(dir, "missing-makemkvcon")
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	if err := config.WriteFile(path, cfg); err != nil {
		t.Fatalf("write config: %v", err)
	}

	body := getConfig(t, newHandler(t, cfg, path))
	tools, ok := body["tools"].(map[string]any)
	if !ok {
		t.Fatalf("response has no tools object: %v", body)
	}
	if got := tools["ffmpeg"]; got != false {
		t.Errorf("tools.ffmpeg = %v, want false", got)
	}
	if got := tools["makemkv"]; got != false {
		t.Errorf("tools.makemkv = %v, want false", got)
	}
}

func TestGetConfigReportsReadyTools(t *testing.T) {
	cfg := runningConfig(t)
	dir := t.TempDir()
	cfg.FFmpeg = filepath.Join(dir, "ffmpeg")
	cfg.MakeMKVCon = filepath.Join(dir, "makemkvcon")
	for _, path := range []string{cfg.FFmpeg, cfg.MakeMKVCon} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	if err := config.WriteFile(path, cfg); err != nil {
		t.Fatalf("write config: %v", err)
	}

	body := getConfig(t, newHandler(t, cfg, path))
	tools, ok := body["tools"].(map[string]any)
	if !ok {
		t.Fatalf("response has no tools object: %v", body)
	}
	if got := tools["ffmpeg"]; got != true {
		t.Errorf("tools.ffmpeg = %v, want true", got)
	}
	if got := tools["makemkv"]; got != true {
		t.Errorf("tools.makemkv = %v, want true", got)
	}
}

func TestPutConfigRejectsInvalidConfiguration(t *testing.T) {
	cfg := runningConfig(t)
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	if err := config.WriteFile(path, cfg); err != nil {
		t.Fatalf("write config: %v", err)
	}
	handler := newHandler(t, cfg, path)

	data := dataOf(t, getConfig(t, handler))
	targets := data["audio_targets"].([]any)
	for _, target := range targets {
		target.(map[string]any)["default"] = true
	}

	rec, response := do(t, handler, http.MethodPut, "/api/config", data)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PUT = %d, want 422, body %s", rec.Code, rec.Body.String())
	}
	if got := response["error"]; got != "invalid configuration" {
		t.Errorf("error = %v", got)
	}
	problems := response["problems"].([]any)
	found := false
	for _, problem := range problems {
		if strings.Contains(problem.(string), "exactly one audio target") {
			found = true
		}
	}
	if !found {
		t.Errorf("problems do not mention the default target: %v", problems)
	}

	// The file must be untouched.
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	defaults := 0
	for _, target := range loaded.AudioTargets {
		if target.Default {
			defaults++
		}
	}
	if defaults != 1 {
		t.Errorf("file changed after a rejected save: %d default targets", defaults)
	}
}

func TestPutConfigRejectsBadDuration(t *testing.T) {
	cfg := runningConfig(t)
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	if err := config.WriteFile(path, cfg); err != nil {
		t.Fatalf("write config: %v", err)
	}
	handler := newHandler(t, cfg, path)

	data := dataOf(t, getConfig(t, handler))
	data["rip_timeout"] = "soon"

	rec, response := do(t, handler, http.MethodPut, "/api/config", data)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PUT = %d, want 422, body %s", rec.Code, rec.Body.String())
	}
	problems, _ := response["problems"].([]any)
	if len(problems) != 1 || !strings.Contains(problems[0].(string), "rip_timeout") {
		t.Fatalf("problems = %v, want one about rip_timeout", problems)
	}
}

func TestUnknownEndpointIs404(t *testing.T) {
	rec, _ := do(t, New(Options{}), http.MethodGet, "/api/nope", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET /api/nope = %d, want 404", rec.Code)
	}
}

func TestPutConfigRequiresRestartForDatabasePath(t *testing.T) {
	cfg := runningConfig(t)
	path := filepath.Join(t.TempDir(), "hanstheripper.toml")
	if err := config.WriteFile(path, cfg); err != nil {
		t.Fatalf("write config: %v", err)
	}
	store := config.NewStore(cfg)
	app := pipeline.NewApp(pipeline.Deps{Config: store})
	handler := New(Options{App: app, Config: store, ConfigPath: path})

	data := dataOf(t, getConfig(t, handler))
	newPath := filepath.Join(t.TempDir(), "other.db")
	data["db_path"] = newPath
	data["encode_workers"] = 2

	rec, response := do(t, handler, http.MethodPut, "/api/config", data)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT = %d, body %s", rec.Code, rec.Body.String())
	}
	if got := response["saved"]; got != true {
		t.Errorf("saved = %v, want true", got)
	}
	if got := response["restart_required"]; got != true {
		t.Errorf("restart_required = %v, want true", got)
	}
	if got := app.Config().DBPath; got != cfg.DBPath {
		t.Errorf("running db_path = %q, want %q", got, cfg.DBPath)
	}
	if got := app.Config().EncodeWorkers; got != 2 {
		t.Errorf("running encode_workers = %d, want 2", got)
	}

	loaded, err := config.Load(path)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if loaded.DBPath != newPath {
		t.Errorf("saved db_path = %q, want %q", loaded.DBPath, newPath)
	}
}

// TestCheckVideoFormatSucceeds runs the check against a software format,
// because a hardware format is refused on a machine without an NVIDIA device.
func TestCheckVideoFormatSucceeds(t *testing.T) {
	cfg := runningConfig(t)
	cfg.FFmpeg = filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(cfg.FFmpeg, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write ffmpeg: %v", err)
	}

	rec, body := do(t, newHandler(t, cfg, filepath.Join(t.TempDir(), "absent.toml")),
		http.MethodGet, "/api/config/check-video-format?format=hevc-sw-1080p", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d, body %s", rec.Code, rec.Body.String())
	}
	if got := body["ok"]; got != true {
		t.Errorf("ok = %v, want true; error %v", got, body["error"])
	}
}

func TestCheckVideoFormatReportsFailure(t *testing.T) {
	cfg := runningConfig(t)
	cfg.FFmpeg = filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(cfg.FFmpeg, []byte("#!/bin/sh\necho 'Unknown encoder' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatalf("write ffmpeg: %v", err)
	}

	rec, body := do(t, newHandler(t, cfg, filepath.Join(t.TempDir(), "absent.toml")),
		http.MethodGet, "/api/config/check-video-format?format=hevc-sw-1080p", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET = %d, body %s", rec.Code, rec.Body.String())
	}
	if got := body["ok"]; got != false {
		t.Errorf("ok = %v, want false", got)
	}
	if got, _ := body["error"].(string); !strings.Contains(got, "Unknown encoder") {
		t.Errorf("error = %q, want the ffmpeg output", got)
	}
}

func TestCheckVideoFormatRejectsUnknownFormat(t *testing.T) {
	cfg := runningConfig(t)
	rec, _ := do(t, newHandler(t, cfg, filepath.Join(t.TempDir(), "absent.toml")),
		http.MethodGet, "/api/config/check-video-format?format=no-such-format", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET = %d, want 400", rec.Code)
	}
}
