// Package store is the SQLite database.
//
// The database is not only persistence, it is the scheduler. Every work item
// is selected by a conditional UPDATE that both claims the row and records
// the attempt, and the number of affected rows tells the caller whether it
// won. That is the entire concurrency control; there is no queue table, no
// job table, and no in-memory handoff between stages.
//
// Consequence for testing: the claims are tested against a real temporary
// database, not a mock. A mocked store would hide exactly the bugs this
// design is trying to avoid.
package store

import (
	"context"
	"fmt"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/stub"
)

// DB is the open database. A future implementation opens it in WAL mode with
// a busy timeout, uses one connection for writes, and runs migrations from an
// embedded schema.
type DB struct {
	path string
}

// Open opens the database and applies the schema. It is not implemented yet
// and returns without touching the filesystem so that the server can start
// with a skeleton pipeline.
func Open(path string) (*DB, error) {
	if path == "" {
		return nil, fmt.Errorf("store: database path must not be empty")
	}
	return &DB{path: path}, nil
}

// Path returns the database file path.
func (db *DB) Path() string { return db.path }

// Close releases the database.
func (db *DB) Close() error { return nil }

// RecoveryReport says what startup recovery did.
type RecoveryReport struct {
	// RipsReset counts titles that were left in state ripping and were put
	// back to pending.
	RipsReset int
	// EncodesReset counts titles that were left in state encoding and were
	// put back to pending.
	EncodesReset int
	// PublishesResumed counts titles that were left in state publishing.
	// They are not reset blindly: the publish stage checks whether the
	// rename already happened and resumes from the right step.
	PublishesResumed int
}

// ClaimRip claims the oldest pending title of discID that has a non-ignore
// role. It returns nil, nil when there is nothing to claim.
func (db *DB) ClaimRip(ctx context.Context, discID string) (*domain.Title, error) {
	return nil, notImplemented("claim rip")
}

// ClaimEncode claims the oldest title whose rip is finished and whose publish
// state is pending.
func (db *DB) ClaimEncode(ctx context.Context) (*domain.Title, error) {
	return nil, notImplemented("claim encode")
}

// ClaimPublish claims the oldest title whose encode is finished and whose
// publish state is pending.
func (db *DB) ClaimPublish(ctx context.Context) (*domain.Title, error) {
	return nil, notImplemented("claim publish")
}

// SetRipped records a finished rip and the ffprobe result that verified it.
func (db *DB) SetRipped(ctx context.Context, titleID int64, path string, media domain.Media) error {
	return notImplemented("set ripped")
}

// SetRipFailed records a failed rip and the log that explains it.
func (db *DB) SetRipFailed(ctx context.Context, titleID int64, message, logPath string) error {
	return notImplemented("set rip failed")
}

// SetEncoded records a finished encode and the ffprobe result that verified
// it.
func (db *DB) SetEncoded(ctx context.Context, titleID int64, path string, media domain.Media) error {
	return notImplemented("set encoded")
}

// SetEncodeFailed records a failed encode and the log that explains it.
func (db *DB) SetEncodeFailed(ctx context.Context, titleID int64, message, logPath string) error {
	return notImplemented("set encode failed")
}

// SetPublished records a published file.
func (db *DB) SetPublished(ctx context.Context, titleID int64, publishedPath string) error {
	return notImplemented("set published")
}

// SetPublishFailed records a failed publish and the log that explains it.
func (db *DB) SetPublishFailed(ctx context.Context, titleID int64, message, logPath string) error {
	return notImplemented("set publish failed")
}

// SetDiscState stores the derived disc state and the reason for needing
// information. The single function that changes a title state calls it in the
// same transaction, so the stored disc state cannot diverge.
func (db *DB) SetDiscState(ctx context.Context, discID string, state domain.DiscState, reason domain.NeedsReason) error {
	return notImplemented("set disc state")
}

// Disc returns one disc.
func (db *DB) Disc(ctx context.Context, id string) (*domain.Disc, error) {
	return nil, notImplemented("get disc")
}

// Titles returns the titles of a disc in a stable order.
func (db *DB) Titles(ctx context.Context, discID string) ([]domain.Title, error) {
	return nil, notImplemented("list titles")
}

// ListDiscs returns discs, optionally filtered by state.
func (db *DB) ListDiscs(ctx context.Context, state domain.DiscState) ([]domain.Disc, error) {
	return nil, notImplemented("list discs")
}

// RecoverInFlight puts rows that were left in a running state by a shutdown
// or a crash back into a claimable state. It runs once at startup, before any
// worker starts.
func (db *DB) RecoverInFlight(ctx context.Context) (RecoveryReport, error) {
	return RecoveryReport{}, notImplemented("recover in-flight work")
}

func notImplemented(what string) error {
	return fmt.Errorf("store: %s: %w", what, stub.ErrNotImplemented)
}
