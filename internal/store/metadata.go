package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"hanstheripper/internal/domain"
)

// execer is the part of *sql.DB and *sql.Tx that the metadata writers use,
// so a show and its season can be stored on their own or inside a mapping
// transaction.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// SaveShow records one show and returns its row id. The TMDB id is the
// identity: a later disc of the same show finds the existing row and only
// refreshes the name and the start year.
func (db *DB) SaveShow(ctx context.Context, show domain.Show) (int64, error) {
	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: save show %d: %w", show.TMDBID, err)
	}
	defer tx.Rollback()

	id, err := insertShow(ctx, tx, show)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: save show %d: %w", show.TMDBID, err)
	}
	return id, nil
}

func insertShow(ctx context.Context, db execer, show domain.Show) (int64, error) {
	if show.TMDBID <= 0 {
		return 0, fmt.Errorf("store: show %q has no TMDB id", show.Name)
	}
	if show.Name == "" {
		return 0, errors.New("store: show name must not be empty")
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO shows (name, year, tmdb_id) VALUES (?, ?, ?)
		ON CONFLICT(tmdb_id) DO UPDATE SET name = excluded.name, year = excluded.year`,
		show.Name, nullableID(int64(show.Year)), show.TMDBID,
	); err != nil {
		return 0, fmt.Errorf("store: save show %d: %w", show.TMDBID, err)
	}

	var id int64
	if err := db.QueryRowContext(ctx, `SELECT id FROM shows WHERE tmdb_id = ?`, show.TMDBID).Scan(&id); err != nil {
		return 0, fmt.Errorf("store: save show %d: %w", show.TMDBID, err)
	}
	return id, nil
}

// ShowByTMDB returns the confirmed show for a TMDB id. The second result
// reports whether the row exists, so a lookup can decide whether the season
// cache is available without treating a missing row as an error.
func (db *DB) ShowByTMDB(ctx context.Context, tmdbID int) (domain.Show, bool, error) {
	var (
		show   domain.Show
		year   sql.NullInt64
		stored sql.NullInt64
	)
	err := db.sql.QueryRowContext(ctx,
		`SELECT id, name, year, tmdb_id FROM shows WHERE tmdb_id = ?`, tmdbID,
	).Scan(&show.ID, &show.Name, &year, &stored)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Show{}, false, nil
	}
	if err != nil {
		return domain.Show{}, false, fmt.Errorf("store: show with TMDB id %d: %w", tmdbID, err)
	}
	show.Year = int(year.Int64)
	show.TMDBID = int(stored.Int64)
	return show, true, nil
}

// SaveSeason records the episode list of one season. The pair (show, season)
// is the identity, so every disc of the same season reuses one request.
func (db *DB) SaveSeason(ctx context.Context, showID int64, season domain.Season) error {
	return insertSeason(ctx, db.sql, showID, season)
}

func insertSeason(ctx context.Context, db execer, showID int64, season domain.Season) error {
	if showID <= 0 {
		return fmt.Errorf("store: save season %d: show id %d is not valid", season.Number, showID)
	}
	if season.Number < 0 {
		return fmt.Errorf("store: save season of show %d: season %d is not valid", showID, season.Number)
	}

	encoded, err := json.Marshal(season.Episodes)
	if err != nil {
		return fmt.Errorf("store: save season %d of show %d: %w", season.Number, showID, err)
	}

	if _, err := db.ExecContext(ctx, `
		INSERT INTO seasons (show_id, season, episodes_json, fetched_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(show_id, season) DO UPDATE SET
			episodes_json = excluded.episodes_json,
			fetched_at = excluded.fetched_at`,
		showID, season.Number, string(encoded), now(),
	); err != nil {
		return fmt.Errorf("store: save season %d of show %d: %w", season.Number, showID, err)
	}
	return nil
}

// Season returns a cached season. The second result reports whether the row
// exists, so a caller can distinguish "not fetched yet" from an error.
func (db *DB) Season(ctx context.Context, showID int64, number int) (domain.Season, bool, error) {
	var encoded string
	err := db.sql.QueryRowContext(ctx, `
		SELECT episodes_json FROM seasons WHERE show_id = ? AND season = ?`,
		showID, number,
	).Scan(&encoded)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Season{}, false, nil
	}
	if err != nil {
		return domain.Season{}, false, fmt.Errorf("store: season %d of show %d: %w", number, showID, err)
	}

	var episodes []domain.Episode
	if err := json.Unmarshal([]byte(encoded), &episodes); err != nil {
		return domain.Season{}, false, fmt.Errorf("store: decode season %d of show %d: %w", number, showID, err)
	}
	return domain.Season{Number: number, Episodes: episodes}, true, nil
}

// pruneOrphanedMetadata removes shows and their seasons that no disc refers
// to. The season cache is shared by every disc of a show, so a show stays as
// long as one disc row names it. A show from a lookup that never produced a
// disc is an orphan too and is removed by the same rule.
func pruneOrphanedMetadata(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM seasons WHERE NOT EXISTS (
			SELECT 1 FROM discs d WHERE d.show_id = seasons.show_id
		)`); err != nil {
		return fmt.Errorf("delete orphaned seasons: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM shows WHERE NOT EXISTS (
			SELECT 1 FROM discs d WHERE d.show_id = shows.id
		)`); err != nil {
		return fmt.Errorf("delete orphaned shows: %w", err)
	}
	return nil
}

// AssignedEpisodesByTMDB returns the highest episode number that confirmed
// mappings of this show and season have assigned. It reads only stored discs,
// so a lookup that has not saved a mapping yet starts at zero.
func (db *DB) AssignedEpisodesByTMDB(ctx context.Context, tmdbID int, season int) (int, error) {
	var highest sql.NullInt64
	err := db.sql.QueryRowContext(ctx, `
		SELECT MAX(t.episode)
		FROM titles t
		JOIN discs d ON d.id = t.disc_id
		JOIN shows s ON s.id = d.show_id
		WHERE s.tmdb_id = ? AND d.season = ? AND t.role = 'episode'`,
		tmdbID, season,
	).Scan(&highest)
	if err != nil {
		return 0, fmt.Errorf("store: assigned episodes of TMDB show %d season %d: %w", tmdbID, season, err)
	}
	return int(highest.Int64), nil
}
