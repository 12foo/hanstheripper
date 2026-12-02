package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"hanstheripper/internal/domain"
)

func openTestDB(t *testing.T) *DB {
	t.Helper()

	db, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func testDisc(id string) domain.Disc {
	return domain.Disc{
		ID:         id,
		Format:     domain.FormatDVD,
		Label:      "TESTDISC",
		State:      domain.DiscNeedsInfo,
		Reason:     domain.ReasonMapping,
		Kind:       domain.KindUnknown,
		LastSeenAt: time.Now().UTC().Truncate(time.Second),
	}
}

func testTitles() []domain.Title {
	return []domain.Title{
		{
			SourceFileName: "C1",
			Duration:       55*time.Minute + 12*time.Second,
			SizeBytes:      1942081536,
			Role:           domain.RoleUnknown,
			Rip:            domain.RipPending,
			Pub:            domain.PubPending,
			Info: &domain.TitleInfo{
				Index:          0,
				SourceFileName: "C1",
				Duration:       55*time.Minute + 12*time.Second,
				SizeBytes:      1942081536,
				Chapters:       5,
				SegmentMap:     []string{"1-5"},
				Tracks: []domain.Track{
					{Kind: domain.TrackVideo, Codec: "V_MPEG2"},
					{Kind: domain.TrackAudio, Codec: "A_AC3", Language: "ger", Channels: 2},
				},
			},
		},
		{
			SourceFileName: "A1",
			Duration:       80 * time.Second,
			SizeBytes:      72419328,
			Role:           domain.RoleUnknown,
			Rip:            domain.RipPending,
			Pub:            domain.PubPending,
		},
	}
}

func TestSaveScanCreatesDiscAndTitles(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	created, err := db.SaveScan(ctx, testDisc("abc"), testTitles())
	if err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	if !created {
		t.Fatal("SaveScan reported an existing disc for a new id")
	}

	disc, err := db.Disc(ctx, "abc")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscNeedsInfo || disc.Reason != domain.ReasonMapping {
		t.Fatalf("disc state = %s/%s, want needs_info/mapping", disc.State, disc.Reason)
	}

	titles, err := db.Titles(ctx, "abc")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if len(titles) != 2 {
		t.Fatalf("got %d titles, want 2", len(titles))
	}
	if titles[0].SourceFileName != "C1" || titles[1].SourceFileName != "A1" {
		t.Fatalf("titles not in insertion order: %q, %q", titles[0].SourceFileName, titles[1].SourceFileName)
	}
	if titles[0].Duration != 55*time.Minute+12*time.Second {
		t.Fatalf("duration = %v", titles[0].Duration)
	}
	if titles[0].Info == nil || len(titles[0].Info.Tracks) != 2 {
		t.Fatalf("info was not stored: %+v", titles[0].Info)
	}
	if titles[1].Info != nil {
		t.Errorf("a title without a report came back with one: %+v", titles[1].Info)
	}
	if titles[0].Info.Tracks[1].Language != "ger" {
		t.Fatalf("track language = %q", titles[0].Info.Tracks[1].Language)
	}
	if titles[0].Role != domain.RoleUnknown {
		t.Fatalf("role = %q, want unknown", titles[0].Role)
	}
}

// TestTitleIndexes covers the map the rip stage resolves its title index from.
func TestTitleIndexes(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	title := func(source string, index int, withReport bool) domain.Title {
		row := domain.Title{
			SourceFileName: source,
			Duration:       time.Hour,
			Role:           domain.RoleUnknown,
			Rip:            domain.RipPending,
			Pub:            domain.PubPending,
		}
		if withReport {
			row.Info = &domain.TitleInfo{Index: index, SourceFileName: source}
		}
		return row
	}

	if _, err := db.SaveScan(ctx, testDisc("indexed"), []domain.Title{
		title("C1", 0, true),
		title("A1", 4, true),
	}); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	indexes, err := db.TitleIndexes(ctx, "indexed")
	if err != nil {
		t.Fatalf("TitleIndexes: %v", err)
	}
	if len(indexes) != 2 || indexes["C1"] != 0 || indexes["A1"] != 4 {
		t.Errorf("title indexes = %v, want C1=0 and A1=4", indexes)
	}

	// A title without a report makes the whole map unusable: the caller reads
	// the disc instead of trusting a partial run.
	if _, err := db.SaveScan(ctx, testDisc("partial"), []domain.Title{
		title("C1", 0, true),
		title("A1", 1, false),
	}); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	if indexes, err = db.TitleIndexes(ctx, "partial"); err != nil {
		t.Fatalf("TitleIndexes: %v", err)
	}
	if indexes != nil {
		t.Errorf("a title without a report produced a map: %v", indexes)
	}

	// Two titles under one source name cannot be told apart.
	if _, err := db.SaveScan(ctx, testDisc("duplicate"), []domain.Title{
		title("C1", 0, true),
		title("C1", 1, true),
	}); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	if _, err := db.TitleIndexes(ctx, "duplicate"); err == nil {
		t.Error("two titles with one source name were accepted")
	}
}

func TestSaveScanRefreshesKnownDiscWithoutTouchingTitles(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	if _, err := db.SaveScan(ctx, testDisc("abc"), testTitles()); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	if err := db.SetDiscState(ctx, "abc", domain.DiscReady, domain.ReasonNone); err != nil {
		t.Fatalf("SetDiscState: %v", err)
	}

	again := testDisc("abc")
	again.Label = "RENAMED"
	again.LastSeenAt = time.Now().UTC().Add(time.Minute).Truncate(time.Second)
	created, err := db.SaveScan(ctx, again, testTitles())
	if err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	if created {
		t.Fatal("SaveScan reported a new disc for a known id")
	}

	disc, err := db.Disc(ctx, "abc")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.Label != "RENAMED" {
		t.Fatalf("label = %q, want the refreshed label", disc.Label)
	}
	if disc.State != domain.DiscReady {
		t.Fatalf("state = %q, the re-scan reset work in progress", disc.State)
	}

	titles, err := db.Titles(ctx, "abc")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if len(titles) != 2 {
		t.Fatalf("got %d titles after the second scan, want 2", len(titles))
	}
}

func TestTouchDiscRefreshesThePickupWithoutTouchingTitles(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	if _, err := db.SaveScan(ctx, testDisc("abc"), testTitles()); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	if err := db.SetDiscState(ctx, "abc", domain.DiscReady, domain.ReasonNone); err != nil {
		t.Fatalf("SetDiscState: %v", err)
	}
	if _, err := db.sql.ExecContext(ctx,
		`UPDATE discs SET analyze_error = ? WHERE id = ?`, "makemkv broke", "abc"); err != nil {
		t.Fatalf("prepare analyze error: %v", err)
	}

	seen := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	if err := db.TouchDisc(ctx, "abc", domain.FormatBluRay, seen); err != nil {
		t.Fatalf("TouchDisc: %v", err)
	}

	disc, err := db.Disc(ctx, "abc")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.Format != domain.FormatBluRay || !disc.LastSeenAt.Equal(seen) {
		t.Errorf("disc = %+v, want the refreshed format and last-seen time", disc)
	}
	if disc.Label != "TESTDISC" || disc.State != domain.DiscReady {
		t.Errorf("disc = %+v, want the stored label and state", disc)
	}
	if disc.AnalyzeError != "" {
		t.Errorf("the pickup kept the analyze error %q", disc.AnalyzeError)
	}

	titles, err := db.Titles(ctx, "abc")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if len(titles) != 2 {
		t.Fatalf("got %d titles after the pickup, want 2", len(titles))
	}

	if err := db.TouchDisc(ctx, "missing", domain.FormatDVD, seen); !IsNotFound(err) {
		t.Errorf("TouchDisc on an unknown disc = %v, want not found", err)
	}
}

func TestListDiscsFiltersByState(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	first := testDisc("one")
	second := testDisc("two")
	if _, err := db.SaveScan(ctx, first, testTitles()[:1]); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	if _, err := db.SaveScan(ctx, second, testTitles()[:1]); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	if err := db.SetDiscState(ctx, "two", domain.DiscActive, domain.ReasonNone); err != nil {
		t.Fatalf("SetDiscState: %v", err)
	}

	all, err := db.ListDiscs(ctx, "")
	if err != nil {
		t.Fatalf("ListDiscs: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("got %d discs, want 2", len(all))
	}

	needsInfo, err := db.ListDiscs(ctx, domain.DiscNeedsInfo)
	if err != nil {
		t.Fatalf("ListDiscs: %v", err)
	}
	if len(needsInfo) != 1 || needsInfo[0].ID != "one" {
		t.Fatalf("filtered list = %+v, want only disc one", needsInfo)
	}
}

func TestDiscNotFound(t *testing.T) {
	db := openTestDB(t)

	_, err := db.Disc(context.Background(), "missing")
	if !IsNotFound(err) {
		t.Fatalf("Disc error = %v, want IsNotFound", err)
	}
}

func TestResetDiscClearsTheMappingAndTheWork(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()

	ripped := rippedDisc(t, db, "disc-1")
	encoding, err := db.ClaimEncode(ctx)
	if err != nil || encoding == nil {
		t.Fatalf("ClaimEncode: %v, %v", encoding, err)
	}
	if err := db.SetEncoded(ctx, encoding.ID); err != nil {
		t.Fatalf("SetEncoded: %v", err)
	}
	if _, err := db.sql.ExecContext(ctx, `
		UPDATE discs SET notes = ?, analyze_log_path = ? WHERE id = ?`,
		"watched before", "/staging/disc-1/analyze.log", "disc-1"); err != nil {
		t.Fatalf("prepare disc: %v", err)
	}

	if err := db.ResetDisc(ctx, "disc-1"); err != nil {
		t.Fatalf("ResetDisc: %v", err)
	}

	disc, err := db.Disc(ctx, "disc-1")
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscNeedsInfo || disc.Reason != domain.ReasonMapping {
		t.Errorf("state = %s/%s, want needs_info/mapping", disc.State, disc.Reason)
	}
	if disc.Kind != domain.KindUnknown || disc.Title != "" || disc.Year != 0 || disc.TMDBID != 0 {
		t.Errorf("the mapping survived: %+v", disc)
	}
	if disc.ShowID != 0 || disc.Season != 0 || disc.SelectionRule != "" {
		t.Errorf("television or selection data survived: %+v", disc)
	}
	if disc.AnalyzeLogPath != "" {
		t.Errorf("analyze log path = %q, want it cleared with the staging files", disc.AnalyzeLogPath)
	}
	if disc.Label != "TESTDISC" || disc.Notes != "watched before" {
		t.Errorf("identity or notes changed: %+v", disc)
	}

	titles, err := db.Titles(ctx, "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if len(titles) != 2 {
		t.Fatalf("got %d titles, want the two scanned rows", len(titles))
	}
	main := titles[0]
	if main.ID != ripped.ID || main.SourceFileName != ripped.SourceFileName {
		t.Errorf("the scan data changed: %+v", main)
	}
	if main.Info == nil {
		t.Error("the MakeMKV title info was cleared; the next mapping needs it")
	}
	if main.Role != domain.RoleUnknown || main.Episode != 0 || main.EpisodeTitle != "" {
		t.Errorf("mapping survived: %+v", main)
	}
	if main.Rip != domain.RipPending || main.RipAttempt != 0 || main.RipError != "" ||
		main.RipLogPath != "" || main.RipPath != "" || main.Media != nil || main.Trim != nil {
		t.Errorf("rip data survived: %+v", main)
	}
	if main.Pub != domain.PubPending || main.PubAttempt != 0 || main.PubError != "" ||
		main.PubLogPath != "" || main.OutPath != "" || main.PublishedPath != "" {
		t.Errorf("publish data survived: %+v", main)
	}
}
