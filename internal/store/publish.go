package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"hanstheripper/internal/domain"
)

// ClaimPublish claims the oldest title whose encode is finished. It returns
// nil, nil when there is nothing to claim.
//
// Only titles in state encoded are claimed. A title that a crash left in
// publishing is resumed by the publish stage, not by the loop: the row was
// already claimed and its attempt was already counted.
func (db *DB) ClaimPublish(ctx context.Context) (*domain.Title, error) {
	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: claim publish: %w", err)
	}
	defer tx.Rollback()

	var id int64
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM titles
		WHERE pub_state = 'encoded'
		ORDER BY id LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: claim publish: %w", err)
	}

	result, err := tx.ExecContext(ctx, `
		UPDATE titles SET pub_state = 'publishing', pub_attempt = pub_attempt + 1, updated_at = ?
		WHERE id = ? AND pub_state = 'encoded'`,
		now(), id)
	if err != nil {
		return nil, fmt.Errorf("store: claim publish: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("store: claim publish: %w", err)
	}
	if affected != 1 {
		// Another claim took the row between the select and the update.
		return nil, nil
	}

	title, err := titleByID(ctx, tx, id)
	if err != nil {
		return nil, fmt.Errorf("store: claim publish: %w", err)
	}
	if err := recomputeDiscState(ctx, tx, title.DiscID); err != nil {
		return nil, fmt.Errorf("store: claim publish: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: claim publish: %w", err)
	}
	return &title, nil
}

// Publishing returns the titles that a crash left in the publishing state.
// The publish stage inspects the temporary and destination files for each of
// them before it claims new work.
func (db *DB) Publishing(ctx context.Context) ([]domain.Title, error) {
	rows, err := db.sql.QueryContext(ctx, `
		SELECT `+titleColumns+`
		FROM titles WHERE pub_state = 'publishing' ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("store: publishing titles: %w", err)
	}
	defer rows.Close()

	var titles []domain.Title
	for rows.Next() {
		title, err := scanTitle(rows)
		if err != nil {
			return nil, fmt.Errorf("store: publishing titles: %w", err)
		}
		titles = append(titles, title)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: publishing titles: %w", err)
	}
	return titles, nil
}

// SetPublished records a published file. The disc state is recomputed in the
// same transaction, so the last published title makes the disc done.
func (db *DB) SetPublished(ctx context.Context, titleID int64, publishedPath string) error {
	return db.updateTitle(ctx, titleID, "set published", func(tx *sql.Tx, _ string, timestamp string) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE titles SET
				pub_state = 'published', published_path = ?,
				pub_error = NULL, updated_at = ?
			WHERE id = ?`,
			nullableString(publishedPath), timestamp, titleID)
		if err != nil {
			return fmt.Errorf("store: set published title %d: %w", titleID, err)
		}
		return nil
	})
}

// SetPublishFailed records a failed publish and the log that explains it. It
// is used once the attempts are used up or when retrying cannot help, as with
// a collision.
func (db *DB) SetPublishFailed(ctx context.Context, titleID int64, message, logPath string) error {
	return db.updateTitle(ctx, titleID, "set publish failed", func(tx *sql.Tx, _ string, timestamp string) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE titles SET
				pub_state = 'failed', pub_error = ?, pub_log_path = ?,
				updated_at = ?
			WHERE id = ?`,
			nullableString(message), nullableString(logPath), timestamp, titleID)
		if err != nil {
			return fmt.Errorf("store: set publish failed title %d: %w", titleID, err)
		}
		return nil
	})
}

// RetryPublish puts a failed publish back to encoded with a fresh set of
// attempts, so the publisher copies the file again without encoding it. The
// encoded file must still exist; the caller checks that before choosing this
// transition.
func (db *DB) RetryPublish(ctx context.Context, titleID int64) error {
	return db.updateTitle(ctx, titleID, "retry publish", func(tx *sql.Tx, _ string, timestamp string) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE titles SET
				pub_state = 'encoded', pub_attempt = 0,
				pub_error = NULL, pub_log_path = NULL, updated_at = ?
			WHERE id = ?`,
			timestamp, titleID)
		if err != nil {
			return fmt.Errorf("store: retry publish of title %d: %w", titleID, err)
		}
		return nil
	})
}

// ResetPublish puts a title back into the state the publisher claims from
// after a failure that will be retried, or after an interrupted copy was
// found to be incomplete.
//
// The row goes back to encoded and not to pending: pending belongs to the
// encode stage, and a publish that has to be repeated must not be encoded
// again. The attempt counter is not touched; it was incremented when the row
// was claimed.
func (db *DB) ResetPublish(ctx context.Context, titleID int64, message, logPath string) error {
	return db.updateTitle(ctx, titleID, "reset publish", func(tx *sql.Tx, _ string, timestamp string) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE titles SET
				pub_state = 'encoded', pub_error = ?, pub_log_path = ?,
				updated_at = ?
			WHERE id = ?`,
			nullableString(message), nullableString(logPath), timestamp, titleID)
		if err != nil {
			return fmt.Errorf("store: reset publish of title %d: %w", titleID, err)
		}
		return nil
	})
}
