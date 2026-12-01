package execx

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRunDeliversLinesAndExitCode(t *testing.T) {
	var stdout, stderr []string
	exit, err := ExecRunner{}.Run(context.Background(), Cmd{
		Path: "/bin/sh",
		Args: []string{"-c", "echo one; echo two; echo broke >&2; exit 3"},
	}, SinkFunc{
		OnStdout: func(line []byte) { stdout = append(stdout, string(line)) },
		OnStderr: func(line []byte) { stderr = append(stderr, string(line)) },
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if exit.Code != 3 {
		t.Fatalf("exit code = %d, want 3", exit.Code)
	}
	if len(stdout) != 2 || stdout[0] != "one" || stdout[1] != "two" {
		t.Fatalf("stdout = %q", stdout)
	}
	if len(stderr) != 1 || stderr[0] != "broke" {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestRunPassesEnvironment(t *testing.T) {
	var seen []string
	_, err := ExecRunner{}.Run(context.Background(), Cmd{
		Path: "/bin/sh",
		Args: []string{"-c", `echo "$MARKER"`},
		Env:  []string{"MARKER=from-the-caller"},
	}, SinkFunc{OnStdout: func(line []byte) { seen = append(seen, string(line)) }})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(seen) != 1 || seen[0] != "from-the-caller" {
		t.Fatalf("stdout = %q", seen)
	}
}

func TestRunEndsWhenTheContextDoes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := ExecRunner{}.Run(ctx, Cmd{
		Path: "/bin/sh",
		Args: []string{"-c", "sleep 30"},
	}, nil)
	if err == nil {
		t.Fatal("Run reported success for a killed process")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("the process was not killed with its group: %v", elapsed)
	}
}

func TestRunReportsMissingBinary(t *testing.T) {
	_, err := ExecRunner{}.Run(context.Background(), Cmd{Path: "/nonexistent/command"}, nil)
	if err == nil {
		t.Fatal("Run accepted a path that does not exist")
	}
	if !strings.Contains(err.Error(), "/nonexistent/command") {
		t.Fatalf("error does not name the command: %v", err)
	}
}
