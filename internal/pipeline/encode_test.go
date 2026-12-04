package pipeline

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hanstheripper/internal/config"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/event"
	"hanstheripper/internal/ffmpeg"
	"hanstheripper/internal/store"
)

// fakeEncoder records the specs it is given and writes a placeholder file at
// the temporary name, so the worker's rename has something to move.
type fakeEncoder struct {
	mu     sync.Mutex
	calls  []ffmpeg.EncodeSpec
	result ffmpeg.EncodeResult
	err    error
}

func (f *fakeEncoder) IsReady() error                              { return nil }
func (f *fakeEncoder) Version(ctx context.Context) (string, error) { return "ffmpeg fake", nil }
func (f *fakeEncoder) CheckPreset(ctx context.Context, preset ffmpeg.Preset) error {
	return nil
}

func (f *fakeEncoder) Encode(ctx context.Context, spec ffmpeg.EncodeSpec) (ffmpeg.EncodeResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, spec)
	result, err := f.result, f.err
	f.mu.Unlock()

	if err != nil {
		return ffmpeg.EncodeResult{}, err
	}
	if result.Path == "" {
		result.Path = ffmpeg.TemporaryPath(spec.Out)
	}
	if result.Media.Duration == 0 {
		result.Media.Duration = spec.Expected
	}
	if err := os.MkdirAll(filepath.Dir(result.Path), 0o755); err != nil {
		return ffmpeg.EncodeResult{}, err
	}
	if err := os.WriteFile(result.Path, []byte("encoded"), 0o644); err != nil {
		return ffmpeg.EncodeResult{}, err
	}
	return result, nil
}

func (f *fakeEncoder) specs() []ffmpeg.EncodeSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ffmpeg.EncodeSpec{}, f.calls...)
}

func testEncodeApp(t *testing.T, enc ffmpeg.Encoder) (*App, *store.DB, config.Config) {
	t.Helper()

	cfg := config.Default()
	cfg.DBPath = filepath.Join(t.TempDir(), "test.db")
	cfg.StagingDir = filepath.Join(t.TempDir(), "staging")
	cfg.MakeMKVHome = filepath.Join(t.TempDir(), "makemkv")
	cfg.AudioLangs = []string{"eng"}
	cfg.SubtitleLangs = []string{"eng"}
	cfg.ProbeTimeout = 2 * time.Second
	cfg.EncodeTimeout = 5 * time.Second

	db, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	app := NewApp(Deps{
		Config: config.NewStore(cfg),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store:  db,
		Drive:  &ripDrive{},
		Drivers: Drivers{
			Prober:  fakeProber{},
			Encoder: enc,
		},
		Bus: event.New(),
	})
	return app, db, cfg
}

// runEncoder starts only the encode worker, so the rip and analyze stages do
// not interfere with a test about encoding.
func runEncoder(t *testing.T, app *App) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- newEncoder(app, 0).Run(ctx) }()
	return func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("encode worker: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the encode worker did not stop")
		}
	}
}

func sourceMedia() domain.Media {
	return domain.Media{
		Duration:  time.Hour,
		SizeBytes: 1000,
		Tracks: []domain.Track{
			{Kind: domain.TrackVideo, Codec: "mpeg2video", Width: 1920, Height: 1080},
			{Kind: domain.TrackAudio, Codec: "ac3", Language: "eng", Channels: 2},
			{Kind: domain.TrackAudio, Codec: "dts", Language: "eng", Channels: 6, Lossless: true},
			{Kind: domain.TrackSubtitle, Codec: "subrip", Language: "eng"},
		},
		Chapters: []domain.Chapter{{Title: "Start"}, {Title: "Later", Start: time.Minute}},
	}
}

func encodedMedia() domain.Media {
	return domain.Media{
		Duration:  time.Hour,
		SizeBytes: 400,
		Tracks: []domain.Track{
			{Kind: domain.TrackVideo, Codec: "hevc", Width: 1920, Height: 1080},
			{Kind: domain.TrackAudio, Codec: "aac", Language: "eng", Channels: 2},
			{Kind: domain.TrackAudio, Codec: "ac3", Language: "eng", Channels: 6},
			{Kind: domain.TrackSubtitle, Codec: "subrip", Language: "eng"},
		},
		Chapters: []domain.Chapter{{Title: "Start"}, {Title: "Later", Start: time.Minute}},
	}
}

// prepareRippedTitle writes a mapped disc whose main title is ripped and
// returns the disc and title ids.
func prepareRippedTitle(t *testing.T, db *store.DB, cfg config.Config) (string, int64) {
	t.Helper()
	ctx := context.Background()

	disc := domain.Disc{
		ID:         "disc-1",
		Format:     domain.FormatBluRay,
		Label:      "TESTDISC",
		State:      domain.DiscNeedsInfo,
		Reason:     domain.ReasonMapping,
		Kind:       domain.KindUnknown,
		LastSeenAt: time.Now().UTC(),
	}
	titles := []domain.Title{{
		SourceFileName: "00800.mpls",
		Duration:       time.Hour,
		SizeBytes:      1000,
		Role:           domain.RoleUnknown,
		Rip:            domain.RipPending,
		Pub:            domain.PubPending,
	}}
	if _, err := db.SaveScan(ctx, disc, titles); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}
	stored, err := db.Titles(ctx, "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	decision := store.DiscMapping{
		Kind:          domain.KindMovie,
		Title:         "Heat",
		Year:          1995,
		SelectionRule: "+sel:all",
		State:         domain.DiscReady,
		Titles: []store.TitleMapping{{
			ID:      stored[0].ID,
			Role:    domain.RoleMain,
			OutPath: "/movies/Heat (1995)/Heat (1995).mkv",
		}},
	}
	if err := db.SaveMapping(ctx, "disc-1", decision); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}

	ripPath := filepath.Join(cfg.StagingDir, "disc-1", "titles",
		strconv.FormatInt(stored[0].ID, 10), "title_t00.mkv")
	if err := os.MkdirAll(filepath.Dir(ripPath), 0o755); err != nil {
		t.Fatalf("create the ripped file: %v", err)
	}
	if err := os.WriteFile(ripPath, []byte("rip"), 0o644); err != nil {
		t.Fatalf("write the ripped file: %v", err)
	}
	if err := db.SetRipped(ctx, stored[0].ID, ripPath, sourceMedia()); err != nil {
		t.Fatalf("SetRipped: %v", err)
	}
	return "disc-1", stored[0].ID
}

func waitForTitlePub(t *testing.T, db *store.DB, discID string, want domain.PubState) domain.Title {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		titles, err := db.Titles(context.Background(), discID)
		if err != nil {
			t.Fatalf("Titles: %v", err)
		}
		for _, title := range titles {
			if title.Pub == want {
				return title
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no title reached publish state %q", want)
	return domain.Title{}
}

func TestEncoderEncodesTheRippedTitle(t *testing.T) {
	enc := &fakeEncoder{result: ffmpeg.EncodeResult{Media: encodedMedia()}}
	app, db, cfg := testEncodeApp(t, enc)
	discID, titleID := prepareRippedTitle(t, db, cfg)

	stop := runEncoder(t, app)
	defer stop()
	app.Wake()

	title := waitForTitlePub(t, db, discID, domain.PubEncoded)
	if title.ID != titleID {
		t.Fatalf("encoded title %d, want %d", title.ID, titleID)
	}
	if title.PubAttempt != 0 {
		t.Errorf("attempt = %d, want 0: the publish stage gets its own attempts", title.PubAttempt)
	}
	if title.PubError != "" {
		t.Errorf("pub error = %q, want none", title.PubError)
	}
	// The stored stream list stays the probe result of the ripped file, so a
	// later re-encode reads the right source.
	if title.Media == nil || title.Media.SizeBytes != 1000 {
		t.Errorf("media = %+v, want the ripped file's probe result", title.Media)
	}

	outPath := filepath.Join(cfg.StagingDir, discID, "out", strconv.FormatInt(titleID, 10)+".mkv")
	if _, err := os.Stat(outPath); err != nil {
		t.Fatalf("the encoded file does not exist: %v", err)
	}
	if _, err := os.Stat(ffmpeg.TemporaryPath(outPath)); !os.IsNotExist(err) {
		t.Errorf("the temporary file survived the rename: %v", err)
	}
	if title.PubLogPath == "" {
		t.Error("the publish log path was not recorded")
	} else if _, err := os.Stat(title.PubLogPath); err != nil {
		t.Errorf("the publish log does not exist: %v", err)
	}

	specs := enc.specs()
	if len(specs) != 1 {
		t.Fatalf("the encoder ran %d times, want 1", len(specs))
	}
	spec := specs[0]
	if spec.Out != outPath {
		t.Errorf("out = %q, want %q", spec.Out, outPath)
	}
	if spec.In != title.RipPath {
		t.Errorf("in = %q, want the ripped file %q", spec.In, title.RipPath)
	}
	if spec.Source.Height != 1080 {
		t.Errorf("source height = %d, want 1080", spec.Source.Height)
	}
	if spec.Source.Codec == "" {
		t.Errorf("the source was not described to the encoder: %+v", spec.Source)
	}
	if spec.Expected != time.Hour {
		t.Errorf("expected duration = %s, want 1h", spec.Expected)
	}
	if !spec.MapChapters {
		t.Error("a full-length title must map the source chapters")
	}
	if spec.Preset.ID != cfg.Encode.Video.Format {
		t.Errorf("format = %q, want %q", spec.Preset.ID, cfg.Encode.Video.Format)
	}
	if len(spec.Audio) != 2 {
		t.Fatalf("got %d audio tracks, want 2", len(spec.Audio))
	}
	if spec.Audio[0].Source != 0 || spec.Audio[0].Channels != 2 || spec.Audio[0].Codec != "aac" {
		t.Errorf("stereo track = %+v", spec.Audio[0])
	}
	if spec.Audio[1].Source != 1 || spec.Audio[1].Channels != 6 || !spec.Audio[1].Default {
		t.Errorf("surround track = %+v", spec.Audio[1])
	}

	disc, err := db.Disc(context.Background(), discID)
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscActive {
		t.Errorf("disc state = %q, want active until the file is published", disc.State)
	}
}

func TestEncoderRetriesThreeTimesAndFails(t *testing.T) {
	enc := &fakeEncoder{err: errors.New("ffmpeg died")}
	app, db, cfg := testEncodeApp(t, enc)
	discID, _ := prepareRippedTitle(t, db, cfg)

	stop := runEncoder(t, app)
	defer stop()
	app.Wake()

	title := waitForTitlePub(t, db, discID, domain.PubFailed)
	if title.PubAttempt != store.PubAttemptLimit {
		t.Errorf("attempt = %d, want %d", title.PubAttempt, store.PubAttemptLimit)
	}
	if !strings.Contains(title.PubError, "ffmpeg died") {
		t.Errorf("pub error = %q", title.PubError)
	}
	if got := len(enc.specs()); got != store.PubAttemptLimit {
		t.Errorf("the encoder ran %d times, want %d", got, store.PubAttemptLimit)
	}

	disc, err := db.Disc(context.Background(), discID)
	if err != nil {
		t.Fatalf("Disc: %v", err)
	}
	if disc.State != domain.DiscActive {
		t.Errorf("disc state = %q, want active for a failed title", disc.State)
	}
}

func TestEncoderFailsWhenTheOutputDoesNotMatch(t *testing.T) {
	media := encodedMedia()
	media.Duration = 50 * time.Minute
	enc := &fakeEncoder{result: ffmpeg.EncodeResult{Media: media}}
	app, db, cfg := testEncodeApp(t, enc)
	discID, _ := prepareRippedTitle(t, db, cfg)

	stop := runEncoder(t, app)
	defer stop()
	app.Wake()

	title := waitForTitlePub(t, db, discID, domain.PubFailed)
	if !strings.Contains(title.PubError, "want 1h0m0s") {
		t.Errorf("pub error = %q, want the duration mismatch", title.PubError)
	}
	if _, err := os.Stat(filepath.Join(cfg.StagingDir, discID, "out")); err != nil {
		t.Fatalf("the staging out directory is missing: %v", err)
	}
}

func TestEncoderSkipsTheChecksWithCustomArgs(t *testing.T) {
	enc := &fakeEncoder{result: ffmpeg.EncodeResult{Media: domain.Media{
		Duration: time.Hour,
		Tracks:   []domain.Track{{Kind: domain.TrackVideo, Codec: "hevc", Height: 800}},
	}}}
	app, db, cfg := testEncodeApp(t, enc)

	custom := cfg
	custom.Encode.CustomArgs = []string{"-map", "0:v:0", "-c:v", "copy"}
	app.deps.Config.Set(custom)

	discID, _ := prepareRippedTitle(t, db, cfg)
	stop := runEncoder(t, app)
	defer stop()
	app.Wake()

	title := waitForTitlePub(t, db, discID, domain.PubEncoded)
	specs := enc.specs()
	if len(specs) != 1 {
		t.Fatalf("the encoder ran %d times, want 1", len(specs))
	}
	if len(specs[0].Audio) != 0 || specs[0].Preset.ID != "" {
		t.Errorf("custom args still produced a preset or audio tracks: %+v", specs[0])
	}

	content, err := os.ReadFile(title.PubLogPath)
	if err != nil {
		t.Fatalf("read the publish log: %v", err)
	}
	if !strings.Contains(string(content), "skipped") {
		t.Errorf("the log does not record the skipped checks: %q", content)
	}
}

func TestEncoderUsesTheTrimOfASplitRow(t *testing.T) {
	db := openTestDBForEncoding(t)
	cfg := config.Default()
	cfg.StagingDir = t.TempDir()
	ctx := context.Background()

	disc := domain.Disc{
		ID:         "disc-1",
		Format:     domain.FormatDVD,
		State:      domain.DiscNeedsInfo,
		Reason:     domain.ReasonMapping,
		LastSeenAt: time.Now().UTC(),
	}
	trim := domain.Trim{Start: 10 * time.Minute, Duration: 20 * time.Minute}
	titles := []domain.Title{{
		SourceFileName: "VTS_01",
		Duration:       50 * time.Minute,
		Role:           domain.RoleUnknown,
		Rip:            domain.RipPending,
		Pub:            domain.PubPending,
		Trim:           &trim,
	}}
	if _, err := db.SaveScan(ctx, disc, titles); err != nil {
		t.Fatalf("SaveScan: %v", err)
	}

	enc := &fakeEncoder{result: ffmpeg.EncodeResult{Media: encodedMedia()}}
	enc.result.Media.Duration = 20 * time.Minute
	app := NewApp(Deps{
		Config:  config.NewStore(cfg),
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store:   db,
		Drive:   &ripDrive{},
		Drivers: Drivers{Prober: fakeProber{}, Encoder: enc},
		Bus:     event.New(),
	})

	stored, err := db.Titles(ctx, "disc-1")
	if err != nil {
		t.Fatalf("Titles: %v", err)
	}
	if err := db.SaveMapping(ctx, "disc-1", store.DiscMapping{
		Kind: domain.KindTV, Title: "Show", Year: 2001, Season: 1,
		SelectionRule: "+sel:all", State: domain.DiscReady,
		Titles: []store.TitleMapping{{
			ID: stored[0].ID, Role: domain.RoleEpisode, Episode: 3,
			OutPath: "/tv/Show (2001)/Season 01/Show - S01E03.mkv",
		}},
	}); err != nil {
		t.Fatalf("SaveMapping: %v", err)
	}
	ripPath := filepath.Join(cfg.StagingDir, "disc-1", "titles", "1", "title.mkv")
	if err := os.MkdirAll(filepath.Dir(ripPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ripPath, []byte("rip"), 0o644); err != nil {
		t.Fatal(err)
	}
	media := sourceMedia()
	media.Duration = 50 * time.Minute
	if err := db.SetRipped(ctx, stored[0].ID, ripPath, media); err != nil {
		t.Fatalf("SetRipped: %v", err)
	}

	stop := runEncoder(t, app)
	defer stop()
	app.Wake()

	waitForTitlePub(t, db, "disc-1", domain.PubEncoded)
	specs := enc.specs()
	if len(specs) != 1 {
		t.Fatalf("the encoder ran %d times, want 1", len(specs))
	}
	if specs[0].Trim == nil || specs[0].Trim.Duration != 20*time.Minute {
		t.Errorf("trim = %+v, want the split row's range", specs[0].Trim)
	}
	if specs[0].Expected != 20*time.Minute {
		t.Errorf("expected duration = %s, want 20m", specs[0].Expected)
	}
	if specs[0].MapChapters {
		t.Error("a split row must not map the source chapters")
	}
}

func openTestDBForEncoding(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestVerifyEncode(t *testing.T) {
	title := domain.Title{SourceFileName: "C1", Duration: time.Hour, Media: mediaPtr(sourceMedia())}
	spec := ffmpeg.EncodeSpec{
		Source:   ffmpeg.Source{Codec: "h264", PixFmt: "yuv420p", Height: 1080},
		Caps:     ffmpeg.Capabilities{},
		Expected: time.Hour,
		Preset: ffmpeg.Preset{
			ID:        "hevc-sw-1080p",
			Codec:     "hevc",
			Encoder:   ffmpeg.EncoderSoftware,
			MaxHeight: 1080,
			Quality:   ffmpeg.Quality{CRF: 22, CQ: 22},
			Speed:     "medium",
		},
		Audio: []ffmpeg.AudioTrack{
			{Source: 0, Codec: "aac", Channels: 2, Bitrate: "192k", Language: "eng"},
			{Source: 1, Codec: "ac3", Channels: 6, Bitrate: "640k", Language: "eng", Default: true},
		},
		MapChapters: true,
	}

	t.Run("the expected output passes", func(t *testing.T) {
		if err := verifyEncode(title, spec, encodedMedia(), nil); err != nil {
			t.Fatalf("verifyEncode: %v", err)
		}
	})

	t.Run("a shorter duration fails", func(t *testing.T) {
		media := encodedMedia()
		media.Duration = 50 * time.Minute
		if err := verifyEncode(title, spec, media, nil); err == nil {
			t.Fatal("verifyEncode accepted a wrong duration")
		}
	})

	t.Run("an off-by-one-percent duration passes", func(t *testing.T) {
		media := encodedMedia()
		media.Duration = time.Hour + 30*time.Second
		if err := verifyEncode(title, spec, media, nil); err != nil {
			t.Fatalf("verifyEncode: %v", err)
		}
	})

	t.Run("a file without a picture fails", func(t *testing.T) {
		media := encodedMedia()
		media.Tracks = media.Tracks[1:]
		if err := verifyEncode(title, spec, media, nil); err == nil {
			t.Fatal("verifyEncode accepted a file without video")
		}
	})

	t.Run("a wrong height fails", func(t *testing.T) {
		media := encodedMedia()
		media.Tracks[0].Height = 720
		if err := verifyEncode(title, spec, media, nil); err == nil {
			t.Fatal("verifyEncode accepted a wrong picture height")
		}
	})

	t.Run("a missing audio track fails", func(t *testing.T) {
		media := encodedMedia()
		media.Tracks = append(media.Tracks[:1], media.Tracks[2:]...)
		if err := verifyEncode(title, spec, media, nil); err == nil {
			t.Fatal("verifyEncode accepted a missing audio track")
		}
	})

	t.Run("a wrong codec fails", func(t *testing.T) {
		media := encodedMedia()
		media.Tracks[1].Codec = "mp3"
		if err := verifyEncode(title, spec, media, nil); err == nil {
			t.Fatal("verifyEncode accepted a wrong audio codec")
		}
	})

	t.Run("a fewer-channel track warns", func(t *testing.T) {
		media := encodedMedia()
		media.Tracks[2].Channels = 2
		var log strings.Builder
		if err := verifyEncode(title, spec, media, &log); err != nil {
			t.Fatalf("verifyEncode: %v", err)
		}
		if !strings.Contains(log.String(), "warning") {
			t.Errorf("no warning was logged: %q", log.String())
		}
	})

	t.Run("a lost subtitle track fails", func(t *testing.T) {
		media := encodedMedia()
		media.Tracks = media.Tracks[:3]
		if err := verifyEncode(title, spec, media, nil); err == nil {
			t.Fatal("verifyEncode accepted a lost subtitle track")
		}
	})

	t.Run("lost chapters warn", func(t *testing.T) {
		media := encodedMedia()
		media.Chapters = nil
		var log strings.Builder
		if err := verifyEncode(title, spec, media, &log); err != nil {
			t.Fatalf("verifyEncode: %v", err)
		}
		if !strings.Contains(log.String(), "chapters") {
			t.Errorf("no chapter warning was logged: %q", log.String())
		}
	})

	t.Run("custom args skip the codec checks", func(t *testing.T) {
		custom := spec
		custom.CustomArgs = []string{"-c:v", "copy"}
		custom.Audio = nil
		media := domain.Media{
			Duration: time.Hour,
			Tracks:   []domain.Track{{Kind: domain.TrackVideo, Codec: "mpeg2video", Height: 576}},
		}
		var log strings.Builder
		if err := verifyEncode(title, custom, media, &log); err != nil {
			t.Fatalf("verifyEncode: %v", err)
		}
		if !strings.Contains(log.String(), "skipped") {
			t.Errorf("the skipped checks were not logged: %q", log.String())
		}
	})
}

func mediaPtr(media domain.Media) *domain.Media { return &media }
