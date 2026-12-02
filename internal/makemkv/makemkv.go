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
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/execx"
	"hanstheripper/internal/selection"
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
	// Duration is the length MakeMKV reported for the title. It is used to
	// turn MakeMKV's unitless progress reports into a duration.
	Duration time.Duration
	OutDir   string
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
	if runner == nil {
		runner = execx.ExecRunner{}
	}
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
	var keyMessage string
	var stderrTail []string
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
			if message, ok := keyProblemMessage(string(line)); ok && keyMessage == "" {
				keyMessage = message
			}
		},
		OnStderr: func(line []byte) {
			stderrTail = appendStderrTail(stderrTail, string(line), stderrDetailLines)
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
		if keyMessage != "" {
			return domain.DiscInfo{}, fmt.Errorf("%w: %s", ErrKeyRejected, keyMessage)
		}
		if detail := strings.Join(stderrTail, "; "); detail != "" {
			return domain.DiscInfo{}, fmt.Errorf("makemkv: info %s: makemkvcon exited with status %d: %s",
				dev, exit.Code, detail)
		}
		return domain.DiscInfo{}, fmt.Errorf("makemkv: info %s: makemkvcon exited with status %d", dev, exit.Code)
	}

	info, err := ParseInfo(lines)
	if err != nil {
		return domain.DiscInfo{}, fmt.Errorf("makemkv: info %s: %w", dev, err)
	}
	if keyMessage != "" && len(info.Titles) == 0 {
		// MakeMKV sometimes exits successfully while refusing to open the
		// disc because the key is no longer valid. A title list with no titles
		// and a key message is that case.
		return domain.DiscInfo{}, fmt.Errorf("%w: %s", ErrKeyRejected, keyMessage)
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
	if req.Dev == "" {
		return RipResult{}, fmt.Errorf("makemkv: rip: no device")
	}
	if req.OutDir == "" {
		return RipResult{}, fmt.Errorf("makemkv: rip %s title %d: no output directory", req.Dev, req.TitleIndex)
	}
	bin, err := tool.Open("makemkvcon", d.opts.Binary)
	if err != nil {
		return RipResult{}, fmt.Errorf("makemkv: rip %s title %d: %w", req.Dev, req.TitleIndex, err)
	}
	if err := os.MkdirAll(req.OutDir, 0o755); err != nil {
		return RipResult{}, fmt.Errorf("makemkv: rip %s title %d: %w", req.Dev, req.TitleIndex, err)
	}

	logf := func(line []byte) {
		if req.Log == nil {
			return
		}
		req.Log.Write(line)
		req.Log.Write([]byte("\n"))
	}

	var keyMessage string
	var stderrTail []string
	exit, err := d.runner.Run(ctx, execx.Cmd{
		Path: bin.Path,
		Args: []string{
			"-r",
			"--messages=-stdout",
			"--progress=-same",
			"--minlength=0",
			"mkv",
			"dev:" + req.Dev,
			strconv.Itoa(req.TitleIndex),
			req.OutDir,
		},
		Env: homeEnv(d.opts.Home),
	}, execx.SinkFunc{
		OnStdout: func(line []byte) {
			logf(line)
			if message, ok := keyProblemMessage(string(line)); ok && keyMessage == "" {
				keyMessage = message
			}
			if req.Progress == nil {
				return
			}
			if progress, ok := parseRipProgress(string(line), req.Duration); ok {
				req.Progress(progress)
			}
		},
		OnStderr: func(line []byte) {
			stderrTail = appendStderrTail(stderrTail, string(line), stderrDetailLines)
			logf(line)
		},
	})
	if err != nil {
		return RipResult{}, fmt.Errorf("makemkv: rip %s title %d: %w", req.Dev, req.TitleIndex, err)
	}
	if exit.Code != 0 {
		if keyMessage != "" {
			return RipResult{}, fmt.Errorf("%w: %s", ErrKeyRejected, keyMessage)
		}
		if detail := strings.Join(stderrTail, "; "); detail != "" {
			return RipResult{}, fmt.Errorf("makemkv: rip %s title %d: makemkvcon exited with status %d: %s",
				req.Dev, req.TitleIndex, exit.Code, detail)
		}
		return RipResult{}, fmt.Errorf("makemkv: rip %s title %d: makemkvcon exited with status %d",
			req.Dev, req.TitleIndex, exit.Code)
	}

	path, err := findRipOutput(req.OutDir)
	if err != nil {
		if keyMessage != "" {
			return RipResult{}, fmt.Errorf("%w: %s", ErrKeyRejected, keyMessage)
		}
		return RipResult{}, fmt.Errorf("makemkv: rip %s title %d: %w", req.Dev, req.TitleIndex, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return RipResult{}, fmt.Errorf("makemkv: rip %s title %d: %w", req.Dev, req.TitleIndex, err)
	}
	return RipResult{Path: path, SizeBytes: info.Size()}, nil
}

// stderrDetailLines is how many stderr lines are kept for the error message.
// A failing makemkvcon explains itself in the last few lines; the whole log
// would make the message unreadable in the interface.
const stderrDetailLines = 10

func appendStderrTail(tail []string, line string, limit int) []string {
	tail = append(tail, line)
	if len(tail) > limit {
		tail = tail[len(tail)-limit:]
	}
	return tail
}

// parseRipProgress turns one PRGV record into a progress report. MakeMKV
// reports current and total progress against a maximum; the total is the
// overall progress and is the value the interface shows. The record has no
// unit of time, so the fraction is scaled to the title duration MakeMKV
// reported for the title.
func parseRipProgress(line string, duration time.Duration) (domain.Progress, bool) {
	if !strings.HasPrefix(line, "PRGV:") || duration <= 0 {
		return domain.Progress{}, false
	}
	fields := strings.Split(strings.TrimPrefix(line, "PRGV:"), ",")
	if len(fields) < 3 {
		return domain.Progress{}, false
	}
	total, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return domain.Progress{}, false
	}
	maximum, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || maximum <= 0 {
		return domain.Progress{}, false
	}

	fraction := float64(total) / float64(maximum)
	if fraction < 0 {
		fraction = 0
	}
	if fraction > 1 {
		fraction = 1
	}
	return domain.Progress{
		Done:  time.Duration(fraction * float64(duration)),
		Total: duration,
	}, true
}

// findRipOutput returns the one MKV file that MakeMKV wrote into the title's
// own directory. The directory belongs to one title, so a second file is a
// sign that something other than a normal rip happened.
func findRipOutput(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	var found []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".mkv") {
			continue
		}
		found = append(found, filepath.Join(dir, entry.Name()))
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("makemkvcon wrote no MKV file into %s", dir)
	case 1:
		return found[0], nil
	default:
		return "", fmt.Errorf("makemkvcon wrote %d MKV files into %s", len(found), dir)
	}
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
