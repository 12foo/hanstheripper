package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"hanstheripper/internal/domain"
)

// RipAttemptLimit is how many times one title is tried before it is marked
// failed. The count is incremented when the row is claimed, so a title that
// keeps killing the process also ends up failed instead of looping forever.
const RipAttemptLimit = 3

// ClaimRip claims the oldest pending title of discID that has a non-ignore
// role. It returns nil, nil when there is nothing to claim.
//
// The claim is one conditional update, which both takes the row and records
// the attempt. The number of affected rows decides whether the caller won.
func (db *DB) ClaimRip(ctx context.Context, discID string) (*domain.Title, error) {
	if discID == "" {
		return nil, nil
	}

	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: claim rip of %s: %w", discID, err)
	}
	defer tx.Rollback()

	var id int64
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM titles
		WHERE disc_id = ? AND rip_state = 'pending' AND role != 'ignore'
		ORDER BY id LIMIT 1`, discID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: claim rip of %s: %w", discID, err)
	}

	timestamp := now()
	result, err := tx.ExecContext(ctx, `
		UPDATE titles SET rip_state = 'ripping', rip_attempt = rip_attempt + 1, updated_at = ?
		WHERE id = ? AND disc_id = ? AND rip_state = 'pending'`,
		timestamp, id, discID)
	if err != nil {
		return nil, fmt.Errorf("store: claim rip of %s: %w", discID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("store: claim rip of %s: %w", discID, err)
	}
	if affected != 1 {
		// Another claim took the row between the select and the update.
		return nil, nil
	}

	title, err := titleByID(ctx, tx, id)
	if err != nil {
		return nil, fmt.Errorf("store: claim rip of %s: %w", discID, err)
	}
	if err := recomputeDiscState(ctx, tx, discID); err != nil {
		return nil, fmt.Errorf("store: claim rip of %s: %w", discID, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: claim rip of %s: %w", discID, err)
	}
	return &title, nil
}

// SetRipLog records where the raw output of a rip is written. It is called
// before the process starts, so a failed or killed rip still has a log for the
// operator to read.
func (db *DB) SetRipLog(ctx context.Context, titleID int64, logPath string) error {
	result, err := db.sql.ExecContext(ctx, `
		UPDATE titles SET rip_log_path = ?, updated_at = ? WHERE id = ?`,
		nullableString(logPath), now(), titleID)
	if err != nil {
		return fmt.Errorf("store: set rip log of title %d: %w", titleID, err)
	}
	return requireOneTitle(result, titleID)
}

// RetryRip puts a failed rip back to pending with a fresh set of attempts.
// The stored stream list and the recorded path describe the failed file, so
// they are cleared; the rip writes them again when it succeeds.
//
// The publish half is reset as well. A title that is ripped again has no
// encoded file that the publisher could copy, and a publish failure that
// reaches this transition is one whose rip file had to be produced again.
func (db *DB) RetryRip(ctx context.Context, titleID int64) error {
	return db.updateTitle(ctx, titleID, "retry rip", func(tx *sql.Tx, _ string, timestamp string) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE titles SET
				rip_state = 'pending', rip_attempt = 0, rip_error = NULL,
				rip_log_path = NULL, rip_path = NULL, streams_json = NULL,
				pub_state = 'pending', pub_attempt = 0,
				pub_error = NULL, pub_log_path = NULL,
				updated_at = ?
			WHERE id = ?`,
			timestamp, titleID)
		if err != nil {
			return fmt.Errorf("store: retry rip of title %d: %w", titleID, err)
		}
		return nil
	})
}

// SetRipped records a finished rip and the ffprobe result that verified it.
// The disc state is recomputed in the same transaction, so it cannot describe
// a state the titles are not in.
func (db *DB) SetRipped(ctx context.Context, titleID int64, path string, media domain.Media) error {
	return db.updateTitle(ctx, titleID, "set ripped", func(tx *sql.Tx, _ string, timestamp string) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE titles SET
				rip_state = 'ripped', rip_path = ?, streams_json = ?,
				rip_error = NULL, updated_at = ?
			WHERE id = ?`,
			nullableString(path), jsonOrNil(media), timestamp, titleID)
		if err != nil {
			return fmt.Errorf("store: set ripped title %d: %w", titleID, err)
		}
		return nil
	})
}

// SetRipFailed records a failed rip and the log that explains it. It is used
// once the attempts are used up; a failure that is retried goes through
// ResetRip instead.
func (db *DB) SetRipFailed(ctx context.Context, titleID int64, message, logPath string) error {
	return db.updateTitle(ctx, titleID, "set rip failed", func(tx *sql.Tx, _ string, timestamp string) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE titles SET
				rip_state = 'failed', rip_error = ?, rip_log_path = ?,
				rip_path = NULL, streams_json = NULL, updated_at = ?
			WHERE id = ?`,
			nullableString(message), nullableString(logPath), timestamp, titleID)
		if err != nil {
			return fmt.Errorf("store: set rip failed title %d: %w", titleID, err)
		}
		return nil
	})
}

// ResetRip puts a title back into the pending state after a failure that will
// be retried. The attempt counter is not touched; it was incremented when the
// row was claimed, which is what makes the limit apply across a restart.
func (db *DB) ResetRip(ctx context.Context, titleID int64, message, logPath string) error {
	return db.updateTitle(ctx, titleID, "reset rip", func(tx *sql.Tx, _ string, timestamp string) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE titles SET
				rip_state = 'pending', rip_error = ?, rip_log_path = ?,
				rip_path = NULL, streams_json = NULL, updated_at = ?
			WHERE id = ?`,
			nullableString(message), nullableString(logPath), timestamp, titleID)
		if err != nil {
			return fmt.Errorf("store: reset rip of title %d: %w", titleID, err)
		}
		return nil
	})
}

// RipWork reports whether the disc still has a title whose rip is pending or
// running. It is what makes the rip worker wait instead of ejecting.
func (db *DB) RipWork(ctx context.Context, discID string) (bool, error) {
	var count int
	err := db.sql.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM titles
		WHERE disc_id = ? AND role != 'ignore' AND rip_state IN ('pending', 'ripping')`,
		discID).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("store: rip work of %s: %w", discID, err)
	}
	return count > 0, nil
}

// updateTitle runs an update for one title and recomputes the disc state in
// the same transaction. Both title state machines change a row this way, so
// the disc state cannot describe something the titles are not in.
//
// action names the change in the errors it produces, for example "retry rip".
// The callback receives the title's disc and the timestamp to write, so the
// caller does not have to look either up.
func (db *DB) updateTitle(ctx context.Context, titleID int64, action string, update func(*sql.Tx, string, string) error) error {
	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: %s of title %d: %w", action, titleID, err)
	}
	defer tx.Rollback()

	var discID string
	err = tx.QueryRowContext(ctx, `SELECT disc_id FROM titles WHERE id = ?`, titleID).Scan(&discID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: title %d: %w", titleID, errNotFound)
	}
	if err != nil {
		return fmt.Errorf("store: %s of title %d: %w", action, titleID, err)
	}

	timestamp := now()
	if err := update(tx, discID, timestamp); err != nil {
		return err
	}
	if err := recomputeDiscState(ctx, tx, discID); err != nil {
		return fmt.Errorf("store: %s of title %d: %w", action, titleID, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: %s of title %d: %w", action, titleID, err)
	}
	return nil
}

// recomputeDiscState derives the coarse disc state from the title states and
// stores it. It is called by the one function that changes a title state, so
// the column cannot diverge from the rows it describes.
//
// A disc that is waiting for a human, being analyzed, or in error is left
// alone: those states are decided by the stage that set them, not by the rip
// and publish state machines.
func recomputeDiscState(ctx context.Context, tx *sql.Tx, discID string) error {
	var stored string
	err := tx.QueryRowContext(ctx, `SELECT state FROM discs WHERE id = ?`, discID).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("disc %s: %w", discID, errNotFound)
	}
	if err != nil {
		return fmt.Errorf("disc %s: %w", discID, err)
	}

	switch domain.DiscState(stored) {
	case domain.DiscReady, domain.DiscActive, domain.DiscDone:
	default:
		return nil
	}

	var produced, finished, started int
	err = tx.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN role != 'ignore' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN role != 'ignore' AND pub_state IN ('published', 'skipped') THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN role != 'ignore' AND (rip_state != 'pending' OR pub_state != 'pending') THEN 1 ELSE 0 END), 0)
		FROM titles WHERE disc_id = ?`, discID).Scan(&produced, &finished, &started)
	if err != nil {
		return fmt.Errorf("disc %s: %w", discID, err)
	}

	next := domain.DiscReady
	switch {
	case produced == 0 || finished == produced:
		next = domain.DiscDone
	case started > 0:
		next = domain.DiscActive
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE discs SET state = ?, state_reason = NULL, updated_at = ? WHERE id = ?`,
		string(next), now(), discID); err != nil {
		return fmt.Errorf("disc %s: %w", discID, err)
	}
	return nil
}

// affectedDiscs collects the distinct discs named by a condition on titles.
func affectedDiscs(ctx context.Context, tx *sql.Tx, condition string) ([]string, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT DISTINCT disc_id FROM titles WHERE `+condition)
	if err != nil {
		return nil, fmt.Errorf("store: recover in-flight work: %w", err)
	}
	defer rows.Close()

	var discs []string
	for rows.Next() {
		var discID string
		if err := rows.Scan(&discID); err != nil {
			return nil, fmt.Errorf("store: recover in-flight work: %w", err)
		}
		discs = append(discs, discID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: recover in-flight work: %w", err)
	}
	return discs, nil
}

func titleByID(ctx context.Context, tx *sql.Tx, id int64) (domain.Title, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+titleColumns+` FROM titles WHERE id = ?`, id)
	title, err := scanTitle(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Title{}, fmt.Errorf("title %d: %w", id, errNotFound)
	}
	if err != nil {
		return domain.Title{}, fmt.Errorf("title %d: %w", id, err)
	}
	return title, nil
}

func requireOneTitle(result sql.Result, titleID int64) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: title %d: %w", titleID, err)
	}
	if affected != 1 {
		return fmt.Errorf("store: title %d: %w", titleID, errNotFound)
	}
	return nil
}

func rowsAffected(result sql.Result) (int, error) {
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: recover in-flight work: %w", err)
	}
	return int(affected), nil
}
