package drive

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseMountedPath(t *testing.T) {
	root := t.TempDir()
	path, err := parseMountedPath("Mounted /dev/sr0 at " + root)
	if err != nil {
		t.Fatalf("parseMountedPath: %v", err)
	}
	if path != root {
		t.Fatalf("path = %q, want %q", path, root)
	}

	if _, err := parseMountedPath("no mount here"); err == nil {
		t.Fatal("parseMountedPath accepted output without a mount point")
	}
}

func TestUnescapeMountSpaces(t *testing.T) {
	got := unescapeMount(`/run/media/user/MY\040DISC`)
	if got != "/run/media/user/MY DISC" {
		t.Fatalf("unescapeMount = %q", got)
	}
}

// fakeTool installs a shell script as a helper program in a directory that is
// prepended to PATH for the test.
func fakeTool(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func prependPath(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestWithMountMountsAndUnmounts(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "MOUNTED")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	log := filepath.Join(dir, "calls.log")

	fakeTool(t, dir, "udisksctl", `
echo "$@" >> `+log+`
case "$1" in
mount) echo "Mounted /dev/fake at `+root+`" ;;
unmount) echo "Unmounted /dev/fake" ;;
esac
`)
	prependPath(t, dir)

	drv, err := Open("/dev/fake")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	var seen string
	err = drv.WithMount(context.Background(), func(mountRoot string) error {
		seen = mountRoot
		return nil
	})
	if err != nil {
		t.Fatalf("WithMount: %v", err)
	}
	if seen != root {
		t.Fatalf("callback root = %q, want %q", seen, root)
	}

	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("read calls: %v", err)
	}
	text := string(calls)
	if !strings.Contains(text, "mount -b /dev/fake --options ro") {
		t.Fatalf("mount was not called as expected: %q", text)
	}
	if !strings.Contains(text, "unmount -b /dev/fake") {
		t.Fatalf("unmount was not called after the callback: %q", text)
	}
}

func TestWithMountUnmountsWhenTheCallbackFails(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "MOUNTED")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	log := filepath.Join(dir, "calls.log")

	fakeTool(t, dir, "udisksctl", `
echo "$@" >> `+log+`
case "$1" in
mount) echo "Mounted /dev/fake at `+root+`" ;;
esac
`)
	prependPath(t, dir)

	drv, _ := Open("/dev/fake")
	callbackErr := os.ErrInvalid
	err := drv.WithMount(context.Background(), func(string) error { return callbackErr })
	if err != callbackErr {
		t.Fatalf("WithMount error = %v, want the callback error", err)
	}

	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "unmount -b /dev/fake") {
		t.Fatalf("unmount was not called after a failed callback: %q", calls)
	}
}

func TestPresentUsesBlockdev(t *testing.T) {
	dir := t.TempDir()
	fakeTool(t, dir, "blockdev", `echo 12345`)
	prependPath(t, dir)

	drv, _ := Open("/dev/not-a-block-device")
	present, err := drv.Present(context.Background())
	if err != nil {
		t.Fatalf("Present: %v", err)
	}
	if !present {
		t.Fatal("Present = false for a device with a size")
	}
}

func TestPresentReportsAnEmptyDrive(t *testing.T) {
	dir := t.TempDir()
	fakeTool(t, dir, "blockdev", `echo "blockdev: cannot open $2: No medium found" >&2; exit 1`)
	prependPath(t, dir)

	drv, _ := Open("/dev/empty")
	present, err := drv.Present(context.Background())
	if err != nil {
		t.Fatalf("Present on an empty drive: %v", err)
	}
	if present {
		t.Fatal("Present = true for a drive with no medium")
	}
}

func TestPresentReportsOtherBlockdevFailures(t *testing.T) {
	dir := t.TempDir()
	fakeTool(t, dir, "blockdev", `echo "blockdev: cannot open $2: Permission denied" >&2; exit 1`)
	prependPath(t, dir)

	drv, _ := Open("/dev/broken")
	if _, err := drv.Present(context.Background()); err == nil {
		t.Fatal("Present hid a blockdev failure that is not an empty drive")
	}
}

func TestMediaReadsTheUdevDatabase(t *testing.T) {
	cases := []struct {
		name    string
		script  string
		want    bool
		wantErr bool
	}{
		{
			name:   "disc in the drive",
			script: `printf 'ID_CDROM=1\nID_CDROM_DVD=1\nID_CDROM_MEDIA=1\n'`,
			want:   true,
		},
		{
			name:   "empty drive",
			script: `printf 'ID_CDROM=1\nID_CDROM_DVD=1\n'`,
			want:   false,
		},
		{
			name:    "not an optical drive",
			script:  `printf 'ID_FS_TYPE=ext4\n'`,
			wantErr: true,
		},
		{
			name:    "udevadm fails",
			script:  `echo "udevadm: device not found" >&2; exit 1`,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fakeTool(t, dir, "udevadm", tc.script)
			prependPath(t, dir)

			drv, _ := Open("/dev/fake")
			present, err := drv.Media(context.Background())
			if tc.wantErr {
				if err == nil {
					t.Fatal("Media hid a failure")
				}
				return
			}
			if err != nil {
				t.Fatalf("Media: %v", err)
			}
			if present != tc.want {
				t.Fatalf("Media = %v, want %v", present, tc.want)
			}
		})
	}
}

// TestMediaDoesNotAskTheDevice guards the reason Media exists: opening the
// block device makes a drive with an open tray load the disc again.
func TestMediaDoesNotAskTheDevice(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	fakeTool(t, dir, "udevadm", `printf 'ID_CDROM=1\n'`)
	fakeTool(t, dir, "blockdev", `echo "$@" >> `+log+`; echo 12345`)
	prependPath(t, dir)

	drv, _ := Open("/dev/fake")
	if _, err := drv.Media(context.Background()); err != nil {
		t.Fatalf("Media: %v", err)
	}
	if calls, err := os.ReadFile(log); err == nil {
		t.Fatalf("Media asked the device: %s", calls)
	}
}

func TestEjectRunsEject(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls.log")
	fakeTool(t, dir, "udisksctl", `echo "$@" >> `+log)
	fakeTool(t, dir, "eject", `echo "eject $@" >> `+log)
	prependPath(t, dir)

	drv, _ := Open("/dev/fake")
	if err := drv.Eject(context.Background()); err != nil {
		t.Fatalf("Eject: %v", err)
	}

	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), "/dev/fake") || !strings.Contains(string(calls), "eject") {
		t.Fatalf("eject was not called: %q", calls)
	}
}
