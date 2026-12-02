package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"hanstheripper/internal/domain"
)

// now returns the timestamp format used in every text column. UTC keeps the
// stored values comparable as strings, which is all the queries need.
func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTime(value sql.NullString) time.Time {
	if !value.Valid || value.String == "" {
		return time.Time{}
	}
	parsed, err := time.Parse(time.RFC3339Nano, value.String)
	if err != nil {
		return time.Time{}
	}
	return parsed
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func nullableID(value int64) any {
	if value == 0 {
		return nil
	}
	return value
}

// SaveScan records one analysis of a disc. When the disc is already known,
// the existing record is refreshed instead of being replaced: the titles and
// the states of the two state machines belong to the work that is already in
// progress, and a second insertion of the same disc must not restart it.
//
// created reports whether a new record was written.
func (db *DB) SaveScan(ctx context.Context, disc domain.Disc, titles []domain.Title) (created bool, err error) {
	if disc.ID == "" {
		return false, errors.New("store: disc id must not be empty")
	}

	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("store: save scan of %s: %w", disc.ID, err)
	}
	defer tx.Rollback()

	var existing string
	err = tx.QueryRowContext(ctx, `SELECT id FROM discs WHERE id = ?`, disc.ID).Scan(&existing)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		created = true
	case err != nil:
		return false, fmt.Errorf("store: save scan of %s: %w", disc.ID, err)
	default:
		created = false
	}

	timestamp := now()
	if created {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO discs (
				id, format, label, state, state_reason, kind, title, year,
				tmdb_id, show_id, season, last_seen_at, analyze_attempt,
				analyze_error, analyze_log_path, notes, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			disc.ID, string(disc.Format), nullableString(disc.Label),
			string(disc.State), nullableString(string(disc.Reason)),
			nullableString(string(disc.Kind)), nullableString(disc.Title),
			nullableID(int64(disc.Year)), nullableID(int64(disc.TMDBID)),
			nullableID(disc.ShowID), nullableID(int64(disc.Season)),
			nullableString(formatTime(disc.LastSeenAt)), disc.AnalyzeAttempt,
			nullableString(disc.AnalyzeError), nullableString(disc.AnalyzeLogPath),
			nullableString(disc.Notes),
			timestamp, timestamp,
		)
		if err != nil {
			return false, fmt.Errorf("store: save scan of %s: %w", disc.ID, err)
		}
	} else {
		// The disc was seen before. Only the fields that a later scan can
		// genuinely know are refreshed; the state and the titles belong to
		// the work that was started for this disc. A successful scan also
		// clears the error of an earlier failed one.
		_, err = tx.ExecContext(ctx, `
			UPDATE discs SET label = ?, format = ?, last_seen_at = ?,
				analyze_error = NULL, analyze_log_path = ?, updated_at = ?
			WHERE id = ?`,
			nullableString(disc.Label), string(disc.Format),
			nullableString(formatTime(disc.LastSeenAt)),
			nullableString(disc.AnalyzeLogPath), timestamp, disc.ID,
		)
		if err != nil {
			return false, fmt.Errorf("store: save scan of %s: %w", disc.ID, err)
		}
	}

	if created {
		for _, title := range titles {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO titles (
					disc_id, source_file_name, duration_ms, size_bytes, role,
					episode, info_json, config_json, rip_state, pub_state,
					created_at, updated_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				disc.ID, title.SourceFileName, title.Duration.Milliseconds(),
				title.SizeBytes, string(title.Role), nullableID(int64(title.Episode)),
				jsonOrNil(title.Info), trimOrNil(title.Trim),
				string(title.Rip), string(title.Pub), timestamp, timestamp,
			); err != nil {
				return false, fmt.Errorf("store: save title %q of %s: %w", title.SourceFileName, disc.ID, err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("store: save scan of %s: %w", disc.ID, err)
	}
	return created, nil
}

// Disc returns one disc.
func (db *DB) Disc(ctx context.Context, id string) (*domain.Disc, error) {
	row := db.sql.QueryRowContext(ctx, `SELECT `+discColumns+` FROM discs WHERE id = ?`, id)

	disc, err := scanDisc(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: disc %s: %w", id, errNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("store: disc %s: %w", id, err)
	}
	return &disc, nil
}

// TouchDisc refreshes a known disc after a scan recognised it by its hash.
// The titles, the work, and the label stay as they are; only the format and
// the last-seen time are refreshed, and an error from an earlier failed
// analysis is cleared because the disc is picked up from the rows that are
// already stored.
func (db *DB) TouchDisc(ctx context.Context, discID string, format domain.Format, lastSeen time.Time) error {
	if discID == "" {
		return errors.New("store: disc id must not be empty")
	}
	result, err := db.sql.ExecContext(ctx, `
		UPDATE discs SET format = ?, last_seen_at = ?, analyze_error = NULL, updated_at = ?
		WHERE id = ?`,
		string(format), formatTime(lastSeen), now(), discID)
	if err != nil {
		return fmt.Errorf("store: touch disc %s: %w", discID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: touch disc %s: %w", discID, err)
	}
	if affected == 0 {
		return fmt.Errorf("store: disc %s: %w", discID, errNotFound)
	}
	return nil
}

// Titles returns the titles of a disc in a stable order.
func (db *DB) Titles(ctx context.Context, discID string) ([]domain.Title, error) {
	rows, err := db.sql.QueryContext(ctx, `
		SELECT `+titleColumns+`
		FROM titles WHERE disc_id = ? ORDER BY id`, discID)
	if err != nil {
		return nil, fmt.Errorf("store: titles of %s: %w", discID, err)
	}
	defer rows.Close()

	var titles []domain.Title
	for rows.Next() {
		title, err := scanTitle(rows)
		if err != nil {
			return nil, fmt.Errorf("store: titles of %s: %w", discID, err)
		}
		titles = append(titles, title)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: titles of %s: %w", discID, err)
	}
	return titles, nil
}

// TitleIndexes returns the MakeMKV title index of each source file name that
// the analysis run recorded for a disc.
//
// The index is part of the stored title report, so the rip stage can resolve it
// without reading the disc again. A title without a stored report makes the
// map unusable, because the run that produced the other indices cannot be
// trusted to have produced that title too; nil is returned in that case and
// the caller reads the disc. A source file name that appears twice is an
// error, for the same reason makemkv.IndexMap refuses it: there is then no way
// to tell which index should be ripped.
func (db *DB) TitleIndexes(ctx context.Context, discID string) (map[string]int, error) {
	titles, err := db.Titles(ctx, discID)
	if err != nil {
		return nil, err
	}

	indexes := make(map[string]int, len(titles))
	for _, title := range titles {
		if title.Info == nil {
			return nil, nil
		}
		if title.SourceFileName == "" {
			return nil, fmt.Errorf("store: disc %s: title %d has no source file name", discID, title.ID)
		}
		if previous, exists := indexes[title.SourceFileName]; exists {
			return nil, fmt.Errorf("store: disc %s: duplicate source file name %q on title indices %d and %d",
				discID, title.SourceFileName, previous, title.Info.Index)
		}
		indexes[title.SourceFileName] = title.Info.Index
	}
	if len(indexes) == 0 {
		return nil, nil
	}
	return indexes, nil
}

// Title returns one title by id.
func (db *DB) Title(ctx context.Context, id int64) (*domain.Title, error) {
	row := db.sql.QueryRowContext(ctx, `SELECT `+titleColumns+` FROM titles WHERE id = ?`, id)

	title, err := scanTitle(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: title %d: %w", id, errNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("store: title %d: %w", id, err)
	}
	return &title, nil
}

// ErrDiscBusy means a disc cannot be deleted while one of its titles is
// ripping, encoding, or publishing.
var ErrDiscBusy = errors.New("store: a title of the disc is being processed")

// DeleteDisc removes a disc and its titles. It is refused while any title is
// in a running state: the worker that holds the row would otherwise write to
// a record that no longer exists.
//
// The check and the deletes run in one transaction. The database holds one
// connection, so no claim can slip in between the check and the delete.
func (db *DB) DeleteDisc(ctx context.Context, discID string) error {
	if discID == "" {
		return errors.New("store: disc id must not be empty")
	}

	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: delete disc %s: %w", discID, err)
	}
	defer tx.Rollback()

	var id string
	err = tx.QueryRowContext(ctx, `SELECT id FROM discs WHERE id = ?`, discID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: disc %s: %w", discID, errNotFound)
	}
	if err != nil {
		return fmt.Errorf("store: delete disc %s: %w", discID, err)
	}

	var running int
	err = tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM titles
		WHERE disc_id = ? AND (rip_state = 'ripping' OR pub_state IN ('encoding', 'publishing'))`,
		discID).Scan(&running)
	if err != nil {
		return fmt.Errorf("store: delete disc %s: %w", discID, err)
	}
	if running > 0 {
		return fmt.Errorf("%w: disc %s has %d titles in progress", ErrDiscBusy, discID, running)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM titles WHERE disc_id = ?`, discID); err != nil {
		return fmt.Errorf("store: delete disc %s: %w", discID, err)
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM discs WHERE id = ?`, discID)
	if err != nil {
		return fmt.Errorf("store: delete disc %s: %w", discID, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: delete disc %s: %w", discID, err)
	}
	if affected != 1 {
		return fmt.Errorf("store: disc %s: %w", discID, errNotFound)
	}
	if err := pruneOrphanedMetadata(ctx, tx); err != nil {
		return fmt.Errorf("store: delete disc %s: %w", discID, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: delete disc %s: %w", discID, err)
	}
	return nil
}

// ResetDisc puts a mapped disc back into the state a scan leaves behind. The
// disc keeps its identity, label, and title rows, so the operator can map it
// again without rescanning; the mapping, the library paths, and the state of
// every title are cleared.
//
// The caller stops the work that is running before this is called. A reset
// while a worker still holds a row would race with the write that worker
// makes when it finishes.
func (db *DB) ResetDisc(ctx context.Context, discID string) error {
	if discID == "" {
		return errors.New("store: disc id must not be empty")
	}

	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: reset disc %s: %w", discID, err)
	}
	defer tx.Rollback()

	var id string
	err = tx.QueryRowContext(ctx, `SELECT id FROM discs WHERE id = ?`, discID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: disc %s: %w", discID, errNotFound)
	}
	if err != nil {
		return fmt.Errorf("store: reset disc %s: %w", discID, err)
	}

	timestamp := now()
	if _, err := tx.ExecContext(ctx, `
		UPDATE discs SET
			state = ?, state_reason = ?, kind = 'unknown', title = NULL, year = NULL,
			tmdb_id = NULL, tmdb_json = NULL, show_id = NULL, season = NULL,
			selection_rule = NULL, analyze_error = NULL, analyze_log_path = NULL, updated_at = ?
		WHERE id = ?`,
		string(domain.DiscNeedsInfo), string(domain.ReasonMapping), timestamp, discID,
	); err != nil {
		return fmt.Errorf("store: reset disc %s: %w", discID, err)
	}

	// The title rows keep their source name, duration, size, and the MakeMKV
	// info, because that is what the next mapping is built from. Everything
	// that describes the work or the previous mapping goes away.
	if _, err := tx.ExecContext(ctx, `
		UPDATE titles SET
			role = 'unknown', episode = NULL, episode_title = NULL,
			config_json = NULL, rip_state = 'pending', rip_attempt = 0,
			rip_error = NULL, rip_log_path = NULL, rip_path = NULL,
			streams_json = NULL, pub_state = 'pending', pub_attempt = 0,
			pub_error = NULL, pub_log_path = NULL, out_path = NULL,
			published_path = NULL, updated_at = ?
		WHERE disc_id = ?`,
		timestamp, discID,
	); err != nil {
		return fmt.Errorf("store: reset disc %s: %w", discID, err)
	}

	// The disc may have been the last one of a show. The show and its seasons
	// belong to the mapping that was just cleared.
	if err := pruneOrphanedMetadata(ctx, tx); err != nil {
		return fmt.Errorf("store: reset disc %s: %w", discID, err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: reset disc %s: %w", discID, err)
	}
	return nil
}

// ListDiscs returns discs, most recently seen first, optionally filtered by
// state. Completed discs are instead ordered by when they finished, because
// that is the order the history shows.
func (db *DB) ListDiscs(ctx context.Context, state domain.DiscState) ([]domain.Disc, error) {
	query := `SELECT ` + discColumns + ` FROM discs`
	var args []any
	if state != "" {
		query += ` WHERE state = ?`
		args = append(args, string(state))
	}
	if state == domain.DiscDone {
		query += ` ORDER BY updated_at DESC, id DESC`
	} else {
		query += ` ORDER BY COALESCE(last_seen_at, created_at) DESC, id`
	}

	rows, err := db.sql.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list discs: %w", err)
	}
	defer rows.Close()

	var discs []domain.Disc
	for rows.Next() {
		disc, err := scanDisc(rows)
		if err != nil {
			return nil, fmt.Errorf("store: list discs: %w", err)
		}
		discs = append(discs, disc)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list discs: %w", err)
	}
	return discs, nil
}

// IsNotFound reports whether err means that a row does not exist.
func IsNotFound(err error) bool { return errors.Is(err, errNotFound) }

const discColumns = `id, format, label, state, state_reason, kind, title, year,
	tmdb_id, show_id, season, selection_rule, last_seen_at, analyze_attempt,
	analyze_error, analyze_log_path, notes, created_at, updated_at`

const titleColumns = `id, disc_id, source_file_name, duration_ms, size_bytes,
	role, episode, episode_title, info_json, config_json, rip_state, rip_attempt,
	rip_error, rip_log_path, rip_path, streams_json, pub_state, pub_attempt,
	pub_error, pub_log_path, out_path, published_path, created_at, updated_at`

// scanner is the part of *sql.Row and *sql.Rows that the scan helpers use.
type scanner interface {
	Scan(dest ...any) error
}

func scanDisc(row scanner) (domain.Disc, error) {
	var (
		disc                                       domain.Disc
		format, kind                               string
		title, label, state, reason, selectionRule sql.NullString
		lastSeen, analyzeError, analyzeLog, notes  sql.NullString
		year, tmdbID, showID, season               sql.NullInt64
		createdAt, updatedAt                       sql.NullString
	)

	err := row.Scan(
		&disc.ID, &format, &label, &state, &reason, &kind, &title, &year,
		&tmdbID, &showID, &season, &selectionRule, &lastSeen,
		&disc.AnalyzeAttempt, &analyzeError, &analyzeLog, &notes,
		&createdAt, &updatedAt,
	)
	if err != nil {
		return domain.Disc{}, err
	}

	disc.Format = domain.Format(format)
	disc.Label = label.String
	disc.State = domain.DiscState(state.String)
	disc.Reason = domain.NeedsReason(reason.String)
	disc.Kind = domain.Kind(kind)
	disc.Title = title.String
	disc.Year = int(year.Int64)
	disc.TMDBID = int(tmdbID.Int64)
	disc.ShowID = showID.Int64
	disc.Season = int(season.Int64)
	disc.SelectionRule = selectionRule.String
	disc.LastSeenAt = parseTime(lastSeen)
	disc.AnalyzeError = analyzeError.String
	disc.AnalyzeLogPath = analyzeLog.String
	disc.Notes = notes.String
	disc.CreatedAt = parseTime(createdAt)
	disc.UpdatedAt = parseTime(updatedAt)
	return disc, nil
}

func scanTitle(rows scanner) (domain.Title, error) {
	var (
		title                                    domain.Title
		durationMS, sizeBytes                    int64
		episode                                  sql.NullInt64
		episodeTitle                             sql.NullString
		infoJSON, trimJSON, streamsJSON          sql.NullString
		ripState, pubState, role                 string
		ripError, ripLogPath, ripPath            sql.NullString
		pubError, pubLogPath, outPath, published sql.NullString
		createdAt, updatedAt                     sql.NullString
	)

	err := rows.Scan(
		&title.ID, &title.DiscID, &title.SourceFileName, &durationMS, &sizeBytes,
		&role, &episode, &episodeTitle, &infoJSON, &trimJSON, &ripState, &title.RipAttempt,
		&ripError, &ripLogPath, &ripPath, &streamsJSON, &pubState,
		&title.PubAttempt, &pubError, &pubLogPath, &outPath, &published,
		&createdAt, &updatedAt,
	)
	if err != nil {
		return domain.Title{}, err
	}

	title.Duration = time.Duration(durationMS) * time.Millisecond
	title.SizeBytes = sizeBytes
	title.Role = domain.Role(role)
	title.Episode = int(episode.Int64)
	title.EpisodeTitle = episodeTitle.String
	title.Rip = domain.RipState(ripState)
	title.Pub = domain.PubState(pubState)
	title.RipError = ripError.String
	title.RipLogPath = ripLogPath.String
	title.RipPath = ripPath.String
	title.PubError = pubError.String
	title.PubLogPath = pubLogPath.String
	title.OutPath = outPath.String
	title.PublishedPath = published.String
	title.CreatedAt = parseTime(createdAt)
	title.UpdatedAt = parseTime(updatedAt)

	if infoJSON.Valid && infoJSON.String != "" {
		var info domain.TitleInfo
		if err := json.Unmarshal([]byte(infoJSON.String), &info); err != nil {
			return domain.Title{}, fmt.Errorf("decode info of title %d: %w", title.ID, err)
		}
		title.Info = &info
	}
	if streamsJSON.Valid && streamsJSON.String != "" {
		var media domain.Media
		if err := json.Unmarshal([]byte(streamsJSON.String), &media); err != nil {
			return domain.Title{}, fmt.Errorf("decode streams of title %d: %w", title.ID, err)
		}
		title.Media = &media
	}
	if trimJSON.Valid && trimJSON.String != "" {
		var trim domain.Trim
		if err := json.Unmarshal([]byte(trimJSON.String), &trim); err != nil {
			return domain.Title{}, fmt.Errorf("decode trim of title %d: %w", title.ID, err)
		}
		title.Trim = &trim
	}
	return title, nil
}

func jsonOrNil(value any) any {
	if value == nil {
		return nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	// A nil pointer inside the interface is not nil itself, but it is stored
	// as a null value. Keeping it NULL is what lets a reader tell a missing
	// report from a present one.
	if string(encoded) == "null" {
		return nil
	}
	return string(encoded)
}

func trimOrNil(trim *domain.Trim) any {
	if trim == nil {
		return nil
	}
	return jsonOrNil(trim)
}
