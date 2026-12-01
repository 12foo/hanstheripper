package store

import (
	"context"
	"errors"
	"testing"

	"hanstheripper/internal/domain"
)

// saveMappedDisc stores a scanned disc and returns its titles in the order the
// database reports them.
func saveMappedDisc(t *testing.T, db *DB, id string) []domain.Title {
	t.Helper()

	if _, err := db.SaveScan(context.Background(), testDisc(id), testTitles()); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	titles, err := db.Titles(context.Background(), id)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	return titles
}

func movieMapping(titles []domain.Title, mainIndex int) DiscMapping {
	mapping := DiscMapping{
		Kind:          domain.KindMovie,
		Title:         "Heat",
		Year:          1995,
		SelectionRule: "+sel:all",
		State:         domain.DiscReady,
		Reason:        domain.ReasonNone,
	}
	for i, title := range titles {
		entry := TitleMapping{ID: title.ID, Role: domain.RoleIgnore}
		if i == mainIndex {
			entry.Role = domain.RoleMain
			entry.OutPath = "/movies/Heat (1995)/Heat (1995).mkv"
		}
		mapping.Titles = append(mapping.Titles, entry)
	}
	return mapping
}

func TestSaveMapping(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")

	if err := db.SaveMapping(context.Background(), "disc-1", movieMapping(titles, 0)); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}

	disc, err := db.Disc(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscReady {
		t.Errorf("state = %q, want ready", disc.State)
	}
	if disc.Reason != domain.ReasonNone {
		t.Errorf("reason = %q, want none", disc.Reason)
	}
	if disc.Kind != domain.KindMovie || disc.Title != "Heat" || disc.Year != 1995 {
		t.Errorf("disc = %+v, want the movie fields", disc)
	}
	if disc.SelectionRule != "+sel:all" {
		t.Errorf("selection rule = %q, want it stored", disc.SelectionRule)
	}

	got, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if len(got) != len(titles) {
		t.Fatalf("got %d titles, want %d", len(got), len(titles))
	}

	main := got[0]
	if main.Role != domain.RoleMain {
		t.Errorf("role = %q, want main", main.Role)
	}
	if main.OutPath != "/movies/Heat (1995)/Heat (1995).mkv" {
		t.Errorf("out path = %q", main.OutPath)
	}
	if main.Rip != domain.RipPending || main.Pub != domain.PubPending {
		t.Errorf("states = %q/%q, want pending/pending", main.Rip, main.Pub)
	}

	extras := got[1]
	if extras.Role != domain.RoleIgnore {
		t.Errorf("role = %q, want ignore", extras.Role)
	}
	if extras.OutPath != "" {
		t.Errorf("an ignored title got the path %q", extras.OutPath)
	}
	if extras.Rip != domain.RipSkipped || extras.Pub != domain.PubSkipped {
		t.Errorf("states = %q/%q, want skipped/skipped", extras.Rip, extras.Pub)
	}
}

func TestSaveMappingTV(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")

	mapping := DiscMapping{
		Kind:   domain.KindTV,
		Title:  "Breaking Bad",
		Year:   2008,
		Season: 2,
		State:  domain.DiscReady,
		Reason: domain.ReasonNone,
	}
	for i, title := range titles {
		entry := TitleMapping{ID: title.ID, Role: domain.RoleIgnore}
		if i == 0 {
			entry.Role = domain.RoleEpisode
			entry.Episode = 5
			entry.EpisodeTitle = "Breakage"
			entry.OutPath = "/tv/Breaking Bad (2008)/Season 02/Breaking Bad - S02E05 - Breakage.mkv"
		}
		mapping.Titles = append(mapping.Titles, entry)
	}

	if err := db.SaveMapping(context.Background(), "disc-1", mapping); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}

	got, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if got[0].Episode != 5 {
		t.Errorf("episode = %d, want 5", got[0].Episode)
	}
	if got[0].EpisodeTitle != "Breakage" {
		t.Errorf("episode title = %q, want Breakage", got[0].EpisodeTitle)
	}
}

// TestSaveMappingIsRepeatable covers the correction case: a mapping may be
// changed while nothing has been ripped, including a title that a previous
// mapping skipped.
func TestSaveMappingIsRepeatable(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")

	if err := db.SaveMapping(context.Background(), "disc-1", movieMapping(titles, 0)); err != nil {
		t.Fatalf("first SaveMapping: %v", err)
	}
	if err := db.SaveMapping(context.Background(), "disc-1", movieMapping(titles, 1)); err != nil {
		t.Fatalf("second SaveMapping: %v", err)
	}

	got, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if got[0].Role != domain.RoleIgnore || got[0].Rip != domain.RipSkipped {
		t.Errorf("first title = %q/%q, want ignore/skipped", got[0].Role, got[0].Rip)
	}
	if got[1].Role != domain.RoleMain || got[1].Rip != domain.RipPending {
		t.Errorf("second title = %q/%q, want main/pending", got[1].Role, got[1].Rip)
	}
}

func TestSaveMappingRefusesAfterWorkStarted(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")

	if _, err := db.sql.Exec(`UPDATE titles SET rip_state = 'ripped' WHERE id = ?`, titles[0].ID); err != nil {
		t.Fatalf("prepare rip state: %v", err)
	}

	err := db.SaveMapping(context.Background(), "disc-1", movieMapping(titles, 1))
	if !errors.Is(err, ErrMappingLocked) {
		t.Fatalf("err = %v, want ErrMappingLocked", err)
	}
}

func TestSaveMappingErrors(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")

	t.Run("unknown disc", func(t *testing.T) {
		err := db.SaveMapping(context.Background(), "nope", movieMapping(titles, 0))
		if !IsNotFound(err) {
			t.Fatalf("err = %v, want not found", err)
		}
	})

	t.Run("incomplete decision", func(t *testing.T) {
		mapping := movieMapping(titles, 0)
		mapping.Titles = mapping.Titles[:1]
		if err := db.SaveMapping(context.Background(), "disc-1", mapping); err == nil {
			t.Fatal("SaveMapping accepted a decision for one of two titles")
		}
	})

	t.Run("title from another disc", func(t *testing.T) {
		mapping := movieMapping(titles, 0)
		mapping.Titles[0].ID = titles[0].ID + 1000
		if err := db.SaveMapping(context.Background(), "disc-1", mapping); err == nil {
			t.Fatal("SaveMapping accepted a title that is not on the disc")
		}
	})

	t.Run("empty disc id", func(t *testing.T) {
		if err := db.SaveMapping(context.Background(), "", movieMapping(titles, 0)); err == nil {
			t.Fatal("SaveMapping accepted an empty disc id")
		}
	})
}

// TestSaveMappingRefusesCollidingPaths checks that the unique index on
// (disc_id, out_path) rejects two title rows mapped to one file. The planner
// rejects that first; the index is the last line of defence, and this is the
// only way to reach it.
func TestSaveMappingRefusesCollidingPaths(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")

	path := "/tv/Breaking Bad (2008)/Season 02/Breaking Bad - S02E05.mkv"
	mapping := DiscMapping{
		Kind:   domain.KindTV,
		Title:  "Breaking Bad",
		Year:   2008,
		Season: 2,
		State:  domain.DiscReady,
		Titles: []TitleMapping{
			{ID: titles[0].ID, Role: domain.RoleEpisode, Episode: 5, OutPath: path},
			{ID: titles[1].ID, Role: domain.RoleEpisode, Episode: 5, OutPath: path},
		},
	}

	if err := db.SaveMapping(context.Background(), "disc-1", mapping); err == nil {
		t.Fatal("SaveMapping accepted two titles with the same output path")
	}
}

// TestSaveMappingClearsIgnoredPaths checks that an ignored title never keeps a
// library path, so a reader cannot mistake it for a produced file.
func TestSaveMappingClearsIgnoredPaths(t *testing.T) {
	db := openTestDB(t)
	titles := saveMappedDisc(t, db, "disc-1")

	mapping := movieMapping(titles, 0)
	mapping.Titles[1].OutPath = "/movies/Heat (1995)/Extras.mkv"

	if err := db.SaveMapping(context.Background(), "disc-1", mapping); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}

	got, err := db.Titles(context.Background(), "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if got[1].OutPath != "" {
		t.Errorf("ignored title kept the path %q", got[1].OutPath)
	}
}
