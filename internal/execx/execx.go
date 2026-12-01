// Package execx runs external processes.
//
// It exists so that the drivers can be tested without the real makemkvcon,
// ffmpeg, or ffprobe: a test supplies a Runner that replays recorded output.
// The real implementation owns the parts that are easy to get wrong: a
// timeout carried by the context, a separate process group that is killed as
// a whole, and line-oriented delivery of stdout and stderr.
package execx

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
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
//
// The process group matters for the pipeline: a scratched disc can make
// makemkvcon hang in a helper process, and killing only the parent would
// leave the helper running with the drive open.
type ExecRunner struct{}

var _ Runner = ExecRunner{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, cmd Cmd, sink Sink) (Exit, error) {
	if cmd.Path == "" {
		return Exit{}, errors.New("execx: command path is empty")
	}
	if sink == nil {
		sink = SinkFunc{}
	}

	process := exec.CommandContext(ctx, cmd.Path, cmd.Args...)
	process.Env = append(os.Environ(), cmd.Env...)
	process.Dir = cmd.Dir
	// A new process group makes the whole tree killable at once.
	process.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	process.Cancel = func() error {
		if process.Process == nil {
			return nil
		}
		return syscall.Kill(-process.Process.Pid, syscall.SIGKILL)
	}
	// Wait must not block on a grandchild that kept a pipe open after the
	// group was killed.
	process.WaitDelay = 5 * time.Second

	stdout, err := process.StdoutPipe()
	if err != nil {
		return Exit{}, fmt.Errorf("execx: %s: stdout: %w", cmd.Path, err)
	}
	stderr, err := process.StderrPipe()
	if err != nil {
		return Exit{}, fmt.Errorf("execx: %s: stderr: %w", cmd.Path, err)
	}

	if err := process.Start(); err != nil {
		return Exit{}, fmt.Errorf("execx: %s: %w", cmd.Path, err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		streamLines(stdout, sink.Stdout)
	}()
	go func() {
		defer wg.Done()
		streamLines(stderr, sink.Stderr)
	}()

	// The pipes are drained before Wait is called, which is what the
	// os/exec documentation requires for StdoutPipe and StderrPipe.
	wg.Wait()
	waitErr := process.Wait()

	if ctxErr := ctx.Err(); ctxErr != nil {
		return Exit{Code: -1}, fmt.Errorf("execx: %s: %w", cmd.Path, ctxErr)
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return Exit{Code: exitErr.ExitCode()}, nil
		}
		return Exit{}, fmt.Errorf("execx: %s: %w", cmd.Path, waitErr)
	}
	return Exit{Code: 0}, nil
}

// streamLines delivers one line at a time until the reader ends. A line that
// does not end in a newline before EOF is still delivered, so a tool that
// dies in the middle of a line does not lose its last words.
func streamLines(r io.Reader, deliver func([]byte)) {
	reader := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			deliver(bytes.TrimRight(line, "\r\n"))
		}
		if err != nil {
			return
		}
	}
}
