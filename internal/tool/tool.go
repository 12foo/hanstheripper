// Package tool checks that an external tool is present at an explicit path
// and reports its version.
//
// A Tool is opened from the path in the configuration. Opening fails when the
// path is not an executable file, so a driver built from a Tool can rely on
// the program being there. Finding a tool that is not at the configured path
// is a separate step: Find asks the operating system's which, then whereis,
// instead of searching the filesystem itself.
package tool

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Tool is one external program at a known path.
type Tool struct {
	// Name is the program name used in messages, for example "ffmpeg".
	Name string
	// Path is the executable that is run.
	Path string
}

// Open checks that path is an executable file and returns the Tool for it.
// It does not search PATH: the caller passes the path it intends to run, so a
// typo fails here instead of silently running a different program.
func Open(name, path string) (*Tool, error) {
	if path == "" {
		return nil, fmt.Errorf("tool %s: path is empty", name)
	}

	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("tool %s: %w", name, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("tool %s: %s is a directory", name, path)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return nil, fmt.Errorf("tool %s: %s is not executable", name, path)
	}

	return &Tool{Name: name, Path: path}, nil
}

// Ready reports whether name at path is an executable file. It is the check a
// driver exposes as IsReady, so that a missing tool can be reported without
// preventing startup.
func Ready(name, path string) error {
	_, err := Open(name, path)
	return err
}

// Output runs the tool with args and returns its combined standard output and
// standard error. The output is returned even when the process exits non-zero;
// callers that care about the exit status inspect the error too.
func (t *Tool) Output(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, t.Path, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("%s: %s %s: %w", t.Name, t.Path, strings.Join(args, " "), err)
	}
	return output, nil
}

// Version runs the tool with args and returns the trimmed output. The caller
// supplies the arguments that make the tool print its version, because the
// programs use different flags.
func (t *Tool) Version(ctx context.Context, args ...string) (string, error) {
	output, err := t.Output(ctx, args...)
	if err != nil {
		return "", err
	}

	version := strings.TrimSpace(string(output))
	if version == "" {
		return "", fmt.Errorf("%s: %s reported no version", t.Name, t.Path)
	}
	return version, nil
}

// Resolve returns path when it is an executable file. Otherwise it asks the
// operating system for name and returns that path when one is found. It
// returns path unchanged when neither works, so a configuration keeps the
// path the operator wrote.
func Resolve(name, path string) string {
	if _, err := Open(name, path); err == nil {
		return path
	}
	if found, err := Find(name); err == nil {
		return found
	}
	return path
}

// Find asks which for name and falls back to whereis. It does not search the
// filesystem itself, so it returns quickly even when the tool is absent.
func Find(name string) (string, error) {
	if name == "" {
		return "", errors.New("tool: name is empty")
	}

	path, whichErr := findWithWhich(name)
	if whichErr == nil {
		return path, nil
	}

	path, whereisErr := findWithWhereis(name)
	if whereisErr == nil {
		return path, nil
	}

	return "", fmt.Errorf("tool %s: %w", name, errors.Join(whichErr, whereisErr))
}

func findWithWhich(name string) (string, error) {
	output, err := exec.Command("which", name).Output()
	if err != nil {
		return "", fmt.Errorf("which %s: %w", name, err)
	}

	path := strings.TrimSpace(string(output))
	if path == "" {
		return "", fmt.Errorf("which %s: no path found", name)
	}
	if _, err := Open(name, path); err != nil {
		return "", fmt.Errorf("which %s: %w", name, err)
	}
	return path, nil
}

func findWithWhereis(name string) (string, error) {
	output, err := exec.Command("whereis", "-b", name).Output()
	if err != nil {
		return "", fmt.Errorf("whereis %s: %w", name, err)
	}

	// whereis prints "name: /path/to/name" and may list several paths.
	text := strings.TrimSpace(string(output))
	colon := strings.IndexByte(text, ':')
	if colon < 0 {
		return "", fmt.Errorf("whereis %s: unexpected output %q", name, text)
	}
	for _, path := range strings.Fields(text[colon+1:]) {
		if _, err := Open(name, path); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("whereis %s: no executable found", name)
}
