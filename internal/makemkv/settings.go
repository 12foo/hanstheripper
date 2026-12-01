package makemkv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// settingsKey is the MakeMKV setting that carries the stream selection rule.
const settingsKey = "app_DefaultSelectionString"

// keySetting is the MakeMKV setting that carries the activation key.
const keySetting = "app_Key"

// SettingsPath returns the file MakeMKV reads its settings from when HOME is
// home. MakeMKV puts its application data in a .MakeMKV directory below the
// home directory, so the file is not opts.Home itself even though opts.Home is
// what the process receives as HOME.
func SettingsPath(home string) string {
	return filepath.Join(home, ".MakeMKV", "settings.conf")
}

// WriteSettings writes the selection rule and, when key is not empty, the
// activation key into the MakeMKV settings file below opts.Home.
//
// An empty key leaves the existing app_Key line untouched: the key may have
// been entered by the operator, or it may be the beta key that a previous job
// fetched. A non-empty key is the operator's configured key and replaces
// whatever is there, which is what makes the configuration field override the
// automatic beta key.
//
// The file is rewritten rather than replaced because MakeMKV stores other
// settings in it. Only the selection rule and the key are touched; every
// other line is kept as it is. A file that does not exist yet gets a short
// header and the settings that were given.
//
// The write goes through a temporary file in the same directory and a rename,
// so a rip that starts while the file is being written never reads half of it.
func WriteSettings(opts Options, rule, key string) error {
	if opts.Home == "" {
		return errors.New("makemkv: write settings: no MakeMKV home directory")
	}
	if rule == "" {
		return errors.New("makemkv: write settings: no selection rule")
	}
	if strings.ContainsAny(rule, "\r\n") {
		return errors.New("makemkv: write settings: the selection rule contains a line break")
	}
	if key != "" && strings.ContainsAny(key, "\r\n") {
		return errors.New("makemkv: write settings: the key contains a line break")
	}

	path := SettingsPath(opts.Home)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("makemkv: write settings: %w", err)
	}

	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("makemkv: write settings: %w", err)
	}

	updated := setSetting(string(existing), settingsKey, rule)
	if key != "" {
		updated = setSetting(updated, keySetting, key)
	}
	temp := path + ".tmp"
	if err := os.WriteFile(temp, []byte(updated), 0o644); err != nil {
		return fmt.Errorf("makemkv: write settings: %w", err)
	}
	if err := os.Rename(temp, path); err != nil {
		os.Remove(temp)
		return fmt.Errorf("makemkv: write settings: %w", err)
	}
	return nil
}

// setSetting replaces the line for key in content, or appends it when the key
// is absent. A duplicate definition is removed, because MakeMKV's behaviour
// with two values for one setting is not defined. The rest of the file is
// preserved byte for byte, including its header and ordering.
func setSetting(content, key, value string) string {
	line := fmt.Sprintf("%s = %q", key, value)

	lines := strings.Split(content, "\n")
	// A trailing newline produces one empty final element. It is not a line of
	// the file and is added back at the end.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	result := make([]string, 0, len(lines)+1)
	found := false
	for _, existing := range lines {
		trimmed := strings.TrimSpace(existing)
		if strings.HasPrefix(trimmed, "#") {
			result = append(result, existing)
			continue
		}
		name := existing
		if equals := strings.IndexByte(name, '='); equals >= 0 {
			name = name[:equals]
		}
		if strings.TrimSpace(name) == key {
			if !found {
				result = append(result, line)
				found = true
			}
			continue
		}
		result = append(result, existing)
	}
	if !found {
		if len(result) == 0 || (len(result) == 1 && strings.TrimSpace(result[0]) == "") {
			result = []string{"# MakeMKV settings written by hanstheripper.", ""}
		}
		result = append(result, line)
	}

	return strings.Join(result, "\n") + "\n"
}
