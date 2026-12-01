// Package execx runs external processes.
//
// It exists so that the drivers can be tested without the real makemkvcon,
// ffmpeg, or ffprobe: a test supplies a Runner that replays recorded output.
// The real implementation owns the parts that are easy to get wrong: a
// timeout carried by the context, a separate process group that is killed as
// a whole, and line-oriented delivery of stdout and stderr.
package execx

import (
	"context"
	"fmt"

	"hanstheripper/internal/stub"
)

// Cmd describes one process invocation.
type Cmd struct {
	Path string
	Args []string
	// Env is appended to the inherited environment. The MakeMKV driver uses
	// it to point the process at its own configuration directory via HOME.
	Env []string
	Dir string
}

// Exit is the result of a process that ran to completion, regardless of
// whether its exit status was zero.
type Exit struct {
	Code int
}

// Sink receives one line at a time, without the trailing newline. A line may
// be longer than the underlying read buffer; the runner is responsible for
// assembling it before calling the sink.
type Sink interface {
	Stdout(line []byte)
	Stderr(line []byte)
}

// SinkFunc adapts two functions to the Sink interface. A nil function ignores
// that stream.
type SinkFunc struct {
	OnStdout func(line []byte)
	OnStderr func(line []byte)
}

func (f SinkFunc) Stdout(line []byte) {
	if f.OnStdout != nil {
		f.OnStdout(line)
	}
}

func (f SinkFunc) Stderr(line []byte) {
	if f.OnStderr != nil {
		f.OnStderr(line)
	}
}

// Runner runs one process and waits for it. It returns a non-nil error only
// when the process could not be run at all or when ctx ended; a non-zero exit
// status is reported through Exit and is not an error by itself, because the
// drivers decide what a given exit status means.
type Runner interface {
	Run(ctx context.Context, cmd Cmd, sink Sink) (Exit, error)
}

// ExecRunner is the real Runner. It starts the process in its own process
// group and kills the whole group when ctx is done.
type ExecRunner struct{}

var _ Runner = ExecRunner{}

// Run implements Runner. It is not implemented yet.
func (ExecRunner) Run(ctx context.Context, cmd Cmd, sink Sink) (Exit, error) {
	return Exit{}, fmt.Errorf("execx: run %s: %w", cmd.Path, stub.ErrNotImplemented)
}
