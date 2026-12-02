package pipeline

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/event"
	"hanstheripper/internal/makemkv"
	"hanstheripper/internal/store"
)

// fakeDrive mounts a directory that the test prepared instead of a real disc.
type fakeDrive struct {
	root  string
	empty bool
}

func (d fakeDrive) Device() string { return "/dev/fake" }

func (d fakeDrive) Present(ctx context.Context) (bool, error) { return !d.empty, nil }

// Media answers what the status readout asks. The fake has no udev database,
// so it reports the same thing as Present.
func (d fakeDrive) Media(ctx context.Context) (bool, error) { return d.Present(ctx) }

func (d fakeDrive) WithMount(ctx context.Context, fn func(root string) error) error {
	return fn(d.root)
}

func (d fakeDrive) Eject(ctx context.Context) error { return nil }

// fakeMakeMKV reports a fixed title list and records the log it was given.
type fakeMakeMKV struct {
	info  domain.DiscInfo
	err   error
	calls *int
}

func (f fakeMakeMKV) IsReady() error { return nil }

func (f fakeMakeMKV) Version(ctx context.Context) (string, error) { return "MakeMKV fake", nil }

func (f fakeMakeMKV) Info(ctx context.Context, dev string, log io.Writer) (domain.DiscInfo, error) {
	if f.calls != nil {
		*f.calls = *f.calls + 1
	}
	if f.err != nil {
		return domain.DiscInfo{}, f.err
	}
	if log != nil {
		io.WriteString(log, "TINFO:0,9,0,\"0:55:12\"\n")
	}
	// The caller stores pointers to these titles, so hand out copies.
	return f.info, nil
}

func (f fakeMakeMKV) Rip(ctx context.Context, req makemkv.RipRequest) (makemkv.RipResult, error) {
	return makemkv.RipResult{}, errors.New("not implemented")
}

// writeDiscTree creates the navigation files of a DVD so that the identity
// hash has something to read.
func writeDiscTree(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	dir := filepath.Join(root, "VIDEO_TS")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	for name, content := range map[string]string{
		"VIDEO_TS.IFO": "video manager",
		"VTS_01_0.IFO": "title set one",
		"VTS_01_1.VOB": "content",
		"VTS_01_0.BUP": "backup",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return root
}

func testScanApp(t *testing.T, drivers Drivers, drv *fakeDrive) (*App, *store.DB, config.Config) {
	t.Helper()

	cfg := config.Default()
	cfg.DBPath = filepath.Join(t.TempDir(), "test.db")
	cfg.StagingDir = filepath.Join(t.TempDir(), "staging")
	cfg.MakeMKVHome = filepath.Join(t.TempDir(), "makemkv")
	cfg.TMDBAPIKey = "key"

	db, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	app := NewApp(Deps{
		Config:  config.NewStore(cfg),
		Store:   db,
		Drive:   drv,
		Drivers: drivers,
		Bus:     event.New(),
	})
	return app, db, cfg
}

func TestAnalyzerRecordsScannedDisc(t *testing.T) {
	root := writeDiscTree(t)
	scanInfo := domain.DiscInfo{
		Name: "TESTDISC",
		Titles: []domain.TitleInfo{
			{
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
			{
				Index:          1,
				SourceFileName: "A1",
				Duration:       80 * time.Second,
				SizeBytes:      72419328,
				Chapters:       5,
				SegmentMap:     []string{"1", "2", "3", "4", "5"},
			},
		},
	}
	app, db, cfg := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{info: scanInfo}}, &fakeDrive{root: root})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("App.Run did not stop")
		}
	}()

	discs := waitForDiscs(t, db, 1)
	disc := discs[0]
	if disc.State != domain.DiscNeedsInfo {
		t.Errorf("disc state = %q, want needs_info", disc.State)
	}
	if disc.Reason != domain.ReasonMapping {
		t.Errorf("disc reason = %q, want mapping", disc.Reason)
	}
	if disc.Format != domain.FormatDVD {
		t.Errorf("disc format = %q, want dvd", disc.Format)
	}
	if disc.Label != "TESTDISC" {
		t.Errorf("disc label = %q, want TESTDISC", disc.Label)
	}
	if len(disc.ID) != 64 {
		t.Errorf("disc id = %q, want a hex SHA-256", disc.ID)
	}

	titles, err := db.Titles(context.Background(), disc.ID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if len(titles) != 2 {
		t.Fatalf("got %d titles, want 2", len(titles))
	}
	if titles[0].Role != domain.RoleUnknown || titles[0].Rip != domain.RipPending || titles[0].Pub != domain.PubPending {
		t.Errorf("title was not stored unassigned: %+v", titles[0])
	}
	if titles[0].Info == nil || len(titles[0].Info.Tracks) != 2 {
		t.Fatalf("title info was not stored: %+v", titles[0].Info)
	}
	if titles[1].SourceFileName != "A1" {
		t.Errorf("second title = %q, want A1", titles[1].SourceFileName)
	}

	logPath := filepath.Join(cfg.StagingDir, disc.ID, "analyze.log")
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("analysis log was not written: %v", err)
	}
	if len(log) == 0 {
		t.Error("analysis log is empty")
	}
	if disc.AnalyzeLogPath != logPath {
		t.Errorf("analyze log path = %q, want %q", disc.AnalyzeLogPath, logPath)
	}

	// The rip resolves the title index from the stored report, so the scan has
	// to store the index with each title.
	indexes, err := db.TitleIndexes(context.Background(), disc.ID)
	if err != nil {
		t.Fatalf("TitleIndexes: %v", err)
	}
	if indexes["C1"] != 0 || indexes["A1"] != 1 {
		t.Errorf("the stored title indices are %v, want C1 and A1", indexes)
	}
}

func TestAnalyzerScansAgainWithoutDuplicating(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		Name:   "TESTDISC",
		Titles: []domain.TitleInfo{{Index: 0, SourceFileName: "C1", Duration: 55 * time.Minute}},
	}
	calls := 0
	app, db, _ := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{info: info, calls: &calls}}, &fakeDrive{root: root})

	// Start the pipeline, wait for the startup scan, then ask for another
	// scan and wait for it to finish.
	app.RequestScan()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	defer func() {
		cancel()
		<-done
	}()

	discs := waitForDiscs(t, db, 1)
	firstID := discs[0].ID

	waitForScanIdle(t, app)
	app.RequestScan()
	waitForScanIdle(t, app)

	discs, err := db.ListDiscs(context.Background(), "")
	if err != nil {
		t.Fatalf("ListDiscs: %v", err)
	}
	if len(discs) != 1 || discs[0].ID != firstID {
		t.Fatalf("re-scan changed the disc list: %+v", discs)
	}
	titles, err := db.Titles(context.Background(), firstID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if len(titles) != 1 {
		t.Fatalf("re-scan duplicated titles: %d", len(titles))
	}
	// The second scan recognises the hash and picks the stored rows up; it
	// must not run the MakeMKV info pass again.
	if calls != 1 {
		t.Errorf("MakeMKV info ran %d times, want once", calls)
	}
}

// A known disc is picked up by its hash. The MakeMKV info pass is not run
// again, even when it would fail, and the stored titles stay untouched.
func TestAnalyzerPicksUpAKnownDiscWithoutRunningInfo(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		Name:   "TESTDISC",
		Titles: []domain.TitleInfo{{Index: 0, SourceFileName: "C1", Duration: 55 * time.Minute}},
	}
	calls := 0
	app, db, _ := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{info: info, calls: &calls}}, &fakeDrive{root: root})

	ctx := context.Background()
	if err := newAnalyzer(app).scan(ctx); err != nil {
		t.Fatalf("first scan: %v", err)
	}
	discs, err := db.ListDiscs(ctx, "")
	if err != nil || len(discs) != 1 {
		t.Fatalf("ListDiscs: %d discs, %v", len(discs), err)
	}

	app.mu.Lock()
	app.drivers.MakeMKV = fakeMakeMKV{err: errors.New("makemkv broke")}
	app.mu.Unlock()
	if err := newAnalyzer(app).scan(ctx); err != nil {
		t.Fatalf("known disc scan: %v", err)
	}
	if calls != 1 {
		t.Errorf("MakeMKV info ran %d times, want once", calls)
	}

	titles, err := db.Titles(ctx, discs[0].ID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if len(titles) != 1 || titles[0].SourceFileName != "C1" {
		t.Errorf("the pickup changed the titles: %+v", titles)
	}
}

func TestAnalyzerLeavesACompletedDiscInHistory(t *testing.T) {
	root := writeDiscTree(t)
	info := domain.DiscInfo{
		Name:   "TESTDISC",
		Titles: []domain.TitleInfo{{Index: 0, SourceFileName: "C1", Duration: 55 * time.Minute}},
	}
	calls := 0
	app, db, _ := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{info: info, calls: &calls}}, &fakeDrive{root: root})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := newAnalyzer(app).scan(ctx); err != nil {
		t.Fatalf("first scan: %v", err)
	}
	discs, err := db.ListDiscs(ctx, "")
	if err != nil || len(discs) != 1 {
		t.Fatalf("after the first scan: %d discs, %v", len(discs), err)
	}
	discID := discs[0].ID
	if calls != 1 {
		t.Fatalf("MakeMKV info calls = %d, want 1", calls)
	}

	if err := db.SetDiscState(ctx, discID, domain.DiscDone, domain.ReasonNone); err != nil {
		t.Fatalf("SetDiscState: %v", err)
	}
	before, err := db.Disc(ctx, discID)
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}

	// The same disc is inserted again. Its identity is read, but the title
	// list is not requested again and the stored record is not touched.
	if err := newAnalyzer(app).scan(ctx); err != nil {
		t.Fatalf("scan of the completed disc: %v", err)
	}
	if calls != 1 {
		t.Errorf("MakeMKV info calls = %d, want the completed disc to be skipped", calls)
	}
	after, err := db.Disc(ctx, discID)
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if after.State != domain.DiscDone {
		t.Errorf("disc state = %q, want done", after.State)
	}
	if !after.LastSeenAt.Equal(before.LastSeenAt) {
		t.Errorf("last seen changed from %v to %v", before.LastSeenAt, after.LastSeenAt)
	}
	if app.currentDisc() != "" {
		t.Errorf("the completed disc is still current: %q", app.currentDisc())
	}

	// Removing the history entry is what allows the disc to be scanned and
	// ripped again.
	if err := db.DeleteDisc(ctx, discID); err != nil {
		t.Fatalf("DeleteDisc: %v", err)
	}
	if err := newAnalyzer(app).scan(ctx); err != nil {
		t.Fatalf("scan after deleting the history entry: %v", err)
	}
	if calls != 2 {
		t.Errorf("MakeMKV info calls = %d, want 2 after the history entry was deleted", calls)
	}
	discs, err = db.ListDiscs(ctx, "")
	if err != nil || len(discs) != 1 || discs[0].ID != discID {
		t.Fatalf("the disc was not recorded again: %+v, %v", discs, err)
	}
}

func TestAnalyzerTreatsAnEmptyDriveAsEmpty(t *testing.T) {
	app, db, _ := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{}}, &fakeDrive{empty: true})
	app.setCurrentDisc("previous")

	if err := newAnalyzer(app).scan(context.Background()); err != nil {
		t.Fatalf("scan of an empty drive: %v", err)
	}

	status := app.ScanStatus()
	if status.Error != "" {
		t.Errorf("empty drive reported an error: %q", status.Error)
	}
	if status.FinishedAt.IsZero() {
		t.Error("the scan of an empty drive did not finish")
	}
	if app.currentDisc() != "" {
		t.Errorf("the empty drive kept a current disc: %q", app.currentDisc())
	}

	discs, err := db.ListDiscs(context.Background(), "")
	if err != nil {
		t.Fatalf("ListDiscs: %v", err)
	}
	if len(discs) != 0 {
		t.Fatalf("the empty drive recorded %d discs", len(discs))
	}
}

func TestAnalyzerReportsANonVideoDisc(t *testing.T) {
	app, _, _ := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{}}, &fakeDrive{root: t.TempDir()})
	app.RequestScan()

	// A directory without navigation files is not a video disc. The scan must
	// fail with the reason and leave the server running.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	go app.Run(ctx)

	waitForScanIdle(t, app)
	status := app.ScanStatus()
	if status.Error == "" {
		t.Fatal("the scan of a non-video directory reported no error")
	}
}

func TestAnalyzerSkipsAScanWhileTheDriveIsBusy(t *testing.T) {
	root := writeDiscTree(t)
	app, db, _ := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{}}, &fakeDrive{root: root})

	// A rip holds the drive token for as long as MakeMKV reads the disc. A
	// scan requested then has nothing new to learn, so it is dropped instead
	// of waiting for the rip.
	ctx := context.Background()
	if !app.acquireDrive(ctx) {
		t.Fatal("the test could not take the drive")
	}
	defer app.releaseDrive()

	if err := newAnalyzer(app).scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}

	status := app.ScanStatus()
	if status.Running || !status.FinishedAt.IsZero() || status.Error != "" {
		t.Errorf("the skipped scan changed the status: %+v", status)
	}
	discs, err := db.ListDiscs(ctx, "")
	if err != nil {
		t.Fatalf("ListDiscs: %v", err)
	}
	if len(discs) != 0 {
		t.Fatalf("the skipped scan recorded %d discs", len(discs))
	}
}

// A request that arrives while a scan is queued or running is dropped: the
// scan reads the disc that is in the drive, and a disc cannot change while it
// is being read. Reading one disc takes minutes, so a request that is already
// covered must not turn into another pass.
func TestScanRequestsDuringAScanAreDropped(t *testing.T) {
	app, _, _ := testScanApp(t, Drivers{}, &fakeDrive{root: t.TempDir()})

	// Two requests before the analyzer takes one are one scan.
	app.RequestScan()
	app.RequestScan()
	if !app.takeScanRequest() {
		t.Fatal("the queued request was not taken")
	}
	if app.takeScanRequest() {
		t.Error("a second request was taken for one scan")
	}

	// The scan is running now. A request that arrives has nothing to add.
	app.RequestScan()
	if app.ScanStatus().Pending {
		t.Error("a request that arrived during the scan was queued")
	}

	// Once the scan has returned, a request starts the next one.
	app.endScan()
	app.RequestScan()
	if !app.takeScanRequest() {
		t.Error("a request after the scan was dropped as well")
	}
}

// A request that arrives while the drive is busy with a rip is rejected at
// once: the disc being ripped has been scanned already and cannot change while
// it stays in the drive.
func TestScanRequestWhileTheDriveIsBusyIsRejected(t *testing.T) {
	app, _, _ := testScanApp(t, Drivers{}, &fakeDrive{root: t.TempDir()})

	if !app.acquireDrive(context.Background()) {
		t.Fatal("the test could not take the drive")
	}

	app.RequestScan()
	if app.ScanStatus().Pending {
		t.Error("a request while the drive is busy with a rip was queued")
	}

	app.releaseDrive()
	app.RequestScan()
	if !app.takeScanRequest() {
		t.Error("a request after the rip was dropped as well")
	}
}

// A scan that returns before it touches the status, because a rip took the
// drive after the request was accepted, must not leave the running mark set.
// If it did, every later request would be dropped and the drive could never be
// scanned again.
func TestScanRequestAfterADroppedScanIsAccepted(t *testing.T) {
	root := writeDiscTree(t)
	app, _, _ := testScanApp(t, Drivers{MakeMKV: fakeMakeMKV{}}, &fakeDrive{root: root})

	ctx := context.Background()

	// The analyzer takes a request, and the rip takes the drive in the moment
	// between the request and the scan.
	app.RequestScan()
	if !app.takeScanRequest() {
		t.Fatal("the request was not taken")
	}
	if !app.acquireDrive(ctx) {
		t.Fatal("the test could not take the drive")
	}
	if err := newAnalyzer(app).scan(ctx); err != nil {
		t.Fatalf("scan: %v", err)
	}
	app.endScan()
	app.releaseDrive()

	app.RequestScan()
	if !app.takeScanRequest() {
		t.Error("the request after a dropped scan was dropped as well")
	}
}

func waitForDiscs(t *testing.T, db *store.DB, count int) []domain.Disc {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		discs, err := db.ListDiscs(context.Background(), "")
		if err != nil {
			t.Fatalf("ListDiscs: %v", err)
		}
		if len(discs) >= count {
			return discs
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no disc was recorded within the timeout")
	return nil
}

func waitForScanIdle(t *testing.T, app *App) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		status := app.ScanStatus()
		if !status.Running && !status.Pending && !status.FinishedAt.IsZero() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("scan did not finish within the timeout: %+v", app.ScanStatus())
}
