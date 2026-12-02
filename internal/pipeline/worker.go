package pipeline

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/event"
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

// progressReporter throttles progress events to one per second, as the design
// requires. Progress is a hint; the title row is the truth.
func progressReporter(bus event.Bus, stage domain.Stage, discID string, titleID int64) func(domain.Progress) {
	var last time.Time
	return func(progress domain.Progress) {
		at := time.Now()
		if !last.IsZero() && at.Sub(last) < time.Second {
			return
		}
		last = at
		bus.Publish(event.Event{
			Type:     event.Progress,
			DiscID:   discID,
			TitleID:  titleID,
			Stage:    stage,
			Progress: &progress,
			At:       at,
		})
	}
}

// absDiff returns the distance between two durations, so that a comparison
// does not care which of them is the longer one.
func absDiff(a, b time.Duration) time.Duration {
	if a > b {
		return a - b
	}
	return b - a
}

// encodedPath is where the encode stage writes the file of one title, and
// where the publisher finds it again. The path is derived from the disc and
// the title id rather than stored, so a restart needs no extra state.
func encodedPath(stagingDir, discID string, titleID int64) string {
	return filepath.Join(stagingDir, discID, "out", strconv.FormatInt(titleID, 10)+".mkv")
}

// discStagingDir returns the staging directory of one disc. An empty staging
// directory or a disc id that is not exactly one path component is refused,
// because RemoveAll on a joined path could otherwise reach outside the
// staging area.
func discStagingDir(stagingRoot, discID string) (string, error) {
	if stagingRoot == "" {
		return "", errors.New("the staging directory is not configured")
	}
	if discID == "" || filepath.Base(discID) != discID {
		return "", fmt.Errorf("the disc id %q is not a path component", discID)
	}
	return filepath.Join(stagingRoot, discID), nil
}

// removeStagingDir removes the working files of one disc. A directory that is
// already gone is not an error.
func removeStagingDir(stagingRoot, discID string) error {
	dir, err := discStagingDir(stagingRoot, discID)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

// discIDName reports whether name has the shape of a disc id. The analyzer
// names every staging directory after the identity hash, so this is what
// keeps the orphan sweep from touching unrelated directories when staging_dir
// points somewhere that also holds other content.
func discIDName(name string) bool {
	if len(name) != 64 {
		return false
	}
	decoded, err := hex.DecodeString(name)
	if err != nil {
		return false
	}
	return hex.EncodeToString(decoded) == name
}

// sweepOrphanedStaging removes staging directories that no disc row refers to.
// It runs at startup before the workers start, which is the only time a new
// directory cannot be in the middle of being written by a scan.
//
// The cases it covers are an analysis that failed before the disc was stored,
// a crash between deleting a disc row and removing its directory, and a
// cleanup that could not remove a directory after its row was gone.
func (a *App) sweepOrphanedStaging(ctx context.Context) {
	if a.deps.Store == nil {
		return
	}
	stagingDir := a.Config().StagingDir
	if stagingDir == "" {
		return
	}

	entries, err := os.ReadDir(stagingDir)
	if err != nil {
		if !os.IsNotExist(err) {
			a.log.Warn("could not inspect the staging directory for orphans",
				"dir", stagingDir, "error", err)
		}
		return
	}
	discs, err := a.deps.Store.ListDiscs(ctx, "")
	if err != nil {
		// Without the list of discs, every directory would look orphaned.
		a.log.Warn("could not list the discs for the staging sweep", "error", err)
		return
	}

	known := make(map[string]struct{}, len(discs))
	for _, disc := range discs {
		known[disc.ID] = struct{}{}
	}

	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !discIDName(name) {
			continue
		}
		if _, ok := known[name]; ok {
			continue
		}
		dir, err := discStagingDir(stagingDir, name)
		if err != nil {
			a.log.Warn("refusing to remove an orphaned staging directory",
				"disc", name, "error", err)
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			a.log.Warn("could not remove an orphaned staging directory",
				"disc", name, "dir", dir, "error", err)
			continue
		}
		a.log.Warn("removed orphaned staging directory", "disc", name, "dir", dir)
	}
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
