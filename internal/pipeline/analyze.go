package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"hanstheripper/internal/discid"
	"hanstheripper/internal/domain"
	"hanstheripper/internal/event"
	"hanstheripper/internal/makemkv"
	"hanstheripper/internal/store"
)

// analyzer turns a disc that is in the drive into a set of title rows.
//
// The worker mounts the disc, computes the identity hash, reads the MakeMKV
// title list, and records what it found. For a new disc it then asks TMDB what
// the disc holds and applies the mapping when the metadata confirms the title
// lengths. A disc that the lookup leaves unresolved is stored as needing
// information, with the reason "mapping", and every title keeps the role
// "unknown" so the operator decides.
//
// Triggers are the startup scan and the manual scan endpoint. A request that
// arrives while a scan is queued or running is dropped, because the running
// scan reads the disc that is in the drive and a disc cannot change while it
// is being read.
type analyzer struct {
	app *App
}

func newAnalyzer(app *App) *analyzer { return &analyzer{app: app} }

func (w *analyzer) Name() string { return "analyze" }

func (w *analyzer) Run(ctx context.Context) error {
	// A disc may already be in the drive when the server starts.
	w.app.RequestScan()

	for {
		wake := w.app.wakeChan()
		if !w.app.beginWork() {
			if !w.app.waitFor(ctx, nil, wake) {
				return nil
			}
			continue
		}

		requested := w.app.takeScanRequest()
		if !requested {
			w.app.endWork()
			if !w.app.waitFor(ctx, nil, wake) {
				return nil
			}
			continue
		}

		err := w.scan(ctx)
		w.app.endScan()
		w.app.endWork()
		if err != nil {
			// A failed scan must not stop the server: the operator can fix the
			// drive or the disc and scan again. The reason is kept for the
			// interface.
			w.app.log.Error("disc scan failed", "error", err)
		}
		// A scan changes what every stage can claim: it records the disc and
		// its titles, and it makes the disc current. This is a transition, so
		// the other workers look again.
		w.app.Wake()
	}
}

func (w *analyzer) scan(ctx context.Context) error {
	cfg := w.app.Config()
	drv := w.app.deps.Drive
	if drv == nil {
		w.app.setScanRunning()
		defer w.app.setScanFinished()
		return w.app.scanFailed(fmt.Errorf("no drive is configured"))
	}

	// Analysis mounts the disc and runs MakeMKV. A rip does both as well, so
	// the two must not overlap. The token is held for the whole scan, including
	// the mount that is only needed for hashing.
	//
	// A scan that arrives while a rip is running is dropped rather than queued.
	// The disc being ripped has already been scanned and cannot change while it
	// stays in the drive, so waiting for the rip would only delay the scan until
	// it could say nothing new. A scan that is already running when the rip
	// starts still holds the token, and the rip waits for it.
	if !w.app.tryAcquireDrive() {
		w.app.log.Info("scan skipped",
			"device", drv.Device(), "reason", "the drive is busy with a rip")
		return nil
	}
	// The drive is released before the metadata lookup. TMDB does not need
	// the disc, and a rip must not wait for a network request.
	driveHeld := true
	releaseDrive := func() {
		if driveHeld {
			w.app.releaseDrive()
			driveHeld = false
		}
	}
	defer releaseDrive()

	w.app.setScanRunning()
	defer w.app.setScanFinished()

	present, err := drv.Present(ctx)
	if err != nil {
		return w.app.scanFailed(err)
	}
	if !present {
		w.app.clearCurrentDisc()
		w.app.log.Info("drive is empty", "device", drv.Device())
		return nil
	}

	// Mounting is only needed for hashing. MakeMKV reads the block device
	// directly, so the mount is released before the info run starts.
	var (
		ident    discIdentity
		mountErr error
	)
	mountCtx, cancelMount := context.WithTimeout(ctx, cfg.InfoTimeout)
	mountErr = drv.WithMount(mountCtx, func(root string) error {
		ident, err = identify(root)
		return err
	})
	cancelMount()
	if mountErr != nil {
		return w.app.scanFailed(mountErr)
	}

	// A completed disc is left in history. Scanning and ripping it again would
	// create a second set of files for one disc, so the operator has to remove
	// the history entry first. The identity is known at this point, which is
	// why the guard sits before the MakeMKV info run and before the titles are
	// written again.
	var known *domain.Disc
	if w.app.deps.Store != nil {
		stored, err := w.app.deps.Store.Disc(ctx, ident.hash)
		switch {
		case err == nil && stored.State == domain.DiscDone:
			w.app.clearCurrentDisc()
			w.app.setScanDisc(stored.ID)
			w.app.log.Info("completed disc ignored",
				"disc", stored.ID, "label", stored.Label,
				"hint", "delete the disc from history to scan and rip it again")
			return nil
		case err == nil:
			known = stored
		case !store.IsNotFound(err):
			return w.app.scanFailed(err)
		}
	}

	// A known disc already has its titles, streams, and work in the database.
	// The hash is enough to recognise it, so the MakeMKV info run and the
	// metadata lookup are skipped; only the pickup is recorded.
	if known != nil {
		now := time.Now().UTC()
		if err := w.app.deps.Store.TouchDisc(ctx, known.ID, ident.format, now); err != nil {
			return w.app.scanFailed(err)
		}
		w.app.setCurrentDisc(known.ID)
		w.app.setScanDisc(known.ID)
		releaseDrive()
		w.app.log.Info("known disc inserted again",
			"disc", known.ID, "label", known.Label, "format", ident.format)
		w.app.deps.Bus.Publish(event.Event{
			Type:   event.DiscChanged,
			DiscID: known.ID,
			At:     now,
		})
		return nil
	}

	logFile, logPath := openAnalyzeLog(cfg.StagingDir, ident.hash)
	if logFile != nil {
		defer logFile.Close()
	}

	// The selection rule and the configured key belong in settings.conf before
	// MakeMKV runs. With no configured key, an existing key, including a beta
	// key fetched earlier, is left as it is.
	if err := writeMakeMKVSettings(cfg, cfg.MakeMKVKey); err != nil {
		return w.app.scanFailed(fmt.Errorf("write the MakeMKV settings: %w", err))
	}

	info, err := infoWithKeyRefresh(ctx, w.app, cfg, drv.Device(), logFile, cfg.InfoTimeout)
	if err != nil {
		return w.app.scanFailed(fmt.Errorf("read title list: %w", err))
	}

	disc := domain.Disc{
		ID:             ident.hash,
		Format:         ident.format,
		Label:          ident.label,
		State:          domain.DiscNeedsInfo,
		Reason:         domain.ReasonMapping,
		Kind:           domain.KindUnknown,
		LastSeenAt:     time.Now().UTC(),
		AnalyzeLogPath: logPath,
	}
	// MakeMKV's name for the disc is the volume label. It is more reliable
	// than the name of the mount point, which only looks like the label by
	// accident of how udisks names its mount directories.
	if info.Name != "" {
		disc.Label = info.Name
	}

	titles := make([]domain.Title, 0, len(info.Titles))
	for i := range info.Titles {
		title := info.Titles[i]
		titles = append(titles, domain.Title{
			DiscID:         disc.ID,
			SourceFileName: title.SourceFileName,
			Duration:       title.Duration,
			SizeBytes:      title.SizeBytes,
			Role:           domain.RoleUnknown,
			Info:           &title,
			Rip:            domain.RipPending,
			Pub:            domain.PubPending,
		})
	}
	if len(titles) == 0 {
		return w.app.scanFailed(fmt.Errorf("the disc reported no titles"))
	}

	created, err := w.app.deps.Store.SaveScan(ctx, disc, titles)
	if err != nil {
		return w.app.scanFailed(err)
	}

	// MakeMKV's numeric title index is the only handle its rip command takes,
	// and it belongs to the run that produced it, so it stays in memory and is
	// never stored. Remembering this run's map lets the rip stage use it
	// instead of reading the same unchanged disc again. The entry is dropped
	// when the disc leaves the drive.
	if indexes, err := makemkv.IndexMap(info); err != nil {
		w.app.log.Warn("the title list cannot resolve rip indices",
			"disc", disc.ID, "error", err)
	} else {
		w.app.rememberTitleIndexMap(disc.ID, indexes)
	}
	// The rip worker works only on the disc that is actually in the drive.
	// A known disc inserted again is current too: its earlier rips may still
	// be unfinished.
	w.app.setCurrentDisc(disc.ID)
	releaseDrive()
	if created {
		// SaveScan inserted the rows, but the in-memory titles do not carry
		// the ids that the mapping needs. Read them back once instead of
		// making SaveScan return a second list.
		stored, err := w.app.deps.Store.Titles(ctx, disc.ID)
		if err != nil {
			w.app.log.Warn("could not read the stored titles", "disc", disc.ID, "error", err)
		} else if len(stored) == len(titles) {
			titles = stored
			w.lookupMetadata(ctx, disc, info, ident, titles, cfg, logFile)
		}
	}
	if !created {
		// The disc content is already known. Its titles and their work are
		// kept as they are; only the label and the last-seen time were
		// refreshed, so there is nothing to hand to the interface beyond the
		// reminder that this disc was seen before.
		w.app.log.Info("known disc inserted again",
			"disc", disc.ID, "label", disc.Label, "titles", len(titles))
	} else {
		w.app.log.Info("disc scanned",
			"disc", disc.ID, "label", disc.Label, "format", disc.Format, "titles", len(titles))
	}

	w.app.setScanDisc(disc.ID)
	w.app.deps.Bus.Publish(event.Event{
		Type:   event.DiscChanged,
		DiscID: disc.ID,
		At:     time.Now(),
	})
	return nil
}

// discIdentity is what can be learned about a disc while it is mounted.
type discIdentity struct {
	format domain.Format
	label  string
	// discName is the authoring text from a Blu-ray's META/DL directory. It
	// is empty for a DVD and for a Blu-ray that carries no metadata.
	discName string
	hash     string
}

// identify computes the disc identity from a mounted disc. A disc that is not
// a video disc is rejected here, before anything is recorded: the design has
// no record for media the pipeline does not process.
func identify(root string) (discIdentity, error) {
	format, err := discid.Format(root)
	if err != nil {
		return discIdentity{}, err
	}
	if format == domain.FormatUnknown {
		return discIdentity{}, fmt.Errorf("%s is not a video disc", root)
	}

	label, discName, err := discid.Metadata(root, format)
	if err != nil {
		return discIdentity{}, err
	}

	hash, err := discid.Hash(root, format)
	if err != nil {
		return discIdentity{}, err
	}
	return discIdentity{format: format, label: label, discName: discName, hash: hash}, nil
}

// openAnalyzeLog creates the per-disc analysis log. A log that cannot be
// written is not a reason to skip the scan, so a failure is reported as a nil
// file and no path.
func openAnalyzeLog(stagingDir, discID string) (*os.File, string) {
	if stagingDir == "" || discID == "" {
		return nil, ""
	}

	dir := filepath.Join(stagingDir, discID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, ""
	}
	path := filepath.Join(dir, "analyze.log")
	file, err := os.Create(path)
	if err != nil {
		return nil, ""
	}
	return file, path
}
