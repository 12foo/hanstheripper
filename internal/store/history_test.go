package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"hanstheripper/internal/domain"
)

// saveDoneDisc records a disc with one title and marks it done at the given
// time. The direct update is deliberate: the test is about the history query,
// not about which stage made the disc done.
func saveDoneDisc(t *testing.T, db *DB, id string, doneAt time.Time) {
	t.Helper()
	ctx := context.Background()

	if _, err := db.SaveScan(ctx, testDisc(id), testTitles()[:1]); err != nil {
		t.Fatalf("SaveScan %s: %v", id, err)
	}
	if _, err := db.sql.ExecContext(ctx,
		`UPDATE discs SET state = ?, state_reason = NULL, updated_at = ? WHERE id = ?`,
		string(domain.DiscDone), doneAt.UTC().Format(time.RFC3339Nano), id); err != nil {
		t.Fatalf("mark %s done: %v", id, err)
	}
}

func TestPruneDoneDiscsKeepsTheNewest(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	const total = 12
	for i := 0; i < total; i++ {
		saveDoneDisc(t, db, fmt.Sprintf("disc-%02d", i), base.Add(time.Duration(i)*time.Minute))
	}

	removed, err := db.PruneDoneDiscs(ctx, 10)
	if err != nil {
		t.Fatalf("PruneDoneDiscs: %v", err)
	}
	if len(removed) != 2 || removed[0] != "disc-01" || removed[1] != "disc-00" {
		t.Fatalf("removed = %v, want the two oldest discs", removed)
	}

	discs, err := db.ListDiscs(ctx, domain.DiscDone)
	if err != nil {
		t.Fatalf("ListDiscs: %v", err)
	}
	if len(discs) != 10 {
		t.Fatalf("got %d completed discs, want 10", len(discs))
	}
	if discs[0].ID != "disc-11" || discs[len(discs)-1].ID != "disc-02" {
		t.Errorf("history = %s .. %s, want disc-11 .. disc-02", discs[0].ID, discs[len(discs)-1].ID)
	}

	for _, id := range removed {
		if _, err := db.Disc(ctx, id); !IsNotFound(err) {
			t.Errorf("Disc(%s) error = %v, want not found", id, err)
		}
	}
}

func TestPruneDoneDiscsLeavesUnfinishedDiscsAlone(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	for i := 0; i < 11; i++ {
		saveDoneDisc(t, db, fmt.Sprintf("done-%02d", i), base.Add(time.Duration(i)*time.Minute))
	}
	if _, err := db.SaveScan(ctx, testDisc("needs-info"), testTitles()[:1]); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}

	if _, err := db.PruneDoneDiscs(ctx, 10); err != nil {
		t.Fatalf("PruneDoneDiscs: %v", err)
	}
	if _, err := db.Disc(ctx, "needs-info"); err != nil {
		t.Errorf("the unfinished disc was pruned: %v", err)
	}
}

func TestPruneDoneDiscsRejectsANegativeLimit(t *testing.T) {
	db := openTestDB(t)
	if _, err := db.PruneDoneDiscs(context.Background(), -1); err == nil {
		t.Fatal("PruneDoneDiscs accepted a negative limit")
	}
}
