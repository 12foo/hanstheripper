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
	if titles[0].Info.Tracks[1].Language != "ger" {
		t.Fatalf("track language = %q", titles[0].Info.Tracks[1].Language)
	}
	if titles[0].Role != domain.RoleUnknown {
		t.Fatalf("role = %q, want unknown", titles[0].Role)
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
