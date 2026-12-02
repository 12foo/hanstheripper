package pipeline

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/event"
	"hanstheripper/internal/makemkv"
	"hanstheripper/internal/store"
)

// ripMakeMKV reports one title list for the scan and, when the rip stage asks
// for one, another. The rip normally does not ask: it resolves the index from
// the report the scan stored. The second list uses a different title index so
// that a test can tell which run supplied the index.
type ripMakeMKV struct {
	mu sync.Mutex

	scanInfo domain.DiscInfo
	ripInfo  domain.DiscInfo

	infoCalls int
	ripCalls  int
	lastIndex int
	lastName  string

	ripErr error
	onRip  func(req makemkv.RipRequest) error

	// infoErr is returned for the first infoErrorCalls info runs. It lets a
	// test make the scan or the pre-rip info fail once, as MakeMKV does when
	// the key is rejected.
	infoErr        error
	infoErrorCalls int
}

func (f *ripMakeMKV) IsReady() error { return nil }

func (f *ripMakeMKV) Version(ctx context.Context) (string, error) { return "MakeMKV fake", nil }

func (f *ripMakeMKV) Info(ctx context.Context, dev string, log io.Writer) (domain.DiscInfo, error) {
	f.mu.Lock()
	f.infoCalls++
	call := f.infoCalls
	f.mu.Unlock()

	if log != nil {
		io.WriteString(log, "TINFO:0,9,0,\"0:55:12\"\n")
	}
	if call <= f.infoErrorCalls && f.infoErr != nil {
		return domain.DiscInfo{}, f.infoErr
	}
	if call == 1 || len(f.ripInfo.Titles) == 0 {
		return f.scanInfo, nil
	}
	return f.ripInfo, nil
}

func (f *ripMakeMKV) Rip(ctx context.Context, req makemkv.RipRequest) (makemkv.RipResult, error) {
	f.mu.Lock()
	f.ripCalls++
	f.lastIndex = req.TitleIndex
	f.lastName = req.SourceFileName
	err := f.ripErr
	hook := f.onRip
	f.mu.Unlock()

	if hook != nil {
		if err := hook(req); err != nil {
			return makemkv.RipResult{}, err
		}
	}
	if err != nil {
		return makemkv.RipResult{}, err
	}

	if req.Log != nil {
		io.WriteString(req.Log, "MSG:5000,0,1,\"Saving to MKV file\"\n")
	}
	if err := os.MkdirAll(req.OutDir, 0o755); err != nil {
		return makemkv.RipResult{}, err
	}
	path := filepath.Join(req.OutDir, "title_t00.mkv")
	if err := os.WriteFile(path, []byte("mkv"), 0o644); err != nil {
		return makemkv.RipResult{}, err
	}
	if req.Progress != nil {
		req.Progress(domain.Progress{Done: req.Duration / 2, Total: req.Duration})
	}
	return makemkv.RipResult{Path: path, SizeBytes: 3}, nil
}

func (f *ripMakeMKV) calls() (info, rip, index int, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.infoCalls, f.ripCalls, f.lastIndex, f.lastName
}

type fakeProber struct {
	media domain.Media
	err   error
}

func (f fakeProber) IsReady() error                              { return nil }
func (f fakeProber) Version(ctx context.Context) (string, error) { return "ffprobe fake", nil }
func (f fakeProber) Probe(ctx context.Context, path string) (domain.Media, error) {
	return f.media, f.err
}

// ripDrive is a drive with a prepared directory and a count of ejections.
type ripDrive struct {
	root string

	mu        sync.Mutex
	present   bool
	ejections int
}

func (d *ripDrive) Device() string { return "/dev/fake" }

func (d *ripDrive) Present(ctx context.Context) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.present, nil
}

// Media answers what the status readout asks. The fake has no udev database,
// so it reports the same thing as Present.
func (d *ripDrive) Media(ctx context.Context) (bool, error) { return d.Present(ctx) }

func (d *ripDrive) WithMount(ctx context.Context, fn func(root string) error) error {
	return fn(d.root)
}

func (d *ripDrive) Eject(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.ejections++
	d.present = false
	return nil
}

func (d *ripDrive) ejected() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ejections
}

func testRipApp(t *testing.T, drv *ripDrive, mk *ripMakeMKV, prober fakeProber) (*App, *store.DB, config.Config) {
	t.Helper()

	cfg := config.Default()
	cfg.DBPath = filepath.Join(t.TempDir(), "test.db")
	cfg.StagingDir = filepath.Join(t.TempDir(), "staging")
	cfg.MakeMKVHome = filepath.Join(t.TempDir(), "makemkv")
	cfg.ProbeTimeout = 2 * time.Second
	cfg.InfoTimeout = 5 * time.Second
	cfg.RipTimeout = 5 * time.Second
	cfg.TMDBAPIKey = "key"

	db, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	app := NewApp(Deps{
		Config: config.NewStore(cfg),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store:  db,
		Drive:  drv,
		Drivers: Drivers{
			MakeMKV: mk,
			Prober:  prober,
		},
		Bus: event.New(),
	})
	return app, db, cfg
}

func runApp(t *testing.T, app *App) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- app.Run(ctx) }()
	return func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("App.Run: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("App.Run did not stop")
		}
	}
}

func mapMovie(t *testing.T, db *store.DB, discID string, mainSource string) {
	t.Helper()
	titles, err := db.Titles(context.Background(), discID)
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	decision := store.DiscMapping{
		Kind:          domain.KindMovie,
		Title:         "Heat",
		Year:          1995,
		SelectionRule: "+sel:all",
		State:         domain.DiscReady,
		Reason:        domain.ReasonNone,
	}
	for _, title := range titles {
		entry := store.TitleMapping{ID: title.ID, Role: domain.RoleIgnore}
		if title.SourceFileName == mainSource {
			entry.Role = domain.RoleMain
			entry.OutPath = "/movies/Heat (1995)/Heat (1995).mkv"
		}
		decision.Titles = append(decision.Titles, entry)
	}
	if err := db.SaveMapping(context.Background(), discID, decision); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}
}

func waitForTitleRip(t *testing.T, db *store.DB, discID string, want domain.RipState) *domain.Title {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		titles, err := db.Titles(context.Background(), discID)
		if err != nil {
			t.Fatalf("Titles: %v", err)
		}
		for i := range titles {
			if titles[i].Role != domain.RoleMain && titles[i].Role != domain.RoleEpisode {
				continue
			}
			if titles[i].Rip == want {
				return &titles[i]
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no title reached rip state %q", want)
	return nil
}

func waitForEjections(t *testing.T, drv *ripDrive, want int) {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if drv.ejected() >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the drive was ejected %d times, want %d", drv.ejected(), want)
}

func testRipInfo() (scan, rip domain.DiscInfo) {
	mainTrack := domain.TitleInfo{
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
	}
	extraTrack := domain.TitleInfo{
		Index:          1,
		SourceFileName: "A1",
		Duration:       80 * time.Second,
		SizeBytes:      72419328,
		Chapters:       5,
		SegmentMap:     []string{"1", "2", "3", "4", "5"},
	}

	scan = domain.DiscInfo{Name: "TESTDISC", Titles: []domain.TitleInfo{mainTrack, extraTrack}}
	rip = scan
	// Titles is a slice, so the copy above still shares it with scan.
	rip.Titles = append([]domain.TitleInfo(nil), scan.Titles...)
	// A second info run would report a different index for the same source
	// name. The rip must not need that run.
	rip.Titles[0].Index = 7
	return scan, rip
}

func TestRipperRipsTheMappedTitleAndEjects(t *testing.T) {
	root := writeDiscTree(t)
	scanInfo, ripInfo := testRipInfo()
	mk := &ripMakeMKV{scanInfo: scanInfo, ripInfo: ripInfo}
	drv := &ripDrive{root: root, present: true}
	prober := fakeProber{media: domain.Media{
		Duration:  55*time.Minute + 12*time.Second,
		SizeBytes: 100,
		Tracks: []domain.Track{
			{Kind: domain.TrackVideo},
			{Kind: domain.TrackAudio, Language: "ger", Channels: 2},
		},
	}}
	app, db, cfg := testRipApp(t, drv, mk, prober)
	stop := runApp(t, app)
	defer stop()

	discs := waitForDiscs(t, db, 1)
	discID := discs[0].ID
	mapMovie(t, db, discID, "C1")
	app.Wake()

	title := waitForTitleRip(t, db, discID, domain.RipDone)
	if title.RipPath == "" {
		t.Fatal("the ripped path was not recorded")
	}
	if _, err := os.Stat(title.RipPath); err != nil {
		t.Fatalf("the ripped file does not exist: %v", err)
	}
	if title.Media == nil || title.Media.Duration != 55*time.Minute+12*time.Second {
		t.Errorf("the probe result was not stored: %+v", title.Media)
	}
	if title.RipAttempt != 1 {
		t.Errorf("attempt = %d, want 1", title.RipAttempt)
	}
	if title.RipLogPath == "" {
		t.Error("the rip log path was not recorded")
	} else if content, err := os.ReadFile(title.RipLogPath); err != nil || len(content) == 0 {
		t.Errorf("the rip log is missing or empty: %v", err)
	}

	infoCalls, _, index, name := mk.calls()
	if infoCalls != 1 {
		t.Errorf("MakeMKV info ran %d times, want once: the analysis run already read the disc", infoCalls)
	}
	if index != 0 {
		t.Errorf("the rip used title index %d, want the index from the analysis run", index)
	}
	if name != "C1" {
		t.Errorf("the rip used source name %q, want C1", name)
	}

	settings, err := os.ReadFile(makemkv.SettingsPath(cfg.MakeMKVHome))
	if err != nil {
		t.Fatalf("the MakeMKV settings were not written: %v", err)
	}
	if !strings.Contains(string(settings), "app_DefaultSelectionString") {
		t.Errorf("settings do not contain the selection rule: %q", settings)
	}

	disc, err := db.Disc(context.Background(), discID)
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscActive {
		t.Errorf("disc state = %q, want active while the encode is pending", disc.State)
	}

	waitForEjections(t, drv, 1)
	if got := app.currentDisc(); got != "" {
		t.Errorf("the current disc is still %q after ejection", got)
	}
}

// A disc without a stored title report has no map, so the rip stage reads the
// title list once and keeps the result for the remaining titles.
func TestRipperReadsTheTitleListWhenNoMapIsKnown(t *testing.T) {
	root := writeDiscTree(t)
	scanInfo, _ := testRipInfo()
	mk := &ripMakeMKV{scanInfo: scanInfo}
	drv := &ripDrive{root: root, present: true}
	app, _, cfg := testRipApp(t, drv, mk, fakeProber{})

	ripper := newRipper(app)
	title := domain.Title{SourceFileName: "C1"}
	for attempt := 0; attempt < 2; attempt++ {
		index, err := ripper.titleIndex(context.Background(), cfg, "disc", "/dev/fake", title, nil)
		if err != nil {
			t.Fatalf("titleIndex: %v", err)
		}
		if index != 0 {
			t.Errorf("attempt %d used index %d, want 0", attempt+1, index)
		}
	}

	if info, _, _, _ := mk.calls(); info != 1 {
		t.Errorf("MakeMKV info ran %d times, want once for two titles", info)
	}
}

func TestRipperRetriesThreeTimesAndFails(t *testing.T) {
	root := writeDiscTree(t)
	scanInfo, ripInfo := testRipInfo()
	mk := &ripMakeMKV{scanInfo: scanInfo, ripInfo: ripInfo, ripErr: errors.New("disc read error")}
	drv := &ripDrive{root: root, present: true}
	app, db, _ := testRipApp(t, drv, mk, fakeProber{})
	stop := runApp(t, app)
	defer stop()

	discs := waitForDiscs(t, db, 1)
	discID := discs[0].ID
	mapMovie(t, db, discID, "C1")
	app.Wake()

	title := waitForTitleRip(t, db, discID, domain.RipFailed)
	if title.RipAttempt != store.RipAttemptLimit {
		t.Errorf("attempt = %d, want %d", title.RipAttempt, store.RipAttemptLimit)
	}
	if !strings.Contains(title.RipError, "disc read error") {
		t.Errorf("rip error = %q", title.RipError)
	}
	if _, calls, _, _ := mk.calls(); calls != store.RipAttemptLimit {
		t.Errorf("makemkvcon was run %d times, want %d", calls, store.RipAttemptLimit)
	}

	disc, err := db.Disc(context.Background(), discID)
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscActive {
		t.Errorf("disc state = %q, want active for a failed title", disc.State)
	}
	waitForEjections(t, drv, 1)
}

func TestRipperHoldsADiscThatWouldHaveNoAudio(t *testing.T) {
	root := writeDiscTree(t)
	scanInfo, ripInfo := testRipInfo()
	// The configured default is eng and ger. A French-only title has neither.
	scanInfo.Titles[0].Tracks = []domain.Track{
		{Kind: domain.TrackVideo},
		{Kind: domain.TrackAudio, Language: "fre", Channels: 2},
	}
	ripInfo = scanInfo
	mk := &ripMakeMKV{scanInfo: scanInfo, ripInfo: ripInfo}
	drv := &ripDrive{root: root, present: true}
	app, db, _ := testRipApp(t, drv, mk, fakeProber{})
	stop := runApp(t, app)
	defer stop()

	discs := waitForDiscs(t, db, 1)
	discID := discs[0].ID
	mapMovie(t, db, discID, "C1")
	app.Wake()

	// The title goes back to pending, so the mapping can be corrected, and the
	// disc waits for the operator instead of being ejected.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		disc, err := db.Disc(context.Background(), discID)
		if err != nil {
			t.Fatalf("Disc: %v", err)
		}
		if disc.State == domain.DiscNeedsInfo && disc.Reason == domain.ReasonStreamSelection {
			titles, err := db.Titles(context.Background(), discID)
			if err != nil {
				t.Fatalf("Titles: %v", err)
			}
			if titles[0].Rip != domain.RipPending {
				t.Fatalf("held title is %s, want pending", titles[0].Rip)
			}
			if drv.ejected() != 0 {
				t.Errorf("the disc was ejected while waiting for a decision")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the disc did not go back to review")
}

func TestVerifyRip(t *testing.T) {
	title := domain.Title{SourceFileName: "C1", Duration: time.Hour}

	cases := []struct {
		name string
		got  time.Duration
		ok   bool
	}{
		{"exact", time.Hour, true},
		{"within one percent", time.Hour + 30*time.Second, true},
		{"too short", time.Hour - 2*time.Minute, false},
		{"too long", time.Hour + 2*time.Minute, false},
		{"no duration", 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := verifyRip(title, domain.Media{Duration: c.got})
			if c.ok && err != nil {
				t.Fatalf("verifyRip: %v", err)
			}
			if !c.ok && err == nil {
				t.Fatal("verifyRip accepted a mismatched duration")
			}
		})
	}
}

func keyFetcher(key string, calls *atomic.Int64) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		calls.Add(1)
		return key, nil
	}
}

func settingsOf(t *testing.T, home string) string {
	t.Helper()
	content, err := os.ReadFile(makemkv.SettingsPath(home))
	if err != nil {
		t.Fatalf("read MakeMKV settings: %v", err)
	}
	return string(content)
}

func TestRefreshMakeMKVKeyIsThrottled(t *testing.T) {
	app, _, _ := testRipApp(t, &ripDrive{present: true}, &ripMakeMKV{}, fakeProber{})
	var fetches atomic.Int64
	app.fetchKey = keyFetcher("T-test-beta", &fetches)

	ctx := context.Background()
	if err := app.RefreshMakeMKVKey(ctx); err != nil {
		t.Fatalf("first refresh: %v", err)
	}
	if err := app.RefreshMakeMKVKey(ctx); err == nil {
		t.Fatal("a second refresh was attempted immediately")
	}
	if got := fetches.Load(); got != 1 {
		t.Errorf("fetched %d times, want 1", got)
	}
}

func TestAnalyzerRefreshesARejectedKey(t *testing.T) {
	root := writeDiscTree(t)
	scanInfo, _ := testRipInfo()
	mk := &ripMakeMKV{
		scanInfo:       scanInfo,
		ripInfo:        scanInfo,
		infoErr:        makemkv.ErrKeyRejected,
		infoErrorCalls: 1,
	}
	app, db, cfg := testScanApp(t, Drivers{MakeMKV: mk}, &fakeDrive{root: root})
	var fetches atomic.Int64
	app.fetchKey = keyFetcher("T-test-beta", &fetches)

	stop := runApp(t, app)
	defer stop()

	discs := waitForDiscs(t, db, 1)
	if discs[0].ID == "" {
		t.Fatal("the disc has no id")
	}
	if got := fetches.Load(); got != 1 {
		t.Errorf("fetched the beta key %d times, want 1", got)
	}
	if got := app.ScanStatus().Error; got != "" {
		t.Errorf("the scan reported an error after refreshing the key: %s", got)
	}
	if content := settingsOf(t, cfg.MakeMKVHome); !strings.Contains(content, `app_Key = "T-test-beta"`) {
		t.Errorf("the fetched key was not stored: %q", content)
	}
}

func TestRipperRefreshesARejectedKey(t *testing.T) {
	root := writeDiscTree(t)
	scanInfo, ripInfo := testRipInfo()
	mk := &ripMakeMKV{scanInfo: scanInfo, ripInfo: ripInfo}
	var ripAttempts atomic.Int64
	mk.onRip = func(req makemkv.RipRequest) error {
		if ripAttempts.Add(1) == 1 {
			return makemkv.ErrKeyRejected
		}
		return nil
	}
	drv := &ripDrive{root: root, present: true}
	prober := fakeProber{media: domain.Media{
		Duration:  55*time.Minute + 12*time.Second,
		SizeBytes: 100,
		Tracks:    []domain.Track{{Kind: domain.TrackVideo}, {Kind: domain.TrackAudio, Language: "ger", Channels: 2}},
	}}
	app, db, cfg := testRipApp(t, drv, mk, prober)
	var fetches atomic.Int64
	app.fetchKey = keyFetcher("T-test-beta", &fetches)

	stop := runApp(t, app)
	defer stop()

	discs := waitForDiscs(t, db, 1)
	mapMovie(t, db, discs[0].ID, "C1")
	app.Wake()

	title := waitForTitleRip(t, db, discs[0].ID, domain.RipDone)
	if got := fetches.Load(); got != 1 {
		t.Errorf("fetched the beta key %d times, want 1", got)
	}
	if got := ripAttempts.Load(); got != 2 {
		t.Errorf("ran MakeMKV %d times, want 2 (one rejected key, one retry)", got)
	}
	if title.RipAttempt != 1 {
		t.Errorf("attempt = %d, want 1: a key refresh is not a failed rip", title.RipAttempt)
	}
	if content := settingsOf(t, cfg.MakeMKVHome); !strings.Contains(content, `app_Key = "T-test-beta"`) {
		t.Errorf("the fetched key was not stored: %q", content)
	}
	waitForEjections(t, drv, 1)
}

func TestRipperDoesNotReplaceAConfiguredKey(t *testing.T) {
	root := writeDiscTree(t)
	scanInfo, ripInfo := testRipInfo()
	mk := &ripMakeMKV{scanInfo: scanInfo, ripInfo: ripInfo}
	var ripAttempts atomic.Int64
	mk.onRip = func(req makemkv.RipRequest) error {
		ripAttempts.Add(1)
		return makemkv.ErrKeyRejected
	}
	drv := &ripDrive{root: root, present: true}
	app, db, cfg := testRipApp(t, drv, mk, fakeProber{})

	configured := app.Config()
	configured.MakeMKVKey = "M-operator-key"
	app.deps.Config.Set(configured)

	var fetches atomic.Int64
	app.fetchKey = keyFetcher("T-test-beta", &fetches)

	stop := runApp(t, app)
	defer stop()

	discs := waitForDiscs(t, db, 1)
	mapMovie(t, db, discs[0].ID, "C1")
	app.Wake()

	title := waitForTitleRip(t, db, discs[0].ID, domain.RipFailed)
	if got := fetches.Load(); got != 0 {
		t.Errorf("fetched the beta key %d times while a configured key was in force", got)
	}
	if got := ripAttempts.Load(); got != store.RipAttemptLimit {
		t.Errorf("ran MakeMKV %d times, want %d", got, store.RipAttemptLimit)
	}
	if !strings.Contains(title.RipError, "configured makemkv_key was rejected") {
		t.Errorf("rip error = %q", title.RipError)
	}
	content := settingsOf(t, cfg.MakeMKVHome)
	if !strings.Contains(content, `app_Key = "M-operator-key"`) {
		t.Errorf("the configured key was not written: %q", content)
	}
	if strings.Contains(content, "T-test-beta") {
		t.Errorf("a beta key replaced the configured key: %q", content)
	}
}
