package makemkv

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/execx"
)

// ripRunner simulates makemkvcon writing one file into the destination.
type ripRunner struct {
	outName string
	lines   []string
	stderr  []string
	exit    int
	err     error
	gotCmd  execx.Cmd
	ran     bool
}

func (r *ripRunner) Run(ctx context.Context, cmd execx.Cmd, sink execx.Sink) (execx.Exit, error) {
	r.gotCmd = cmd
	r.ran = true
	if r.outName != "" {
		// The last argument is the destination directory.
		dir := cmd.Args[len(cmd.Args)-1]
		path := filepath.Join(dir, r.outName)
		if err := os.WriteFile(path, []byte("mkv"), 0o644); err != nil {
			return execx.Exit{}, err
		}
	}
	for _, line := range r.lines {
		sink.Stdout([]byte(line))
	}
	for _, line := range r.stderr {
		sink.Stderr([]byte(line))
	}
	return execx.Exit{Code: r.exit}, r.err
}

func ripDriver(t *testing.T, runner execx.Runner) Driver {
	t.Helper()
	path := fakeBinary(t, t.TempDir(), "makemkvcon", "true")
	return New(runner, Options{Binary: path, Home: t.TempDir()})
}

func TestRipRunsOneTitle(t *testing.T) {
	runner := &ripRunner{
		outName: "title_t00.mkv",
		lines: []string{
			`CINFO:1,6206,"DVD disc"`,
			`PRGV:0,0,65536`,
			`PRGV:32768,32768,65536`,
			`PRGV:65536,65536,65536`,
		},
	}
	driver := ripDriver(t, runner)
	outDir := filepath.Join(t.TempDir(), "title")

	var progress []domain.Progress
	var log strings.Builder
	result, err := driver.Rip(context.Background(), RipRequest{
		Dev:            "/dev/sr0",
		TitleIndex:     3,
		SourceFileName: "C1",
		Duration:       time.Hour,
		OutDir:         outDir,
		Log:            &log,
		Progress:       func(p domain.Progress) { progress = append(progress, p) },
	})
	if err != nil {
		t.Fatalf("Rip: %v", err)
	}
	if result.Path != filepath.Join(outDir, "title_t00.mkv") {
		t.Errorf("path = %q", result.Path)
	}
	if result.SizeBytes != 3 {
		t.Errorf("size = %d, want 3", result.SizeBytes)
	}
	if !runner.ran {
		t.Fatal("Rip did not run makemkvcon")
	}
	args := strings.Join(runner.gotCmd.Args, " ")
	for _, want := range []string{"mkv", "dev:/dev/sr0", " 3 ", outDir, "--minlength=0"} {
		if !strings.Contains(" "+args+" ", want) {
			t.Errorf("arguments %q do not contain %q", args, want)
		}
	}
	if !strings.Contains(log.String(), "CINFO") || !strings.Contains(log.String(), "PRGV") {
		t.Errorf("log does not contain the robot output: %q", log.String())
	}

	if len(progress) != 3 {
		t.Fatalf("got %d progress reports, want 3", len(progress))
	}
	if progress[1].Done != 30*time.Minute || progress[1].Total != time.Hour {
		t.Errorf("middle progress = %+v, want 30m of 1h", progress[1])
	}
	if progress[2].Fraction() != 1 {
		t.Errorf("final progress = %v, want complete", progress[2].Fraction())
	}
}

func TestRipReportsANonZeroExit(t *testing.T) {
	runner := &ripRunner{
		outName: "title_t00.mkv",
		exit:    2,
		stderr:  []string{"IFO file is damaged", "can't read the disc"},
	}
	driver := ripDriver(t, runner)

	_, err := driver.Rip(context.Background(), RipRequest{
		Dev: "/dev/sr0", TitleIndex: 1, OutDir: t.TempDir(),
	})
	if err == nil {
		t.Fatal("Rip accepted a non-zero exit status")
	}
	if !strings.Contains(err.Error(), "status 2") {
		t.Fatalf("error = %v", err)
	}
	if !strings.Contains(err.Error(), "IFO file is damaged") || !strings.Contains(err.Error(), "can't read the disc") {
		t.Fatalf("error does not carry the stderr tail: %v", err)
	}
}

func TestRipReportsNoOutput(t *testing.T) {
	driver := ripDriver(t, &ripRunner{})

	_, err := driver.Rip(context.Background(), RipRequest{
		Dev: "/dev/sr0", TitleIndex: 1, OutDir: t.TempDir(),
	})
	if err == nil {
		t.Fatal("Rip accepted a run that wrote no file")
	}
	if !strings.Contains(err.Error(), "no MKV file") {
		t.Fatalf("error = %v", err)
	}
}

func TestRipReportsAmbiguousOutput(t *testing.T) {
	runner := &ripRunner{outName: "first.mkv"}
	driver := ripDriver(t, runner)
	outDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(outDir, "second.mkv"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	_, err := driver.Rip(context.Background(), RipRequest{
		Dev: "/dev/sr0", TitleIndex: 1, OutDir: outDir,
	})
	if err == nil {
		t.Fatal("Rip accepted two output files")
	}
	if !strings.Contains(err.Error(), "2 MKV files") {
		t.Fatalf("error = %v", err)
	}
}

func TestWriteSettingsCreatesTheFile(t *testing.T) {
	home := t.TempDir()
	if err := WriteSettings(Options{Home: home}, "+sel:all", ""); err != nil {
		t.Fatalf("WriteSettings: %v", err)
	}

	path := SettingsPath(home)
	if path != filepath.Join(home, ".MakeMKV", "settings.conf") {
		t.Fatalf("SettingsPath = %q", path)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	if !strings.Contains(string(content), `app_DefaultSelectionString = "+sel:all"`) {
		t.Fatalf("settings = %q", content)
	}
}

func TestWriteSettingsKeepsOtherSettings(t *testing.T) {
	home := t.TempDir()
	path := SettingsPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	original := "# header\n\napp_Key = \"secret\"\napp_DefaultSelectionString = \"old\"\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	if err := WriteSettings(Options{Home: home}, "+sel:all,-sel:audio", ""); err != nil {
		t.Fatalf("WriteSettings: %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !strings.Contains(string(content), `app_Key = "secret"`) {
		t.Fatalf("the registration key was lost: %q", content)
	}
	if strings.Contains(string(content), `"old"`) {
		t.Fatalf("the old rule was not replaced: %q", content)
	}
	if !strings.Contains(string(content), `app_DefaultSelectionString = "+sel:all,-sel:audio"`) {
		t.Fatalf("the new rule is missing: %q", content)
	}
	if strings.Count(string(content), "app_DefaultSelectionString") != 1 {
		t.Fatalf("the key appears more than once: %q", content)
	}
}

func TestWriteSettingsWritesTheConfiguredKey(t *testing.T) {
	home := t.TempDir()
	if err := WriteSettings(Options{Home: home}, "+sel:all", "M-operator-key"); err != nil {
		t.Fatalf("WriteSettings: %v", err)
	}

	content, err := os.ReadFile(SettingsPath(home))
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	if !strings.Contains(string(content), `app_Key = "M-operator-key"`) {
		t.Fatalf("settings = %q", content)
	}

	// An empty key leaves the stored key alone, which is what makes a scraped
	// beta key survive the next selection-rule write.
	if err := WriteSettings(Options{Home: home}, "+sel:all,-sel:audio", ""); err != nil {
		t.Fatalf("WriteSettings without a key: %v", err)
	}
	content, err = os.ReadFile(SettingsPath(home))
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	if !strings.Contains(string(content), `app_Key = "M-operator-key"`) {
		t.Fatalf("the key was lost: %q", content)
	}
}

func TestWriteSettingsRejectsANewlineInTheKey(t *testing.T) {
	if err := WriteSettings(Options{Home: t.TempDir()}, "+sel:all", "key\nother"); err == nil {
		t.Fatal("WriteSettings accepted a key with a line break")
	}
}

func TestWriteSettingsRejectsAnEmptyHome(t *testing.T) {
	if err := WriteSettings(Options{}, "+sel:all", ""); err == nil {
		t.Fatal("WriteSettings accepted an empty home")
	}
}
