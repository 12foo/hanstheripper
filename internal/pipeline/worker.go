package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// Worker is one independent loop. A worker claims work from the database,
// finishes it, and asks again. Workers never call each other.
//
// A worker that starts a unit of work calls app.beginWork first and defers
// app.endWork. That reservation is what makes Reload wait until no rip,
// encode, or publish is in progress.
type Worker interface {
	Name() string
	Run(ctx context.Context) error
}

// idle blocks until ctx ends. Stub workers use it while their claim loop is
// not implemented, so that the server can start and the shape of the
// application can be exercised.
func idle(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// encodedPath is where the encode stage writes the file of one title, and
// where the publisher finds it again. The path is derived from the disc and
// the title id rather than stored, so a restart needs no extra state.
func encodedPath(stagingDir, discID string, titleID int64) string {
	return filepath.Join(stagingDir, discID, "out", strconv.FormatInt(titleID, 10)+".mkv")
}

// recordLogError appends a failure reason to a stage log. A tool's own output
// is already in the log; this makes the log explain a failure that this
// process decided on, such as a verification mismatch, so the path stored on
// the row leads to the reason.
func recordLogError(logPath string, cause error) {
	if logPath == "" {
		return
	}
	file, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer file.Close()
	fmt.Fprintf(file, "error: %s\n", cause)
}
