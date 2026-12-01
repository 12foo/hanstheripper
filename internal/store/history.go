package store

import (
	"context"
	"fmt"

	"hanstheripper/internal/domain"
)

// HistoryLimit is how many completed discs the history keeps. The rows of
// older completed discs are removed with their titles; the published files in
// the library are not touched.
const HistoryLimit = 10

// PruneDoneDiscs removes completed discs beyond the newest keep and returns
// the ids that were removed. The caller removes their staging directories.
//
// Only discs whose state is done are considered, so the limit never deletes a
// disc that is still being processed. The rows go in one transaction: a disc
// is either pruned together with its titles or not at all.
func (db *DB) PruneDoneDiscs(ctx context.Context, keep int) ([]string, error) {
	if keep < 0 {
		return nil, fmt.Errorf("store: history limit must not be negative")
	}

	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: prune history: %w", err)
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `
		SELECT id FROM discs
		WHERE state = ?
		ORDER BY updated_at DESC, id DESC
		LIMIT -1 OFFSET ?`,
		string(domain.DiscDone), keep)
	if err != nil {
		return nil, fmt.Errorf("store: prune history: %w", err)
	}
	var removed []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: prune history: %w", err)
		}
		removed = append(removed, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("store: prune history: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("store: prune history: %w", err)
	}

	for _, id := range removed {
		if _, err := tx.ExecContext(ctx, `DELETE FROM titles WHERE disc_id = ?`, id); err != nil {
			return nil, fmt.Errorf("store: prune history: delete titles of %s: %w", id, err)
		}
		result, err := tx.ExecContext(ctx,
			`DELETE FROM discs WHERE id = ? AND state = ?`, id, string(domain.DiscDone))
		if err != nil {
			return nil, fmt.Errorf("store: prune history: delete disc %s: %w", id, err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("store: prune history: delete disc %s: %w", id, err)
		}
		if affected != 1 {
			return nil, fmt.Errorf("store: prune history: disc %s changed while pruning", id)
		}
	}

	// A pruned disc may have been the last one of its show. Removing the
	// show and its seasons here keeps the metadata cache from growing with
	// every show that ever passed through the history.
	if err := pruneOrphanedMetadata(ctx, tx); err != nil {
		return nil, fmt.Errorf("store: prune history: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: prune history: %w", err)
	}
	return removed, nil
}
