// Command hanstheripper is the server and the udev hook client.
//
// It is one binary with two jobs. `serve` runs the pipeline and the HTTP
// interface. `hook` is what the udev rule calls: it turns a device name into a
// request to the running server, which keeps the udev rule free of logic.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"hanstheripper/internal/api"
	"hanstheripper/internal/config"
	"hanstheripper/internal/drive"
	"hanstheripper/internal/event"
	"hanstheripper/internal/execx"
	"hanstheripper/internal/exedir"
	"hanstheripper/internal/ffmpeg"
	"hanstheripper/internal/makemkv"
	"hanstheripper/internal/pipeline"
	"hanstheripper/internal/store"
	"hanstheripper/internal/sysstat"
	"hanstheripper/internal/tmdb"
)

// defaultConfigPath is the configuration file beside the executable. The
// file does not have to exist: the server starts from config.Default.
func defaultConfigPath() string {
	return filepath.Join(exedir.Dir(), "hanstheripper.toml")
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintf(os.Stderr, "hanstheripper: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return runServe(nil)
	}
	switch args[0] {
	case "serve":
		return runServe(args[1:])
	case "hook":
		return runHook(args[1:])
	case "config":
		return runConfig(args[1:])
	default:
		return usageError()
	}
}

func usageError() error {
	return errors.New(`unexpected command

usage: hanstheripper [command] [flags]

With no command, the server runs with its default configuration.

commands:
  serve    run the pipeline and the HTTP interface (default)
  hook     report a disc insertion to a running server (called by udev)
  config   configuration helper

run "hanstheripper <command> -h" for the flags of a command`)
}

func newLogger(level slog.Level) *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}

// parseLogLevel turns the -log-level value into a level. An unknown name is an
// error rather than a fallback, because a typo in a unit file would otherwise
// silently keep the default verbosity.
func parseLogLevel(name string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("serve: unknown log level %q, expected debug, info, warn, or error", name)
	}
}

func runServe(args []string) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	configPath := flags.String("config", defaultConfigPath(), "path to the configuration file")
	addr := flags.String("addr", "127.0.0.1:8383", "HTTP listen address")
	devicePath := flags.String("device", "", "optical drive block device, overriding the configuration")
	logLevel := flags.String("log-level", "info", "log verbosity: debug, info, warn, or error")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("serve: unexpected arguments: %s", strings.Join(flags.Args(), " "))
	}

	level, err := parseLogLevel(*logLevel)
	if err != nil {
		return err
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}

	if *devicePath != "" {
		cfg.Drive = *devicePath
	}

	logger := newLogger(level)
	logger.Info("configuration loaded", "path", *configPath, "device", cfg.Drive)
	if cfg.TMDBAPIKey == "" {
		logger.Warn("no TMDB API key configured; disc analysis cannot look up metadata",
			"hint", "set it in the configuration view of the web interface")
	}

	db, err := store.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer db.Close()

	drv, err := drive.Open(cfg.Drive)
	if err != nil {
		return err
	}

	buildDrivers := func(cfg config.Config) pipeline.Drivers {
		makeMKV := makemkv.New(execx.ExecRunner{}, makemkv.Options{Binary: cfg.MakeMKVCon, Home: cfg.MakeMKVHome})
		if err := makeMKV.IsReady(); err != nil {
			logger.Warn("makemkvcon is not ready", "path", cfg.MakeMKVCon, "error", err)
		}
		prober := ffmpeg.NewProber(execx.ExecRunner{}, ffmpeg.Options{Binary: cfg.FFprobe})
		if err := prober.IsReady(); err != nil {
			logger.Warn("ffprobe is not ready", "path", cfg.FFprobe, "error", err)
		}
		encoder := ffmpeg.NewEncoder(execx.ExecRunner{}, prober, ffmpeg.Options{Binary: cfg.FFmpeg})
		if err := encoder.IsReady(); err != nil {
			logger.Warn("ffmpeg is not ready", "path", cfg.FFmpeg, "error", err)
		}

		return pipeline.Drivers{
			MakeMKV:  makeMKV,
			Prober:   prober,
			Encoder:  encoder,
			Metadata: tmdb.New(cfg.TMDBAPIKey),
		}
	}

	cfgStore := config.NewStore(cfg)
	app := pipeline.NewApp(pipeline.Deps{
		Config:       cfgStore,
		Logger:       logger,
		Store:        db,
		Drive:        drv,
		Drivers:      buildDrivers(cfg),
		BuildDrivers: buildDrivers,
		Bus:          event.New(),
	})

	// The signal context is created before the handler, because the event
	// stream handler observes it to return when the process winds down.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Addr: *addr,
		Handler: api.New(api.Options{
			App:        app,
			Config:     cfgStore,
			ConfigPath: *configPath,
			Store:      db,
			System:     sysstat.New(sysstat.Options{}),
			// The stream handler returns when this fires, which is what lets
			// Shutdown finish instead of waiting for its deadline while a
			// browser holds the event stream open.
			Shutdown: ctx.Done(),
		}),
		ReadHeaderTimeout: 5 * time.Second,
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 2)

	wg.Add(2)
	go func() {
		defer wg.Done()
		errCh <- app.Run(ctx)
	}()
	go func() {
		defer wg.Done()
		logger.Info("http listening", "addr", *addr)
		err := srv.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		errCh <- err
	}()

	var firstErr error
	select {
	case <-ctx.Done():
		logger.Info("shutdown requested")
	case firstErr = <-errCh:
		stop()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && firstErr == nil {
		firstErr = err
	}
	wg.Wait()

	if firstErr != nil {
		return firstErr
	}
	logger.Info("shutdown complete")
	return nil
}

func runHook(args []string) error {
	flags := flag.NewFlagSet("hook", flag.ContinueOnError)
	baseURL := flags.String("addr", "http://127.0.0.1:8383", "base URL of the running server")
	device := flags.String("device", "", "device reported by udev")
	if err := flags.Parse(args); err != nil {
		return err
	}

	// The udev rule passes the kernel name (sr0) as an argument, because %k is
	// what udev substitutes without path mangling. Accept both a bare name and
	// a full path.
	dev := *device
	if flags.NArg() > 1 {
		return fmt.Errorf("hook: expected at most one device argument, got %q", flags.Args())
	}
	if flags.NArg() == 1 {
		dev = flags.Arg(0)
	}
	if dev == "" {
		return errors.New("hook: device is required as -device or as an argument")
	}
	if !strings.HasPrefix(dev, "/") {
		dev = "/dev/" + dev
	}

	body, err := json.Marshal(map[string]string{"device": dev})
	if err != nil {
		return err
	}
	base := strings.TrimRight(*baseURL, "/")
	if !strings.Contains(base, "://") {
		base = "http://" + base
	}
	url := base + "/api/hook/disc-inserted"
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("hook: %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		message, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("hook: %s: %s: %s", url, resp.Status, strings.TrimSpace(string(message)))
	}
	return nil
}

func runConfig(args []string) error {
	if len(args) == 0 {
		return errors.New(`config: expected "init" or "check"`)
	}
	switch args[0] {
	case "init":
		return runConfigInit(args[1:])
	case "check":
		return runConfigCheck(args[1:])
	default:
		return fmt.Errorf("config: unknown command %q, expected init or check", args[0])
	}
}

func runConfigInit(args []string) error {
	flags := flag.NewFlagSet("config init", flag.ContinueOnError)
	out := flags.String("out", "-", `output path, "-" for standard output`)
	force := flags.Bool("force", false, "overwrite an existing file")
	if err := flags.Parse(args); err != nil {
		return err
	}

	cfg := config.Default()

	if *out == "-" {
		var buf bytes.Buffer
		if err := config.Write(&buf, cfg); err != nil {
			return err
		}
		_, err := os.Stdout.Write(buf.Bytes())
		return err
	}

	if !*force {
		if _, err := os.Stat(*out); err == nil {
			return fmt.Errorf("config init: %s exists, use -force to overwrite it", *out)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return err
	}
	return config.WriteFile(*out, cfg)
}

func runConfigCheck(args []string) error {
	flags := flag.NewFlagSet("config check", flag.ContinueOnError)
	configPath := flags.String("config", defaultConfigPath(), "path to the configuration file")
	if err := flags.Parse(args); err != nil {
		return err
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}

	names := make([]string, len(cfg.AudioTargets))
	for i, target := range cfg.AudioTargets {
		def := ""
		if target.Default {
			def = " (default)"
		}
		names[i] = fmt.Sprintf("%s %dch%s", target.Codec, target.Channels, def)
	}

	fmt.Printf("configuration %s is valid\n", *configPath)
	fmt.Printf("  db_path        %s\n", cfg.DBPath)
	fmt.Printf("  staging_dir    %s\n", cfg.StagingDir)
	fmt.Printf("  movies_root    %s\n", cfg.MoviesRoot)
	fmt.Printf("  tv_root        %s\n", cfg.TVRoot)
	fmt.Printf("  audio_langs    %s\n", strings.Join(cfg.AudioLangs, ", "))
	fmt.Printf("  subtitle_langs %s\n", strings.Join(cfg.SubtitleLangs, ", "))
	fmt.Printf("  audio_targets  %s\n", strings.Join(names, ", "))
	fmt.Printf("  encode_workers %d\n", cfg.EncodeWorkers)
	return nil
}
