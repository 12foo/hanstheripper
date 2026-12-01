// Package makemkv drives makemkvcon and parses its robot-mode output.
//
// The package deliberately has two levels. The Driver runs processes and owns
// nothing else. The pure helpers on domain.DiscInfo (IndexMap, selection rule
// building) hold the logic that is easy to get wrong and cheap to test.
package makemkv

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/execx"
	"hanstheripper/internal/selection"
	"hanstheripper/internal/stub"
	"hanstheripper/internal/tool"
)

// Driver is the MakeMKV command-line tool.
type Driver interface {
	// IsReady reports whether the makemkvcon executable can be used.
	IsReady() error

	// Version reports the version of the makemkvcon executable.
	Version(ctx context.Context) (string, error)

	// Info runs `makemkvcon -r info` and returns the parsed title and stream
	// list. The title indices in the result are valid only for this run.
	//
	// log receives the raw robot-mode output; it may be nil. The raw output is
	// what makes a failed or surprising analysis explainable later, so the
	// caller should pass a file when it has one.
	Info(ctx context.Context, dev string, log io.Writer) (domain.DiscInfo, error)

	// Rip runs `makemkvcon -r mkv` for one title and returns the file it
	// produced. OutDir belongs to this title alone, so the driver does not
	// have to guess which of several new files is the result.
	Rip(ctx context.Context, req RipRequest) (RipResult, error)
}

// RipRequest describes one title rip.
type RipRequest struct {
	Dev string
	// TitleIndex comes from an info run that was made for this disc and this
	// process lifetime. It is resolved by source file name, never stored.
	TitleIndex int
	// SourceFileName is recorded so that a rip can be verified against the
	// title it was supposed to produce.
	SourceFileName string
	OutDir         string
	// Log receives the raw robot-mode output. It may be nil.
	Log io.Writer
	// Progress may be nil.
	Progress func(domain.Progress)
}

// RipResult is the outcome of one successful rip.
type RipResult struct {
	Path      string
	SizeBytes int64
}

// Options is the configuration the driver needs.
type Options struct {
	// Binary is the makemkvcon executable.
	Binary string
	// Home is the directory passed to the process as HOME. It holds the
	// settings.conf that carries the stream selection rule.
	Home string
}

// New returns a Driver that runs opts.Binary. Construction cannot fail;
// IsReady reports whether the binary can be used.
func New(runner execx.Runner, opts Options) Driver {
	return &driver{runner: runner, opts: opts}
}

type driver struct {
	runner execx.Runner
	opts   Options
}

var _ Driver = (*driver)(nil)

func (d *driver) IsReady() error {
	return tool.Ready("makemkvcon", d.opts.Binary)
}

// versionPattern finds the version line that makemkvcon prints in robot mode.
// The tool has no version flag, so Version runs an info command without a
// source and reads the version from its start-up message.
var versionPattern = regexp.MustCompile(`MakeMKV v[0-9][^"\r\n]*`)

func (d *driver) Version(ctx context.Context) (string, error) {
	bin, err := tool.Open("makemkvcon", d.opts.Binary)
	if err != nil {
		return "", err
	}
	output, err := bin.Output(ctx, "-r", "info")
	if version := parseVersion(string(output)); version != "" {
		return version, nil
	}
	if err != nil {
		return "", err
	}
	return "", fmt.Errorf("makemkvcon: %s reported no version", d.opts.Binary)
}

func parseVersion(output string) string {
	match := versionPattern.FindString(output)
	if match == "" {
		return ""
	}
	return strings.TrimSpace(strings.TrimSuffix(match, " started"))
}

// Info implements Driver. --minlength=0 is passed because MakeMKV's own
// default would silently drop short titles before the pipeline can decide
// about them.
func (d *driver) Info(ctx context.Context, dev string, log io.Writer) (domain.DiscInfo, error) {
	bin, err := tool.Open("makemkvcon", d.opts.Binary)
	if err != nil {
		return domain.DiscInfo{}, fmt.Errorf("makemkv: info %s: %w", dev, err)
	}

	var lines []string
	exit, err := d.runner.Run(ctx, execx.Cmd{
		Path: bin.Path,
		Args: []string{"-r", "--minlength=0", "info", "dev:" + dev},
		Env:  homeEnv(d.opts.Home),
	}, execx.SinkFunc{
		OnStdout: func(line []byte) {
			lines = append(lines, string(line))
			if log != nil {
				log.Write(line)
				log.Write([]byte("\n"))
			}
		},
		OnStderr: func(line []byte) {
			if log != nil {
				log.Write(line)
				log.Write([]byte("\n"))
			}
		},
	})
	if err != nil {
		return domain.DiscInfo{}, fmt.Errorf("makemkv: info %s: %w", dev, err)
	}
	if exit.Code != 0 {
		return domain.DiscInfo{}, fmt.Errorf("makemkv: info %s: makemkvcon exited with status %d", dev, exit.Code)
	}

	info, err := ParseInfo(lines)
	if err != nil {
		return domain.DiscInfo{}, fmt.Errorf("makemkv: info %s: %w", dev, err)
	}
	return info, nil
}

// homeEnv points the process at the MakeMKV data directory. Without it,
// MakeMKV writes its settings and its disc cache into the operator's home
// directory, which a service account does not have.
func homeEnv(home string) []string {
	if home == "" {
		return nil
	}
	return []string{"HOME=" + home}
}

func (d *driver) Rip(ctx context.Context, req RipRequest) (RipResult, error) {
	return RipResult{}, fmt.Errorf("makemkv: rip %s title %d: %w", req.Dev, req.TitleIndex, stub.ErrNotImplemented)
}

// SelectionRule builds the app_DefaultSelectionString value that is written
// into settings.conf. It always keeps untagged tracks and forced subtitles.
//
// The decision what the rule keeps lives in the selection package, together
// with the per-track answer the interface shows, so that the string and the
// answer cannot drift apart.
func SelectionRule(audioLangs, subtitleLangs []string) (string, error) {
	if len(audioLangs) == 0 {
		return "", fmt.Errorf("makemkv: build selection rule: no audio languages are configured")
	}
	return selection.New(audioLangs, subtitleLangs).String(), nil
}

// WriteSettings writes settings.conf into opts.Home with the given selection
// rule.
func WriteSettings(opts Options, rule string) error {
	return fmt.Errorf("makemkv: write settings.conf: %w", stub.ErrNotImplemented)
}
