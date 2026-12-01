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
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/stub"

	// The pure-Go SQLite driver, as the design requires: the server is one
	// binary and must not depend on a C toolchain at build time or on a
	// matching system SQLite at run time.
	_ "modernc.org/sqlite"
)

// schema is the database layout. It is applied at every start; the
// statements are written so that applying them twice is harmless.
//
// The titles table has two extra columns compared with the first draft of the
// design: info_json keeps the MakeMKV report for a title (tracks, segment map,
// chapter count), so that the interface can show what a disc contains and
// which streams would be ripped without reading a log file. streams_json keeps
// its meaning: the ffprobe result of the ripped file.
const schema = `
CREATE TABLE IF NOT EXISTS discs (
    id               TEXT PRIMARY KEY,
    format           TEXT NOT NULL,
    label            TEXT,
    state            TEXT NOT NULL,
    state_reason     TEXT,
    kind             TEXT,
    title            TEXT,
    year             INTEGER,
    tmdb_id          INTEGER,
    tmdb_json        TEXT,
    show_id          INTEGER REFERENCES shows(id),
    season           INTEGER,
    selection_rule   TEXT,
    last_seen_at     TEXT,
    analyze_attempt  INTEGER NOT NULL DEFAULT 0,
    analyze_error    TEXT,
    analyze_log_path TEXT,
    notes            TEXT,
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS shows (
    id      INTEGER PRIMARY KEY,
    name    TEXT NOT NULL,
    year    INTEGER,
    tmdb_id INTEGER UNIQUE
);

CREATE TABLE IF NOT EXISTS seasons (
    id            INTEGER PRIMARY KEY,
    show_id       INTEGER NOT NULL REFERENCES shows(id),
    season        INTEGER NOT NULL,
    episodes_json TEXT NOT NULL,
    fetched_at    TEXT NOT NULL,
    UNIQUE(show_id, season)
);

CREATE TABLE IF NOT EXISTS titles (
    id               INTEGER PRIMARY KEY,
    disc_id          TEXT NOT NULL REFERENCES discs(id),
    source_file_name TEXT NOT NULL,
    duration_ms      INTEGER NOT NULL,
    size_bytes       INTEGER,
    role             TEXT NOT NULL,
    episode          INTEGER,
    episode_title    TEXT,
    info_json        TEXT,
    config_json      TEXT,
    rip_state        TEXT NOT NULL,
    rip_attempt      INTEGER NOT NULL DEFAULT 0,
    rip_error        TEXT,
    rip_log_path     TEXT,
    rip_path         TEXT,
    streams_json     TEXT,
    pub_state        TEXT NOT NULL,
    pub_attempt      INTEGER NOT NULL DEFAULT 0,
    pub_error        TEXT,
    pub_log_path     TEXT,
    out_path         TEXT,
    published_path   TEXT,
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS titles_out_path
    ON titles(disc_id, out_path) WHERE out_path IS NOT NULL;
`

// DB is the open database.
type DB struct {
	path string
	sql  *sql.DB
}

// Open opens the database and applies the schema. The file and its directory
// are created when they do not exist.
//
// SQLite runs in WAL mode with a busy timeout, and the pool holds one
// connection: the server's writes are small and serialized anyway, and a
// single connection makes a claim and the update it depends on impossible to
// interleave.
func Open(path string) (*DB, error) {
	if path == "" {
		return nil, fmt.Errorf("store: database path must not be empty")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("store: create %s: %w", dir, err)
		}
	}

	dsn := "file:" + path +
		"?_pragma=busy_timeout(5000)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=foreign_keys(1)"

	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	conn.SetMaxOpenConns(1)

	if err := conn.Ping(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	if _, err := conn.Exec(schema); err != nil {
		conn.Close()
		return nil, fmt.Errorf("store: apply schema: %w", err)
	}
	return &DB{path: path, sql: conn}, nil
}

// Path returns the database file path.
func (db *DB) Path() string { return db.path }

// Close releases the database.
func (db *DB) Close() error { return db.sql.Close() }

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
	_, err := db.sql.ExecContext(ctx,
		`UPDATE discs SET state = ?, state_reason = ?, updated_at = ? WHERE id = ?`,
		string(state), nullableString(string(reason)), now(), discID)
	if err != nil {
		return fmt.Errorf("store: set state of disc %s: %w", discID, err)
	}
	return nil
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

var errNotFound = errors.New("not found")
