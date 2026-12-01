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
)

// analyzer turns a disc that is in the drive into a set of title rows.
//
// Analysis is not implemented yet: the worker mounts the disc, computes the
// identity hash, reads the MakeMKV title list, and records what it found. It
// does not look up metadata, does not decide which title is the main feature
// or which episode, and does not resolve the stream selection. The disc is
// therefore stored as needing information, with the reason "mapping", and
// every title has the role "unknown".
//
// Triggers are the startup scan and the manual scan endpoint. They are
// coalesced: a disc that is already being analyzed is not analyzed twice.
type analyzer struct {
	app *App
}

func newAnalyzer(app *App) *analyzer { return &analyzer{app: app} }

func (w *analyzer) Name() string { return "analyze" }

func (w *analyzer) Run(ctx context.Context) error {
	// A disc may already be in the drive when the server starts.
	w.app.RequestScan()

	for {
		if !w.app.beginWork() {
			if !w.app.wait(ctx) {
				return nil
			}
			continue
		}

		requested := w.app.takeScanRequest()
		if !requested {
			w.app.endWork()
			if !w.app.wait(ctx) {
				return nil
			}
			continue
		}

		err := w.scan(ctx)
		w.app.endWork()
		if err != nil {
			// A failed scan must not stop the server: the operator can fix the
			// drive or the disc and scan again. The reason is kept for the
			// interface.
			w.app.log.Error("disc scan failed", "error", err)
		}
		w.app.Wake()
	}
}

func (w *analyzer) scan(ctx context.Context) error {
	w.app.setScanRunning()
	defer w.app.setScanFinished()

	cfg := w.app.Config()
	drv := w.app.deps.Drive
	if drv == nil {
		return w.app.scanFailed(fmt.Errorf("no drive is configured"))
	}

	present, err := drv.Present(ctx)
	if err != nil {
		return w.app.scanFailed(err)
	}
	if !present {
		return w.app.scanFailed(fmt.Errorf("no disc in %s", drv.Device()))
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

	infoCtx, cancelInfo := context.WithTimeout(ctx, cfg.InfoTimeout)
	defer cancelInfo()

	logFile, logPath := openAnalyzeLog(cfg.StagingDir, ident.hash)
	if logFile != nil {
		defer logFile.Close()
	}

	info, err := w.app.MakeMKV().Info(infoCtx, drv.Device(), logFile)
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
	hash   string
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

	label, _, err := discid.Metadata(root, format)
	if err != nil {
		return discIdentity{}, err
	}

	hash, err := discid.Hash(root, format)
	if err != nil {
		return discIdentity{}, err
	}
	return discIdentity{format: format, label: label, hash: hash}, nil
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
