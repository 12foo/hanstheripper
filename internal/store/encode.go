package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"hanstheripper/internal/domain"
)

// PubAttemptLimit is how many times one half of the publish state machine is
// tried before the title is marked failed. The encode and the publish stage
// share the pub_attempt column, so SetEncoded resets it when the encode
// succeeds: a title that needed a retry to encode still gets three tries to
// reach the library.
const PubAttemptLimit = 3

// ClaimEncode claims the oldest title whose rip is finished and whose publish
// state is pending. It returns nil, nil when there is nothing to claim.
//
// The claim is one conditional update, which both takes the row and records
// the attempt. The number of affected rows decides whether the caller won.
func (db *DB) ClaimEncode(ctx context.Context) (*domain.Title, error) {
	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: claim encode: %w", err)
	}
	defer tx.Rollback()

	var id int64
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM titles
		WHERE rip_state = 'ripped' AND pub_state = 'pending'
		ORDER BY id LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: claim encode: %w", err)
	}

	result, err := tx.ExecContext(ctx, `
		UPDATE titles SET pub_state = 'encoding', pub_attempt = pub_attempt + 1, updated_at = ?
		WHERE id = ? AND pub_state = 'pending'`,
		now(), id)
	if err != nil {
		return nil, fmt.Errorf("store: claim encode: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("store: claim encode: %w", err)
	}
	if affected != 1 {
		// Another claim took the row between the select and the update.
		return nil, nil
	}

	title, err := titleByID(ctx, tx, id)
	if err != nil {
		return nil, fmt.Errorf("store: claim encode: %w", err)
	}
	if err := recomputeDiscState(ctx, tx, title.DiscID); err != nil {
		return nil, fmt.Errorf("store: claim encode: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: claim encode: %w", err)
	}
	return &title, nil
}

// SetPubLog records where the raw output of an encode or a publish is
// written. It is called before the process starts, so a failed or killed job
// still has a log for the operator to read.
func (db *DB) SetPubLog(ctx context.Context, titleID int64, logPath string) error {
	result, err := db.sql.ExecContext(ctx, `
		UPDATE titles SET pub_log_path = ?, updated_at = ? WHERE id = ?`,
		nullableString(logPath), now(), titleID)
	if err != nil {
		return fmt.Errorf("store: set publish log of title %d: %w", titleID, err)
	}
	return requireOneTitle(result, titleID)
}

// SetEncoded records a finished encode. The encoded file itself is found
// from the staging layout, which is why no column holds its path: the
// publisher derives it from the disc and the title id. The stream list keeps
// describing the ripped file, because that is what an encode reads from.
//
// The attempt counter is reset here, because the counter is shared by the
// encode and the publish stage and each half is allowed three attempts of its
// own.
func (db *DB) SetEncoded(ctx context.Context, titleID int64) error {
	return db.updatePub(ctx, titleID, func(tx *sql.Tx, timestamp string) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE titles SET
				pub_state = 'encoded', pub_attempt = 0,
				pub_error = NULL, updated_at = ?
			WHERE id = ?`,
			timestamp, titleID)
		if err != nil {
			return fmt.Errorf("store: set encoded title %d: %w", titleID, err)
		}
		return nil
	})
}

// RetryEncode puts a failed encode back to pending with a fresh set of
// attempts. The stream list still describes the ripped file, so the encode
// can run again without ripping it first.
func (db *DB) RetryEncode(ctx context.Context, titleID int64) error {
	return db.updatePub(ctx, titleID, func(tx *sql.Tx, timestamp string) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE titles SET
				pub_state = 'pending', pub_attempt = 0,
				pub_error = NULL, pub_log_path = NULL, updated_at = ?
			WHERE id = ?`,
			timestamp, titleID)
		if err != nil {
			return fmt.Errorf("store: retry encode of title %d: %w", titleID, err)
		}
		return nil
	})
}

// SetEncodeFailed records a failed encode and the log that explains it. It is
// used once the attempts are used up; a failure that is retried goes through
// ResetEncode instead.
func (db *DB) SetEncodeFailed(ctx context.Context, titleID int64, message, logPath string) error {
	return db.updatePub(ctx, titleID, func(tx *sql.Tx, timestamp string) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE titles SET
				pub_state = 'failed', pub_error = ?, pub_log_path = ?,
				updated_at = ?
			WHERE id = ?`,
			nullableString(message), nullableString(logPath), timestamp, titleID)
		if err != nil {
			return fmt.Errorf("store: set encode failed title %d: %w", titleID, err)
		}
		return nil
	})
}

// ResetEncode puts a title back into the pending publish state after a
// failure that will be retried. The attempt counter is not touched; it was
// incremented when the row was claimed, which is what makes the limit apply
// across a restart.
func (db *DB) ResetEncode(ctx context.Context, titleID int64, message, logPath string) error {
	return db.updatePub(ctx, titleID, func(tx *sql.Tx, timestamp string) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE titles SET
				pub_state = 'pending', pub_error = ?, pub_log_path = ?,
				updated_at = ?
			WHERE id = ?`,
			nullableString(message), nullableString(logPath), timestamp, titleID)
		if err != nil {
			return fmt.Errorf("store: reset encode of title %d: %w", titleID, err)
		}
		return nil
	})
}

// updatePub runs an update for one title and recomputes the disc state in the
// same transaction.
func (db *DB) updatePub(ctx context.Context, titleID int64, update func(*sql.Tx, string) error) error {
	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: update publish state of title %d: %w", titleID, err)
	}
	defer tx.Rollback()

	var discID string
	err = tx.QueryRowContext(ctx, `SELECT disc_id FROM titles WHERE id = ?`, titleID).Scan(&discID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: title %d: %w", titleID, errNotFound)
	}
	if err != nil {
		return fmt.Errorf("store: update publish state of title %d: %w", titleID, err)
	}

	timestamp := now()
	if err := update(tx, timestamp); err != nil {
		return err
	}
	if err := recomputeDiscState(ctx, tx, discID); err != nil {
		return fmt.Errorf("store: update publish state of title %d: %w", titleID, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: update publish state of title %d: %w", titleID, err)
	}
	return nil
}
