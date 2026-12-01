package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"hanstheripper/internal/domain"
)

// ErrMappingLocked means the disc cannot be remapped because work has already
// started on one of its titles. Ripping is not reversible, so a mapping that
// changes after a rip would point a library path at a file that does not exist.
var ErrMappingLocked = errors.New("store: the mapping cannot change after work has started")

// TitleMapping is the decision for one title row.
type TitleMapping struct {
	ID           int64
	Role         domain.Role
	Episode      int
	EpisodeTitle string
	// OutPath is empty for a title that is not produced.
	OutPath string
}

// DiscMapping is the operator's mapping of one disc, as it is written to the
// database: the metadata that names the library entries, the rule that was in
// force, the resulting disc state, and one decision per title.
type DiscMapping struct {
	Kind domain.Kind
	// Title is the movie title, or the show name for a television disc.
	Title         string
	Year          int
	Season        int
	SelectionRule string
	// State and Reason are what the disc shows afterwards. A mapping that
	// resolves is State ready with Reason none; a mapping whose titles keep no
	// audio stays in needs_info with the reason stream_selection, so the
	// operator can correct the language list without entering the mapping
	// again.
	State  domain.DiscState
	Reason domain.NeedsReason
	Titles []TitleMapping
	// MetadataSet makes the TMDB columns part of the write. A manual mapping
	// leaves them alone, so a disc that was identified automatically keeps its
	// TMDB ids when the operator corrects a title or a year. An automatic
	// mapping sets it and stores the identity that the decision came from.
	MetadataSet bool
	TMDBID      int
	ShowID      int64
	TMDBJSON    string
	// Show and Season are stored in the same transaction when they are set.
	// A TMDB search suggestion lives in memory until the operator saves the
	// mapping; this is where that suggestion becomes durable, together with
	// the show reference on the disc row.
	Show       *domain.Show
	SeasonInfo *domain.Season
}

// SaveMapping stores a manual mapping in one transaction. Either the whole
// decision is written or none of it is; a disc with a library path for one
// title and no decision for another would be worse than an unmapped disc.
//
// The write is refused when any title has left the rip or publish state
// pending, apart from titles that a previous mapping skipped. Choosing to
// ignore a title is reversible until work starts, and this is what makes
// correcting a mapping possible.
func (db *DB) SaveMapping(ctx context.Context, discID string, m DiscMapping) error {
	if discID == "" {
		return errors.New("store: disc id must not be empty")
	}

	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: save mapping of %s: %w", discID, err)
	}
	defer tx.Rollback()

	var existing string
	err = tx.QueryRowContext(ctx, `SELECT id FROM discs WHERE id = ?`, discID).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: disc %s: %w", discID, errNotFound)
	}
	if err != nil {
		return fmt.Errorf("store: save mapping of %s: %w", discID, err)
	}

	type states struct {
		rip  domain.RipState
		pub  domain.PubState
		role domain.Role
	}
	stored := map[int64]states{}

	rows, err := tx.QueryContext(ctx,
		`SELECT id, rip_state, pub_state, role FROM titles WHERE disc_id = ?`, discID)
	if err != nil {
		return fmt.Errorf("store: save mapping of %s: %w", discID, err)
	}
	for rows.Next() {
		var (
			id       int64
			rip, pub string
			role     string
		)
		if err := rows.Scan(&id, &rip, &pub, &role); err != nil {
			rows.Close()
			return fmt.Errorf("store: save mapping of %s: %w", discID, err)
		}
		stored[id] = states{
			rip:  domain.RipState(rip),
			pub:  domain.PubState(pub),
			role: domain.Role(role),
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("store: save mapping of %s: %w", discID, err)
	}
	rows.Close()

	if len(stored) == 0 {
		return fmt.Errorf("store: disc %s has no titles: %w", discID, errNotFound)
	}
	if len(m.Titles) != len(stored) {
		return fmt.Errorf("store: save mapping of %s: %d of %d titles are decided",
			discID, len(m.Titles), len(stored))
	}

	for id, state := range stored {
		if state.rip != domain.RipPending && state.rip != domain.RipSkipped {
			return fmt.Errorf("%w: title %d is %s", ErrMappingLocked, id, state.rip)
		}
		if state.pub != domain.PubPending && state.pub != domain.PubSkipped {
			return fmt.Errorf("%w: title %d is %s", ErrMappingLocked, id, state.pub)
		}
	}
	for _, title := range m.Titles {
		if _, ok := stored[title.ID]; !ok {
			return fmt.Errorf("store: save mapping of %s: title %d is not on this disc", discID, title.ID)
		}
	}

	if m.Show != nil {
		if m.Kind != domain.KindTV {
			return fmt.Errorf("store: save mapping of %s: only a television disc can have a show", discID)
		}
		if m.SeasonInfo == nil {
			return fmt.Errorf("store: save mapping of %s: a show needs a season", discID)
		}
		showID, err := insertShow(ctx, tx, *m.Show)
		if err != nil {
			return fmt.Errorf("store: save mapping of %s: %w", discID, err)
		}
		if err := insertSeason(ctx, tx, showID, *m.SeasonInfo); err != nil {
			return fmt.Errorf("store: save mapping of %s: %w", discID, err)
		}
		m.ShowID = showID
		m.MetadataSet = true
	}

	timestamp := now()
	if _, err := tx.ExecContext(ctx, `
		UPDATE discs SET
			kind = ?, title = ?, year = ?, season = ?, selection_rule = ?,
			state = ?, state_reason = ?, updated_at = ?
		WHERE id = ?`,
		string(m.Kind), nullableString(m.Title), nullableID(int64(m.Year)),
		nullableID(int64(m.Season)), nullableString(m.SelectionRule),
		string(m.State), nullableString(string(m.Reason)), timestamp, discID,
	); err != nil {
		return fmt.Errorf("store: save mapping of %s: %w", discID, err)
	}

	if m.MetadataSet {
		if _, err := tx.ExecContext(ctx, `
			UPDATE discs SET tmdb_id = ?, show_id = ?, tmdb_json = ?
			WHERE id = ?`,
			nullableID(int64(m.TMDBID)), nullableID(m.ShowID), nullableString(m.TMDBJSON), discID,
		); err != nil {
			return fmt.Errorf("store: save mapping of %s: %w", discID, err)
		}
	}

	for _, title := range m.Titles {
		rip, pub := domain.RipPending, domain.PubPending
		outPath := title.OutPath
		if title.Role == domain.RoleIgnore {
			// An ignored title has no library file, whatever the caller
			// passed. Keeping the column empty is what makes the invariant
			// "a path exists exactly for the titles that are produced"
			// hold for every reader of the table.
			rip, pub = domain.RipSkipped, domain.PubSkipped
			outPath = ""
		}

		result, err := tx.ExecContext(ctx, `
			UPDATE titles SET
				role = ?, episode = ?, episode_title = ?, out_path = ?,
				rip_state = ?, pub_state = ?, updated_at = ?
			WHERE id = ? AND disc_id = ?`,
			string(title.Role), nullableID(int64(title.Episode)),
			nullableString(title.EpisodeTitle), nullableString(outPath),
			string(rip), string(pub), timestamp, title.ID, discID,
		)
		if err != nil {
			return fmt.Errorf("store: save mapping of %s: %w", discID, err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: save mapping of %s: %w", discID, err)
		}
		if affected != 1 {
			return fmt.Errorf("store: save mapping of %s: title %d was not updated", discID, title.ID)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: save mapping of %s: %w", discID, err)
	}
	return nil
}
