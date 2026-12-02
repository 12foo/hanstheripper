// Package drive talks to the optical drive: whether a disc is present,
// mounting it for hashing, and ejecting it.
//
// Mounting and ripping are exclusive: hashing needs the filesystem, while
// MakeMKV opens the block device directly. The pipeline must not have both
// open at once, which is why the interface mounts around a callback instead
// of exposing separate mount and unmount calls.
package drive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
)

// Drive is the one optical drive the system supports.
type Drive interface {
	// Device is the block device path, for example /dev/sr0.
	Device() string

	// Present reports whether a disc is in the drive. It does not attempt to
	// read or identify the disc. It asks the device itself, which opens it,
	// so it is the check for the steps that act on a disc. A status readout
	// uses Media instead.
	Present(ctx context.Context) (bool, error)

	// Media reports whether a disc is in the drive without opening it. It
	// reads the udev database, which the kernel's media-change events keep
	// current. Opening an optical device makes many drives load the tray, so
	// a readout that used Present would pull an ejected disc back in.
	Media(ctx context.Context) (bool, error)

	// WithMount mounts the disc read-only, calls fn with the mount root, and
	// unmounts it afterwards even when fn fails. fn must not outlive the
	// call.
	WithMount(ctx context.Context, fn func(root string) error) error

	// Eject ejects the disc. It fails when the drive is in use.
	Eject(ctx context.Context) error
}

type device struct {
	path string
}

var _ Drive = (*device)(nil)

// Open returns a Drive for the given block device path.
func Open(devicePath string) (Drive, error) {
	if devicePath == "" {
		return nil, fmt.Errorf("drive: device path must not be empty")
	}
	return &device{path: devicePath}, nil
}

func (d *device) Device() string { return d.path }

// Present reports whether media is in the drive. blockdev asks the device
// itself, which is the part that knows whether a disc is inserted. The sysfs
// size attribute is not used: for an optical drive it can keep the size of the
// previous disc after the media has been removed, which would lead to a mount
// attempt on an empty drive.
//
// A drive with no medium is not an error. Other failures, such as a missing
// block device, are returned.
func (d *device) Present(ctx context.Context) (bool, error) {
	out, err := run(ctx, "blockdev", "--getsize64", d.path)
	if err != nil {
		if isNoMedium(err.Error()) {
			return false, nil
		}
		return false, fmt.Errorf("drive %s: query media: %w", d.path, err)
	}
	size, parseErr := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if parseErr != nil {
		return false, fmt.Errorf("drive %s: query media: unexpected output %q", d.path, strings.TrimSpace(out))
	}
	return size > 0, nil
}

// isNoMedium recognizes the messages blockdev and the kernel use for an empty
// optical drive. The wording differs between systems, so the check covers the
// common forms rather than matching one exact string.
func isNoMedium(message string) bool {
	message = strings.ToLower(message)
	return strings.Contains(message, "no medium") ||
		strings.Contains(message, "medium not present")
}

// Media implements Drive. Only the properties are read: udevadm queries the
// database, not the drive, so an open tray stays open.
func (d *device) Media(ctx context.Context) (bool, error) {
	out, err := run(ctx, "udevadm", "info", "--query=property", "--name", d.path)
	if err != nil {
		return false, fmt.Errorf("drive %s: query media: %w", d.path, err)
	}
	present, err := parseUdevMedia(out)
	if err != nil {
		return false, fmt.Errorf("drive %s: query media: %w", d.path, err)
	}
	return present, nil
}

// parseUdevMedia reads the properties udevadm prints. ID_CDROM marks the
// device as an optical drive, and ID_CDROM_MEDIA is set only while a disc is
// in it, so a drive without that property is empty. A device the database
// does not know as an optical drive is an error rather than an empty drive:
// the answer would otherwise hide a wrong device path.
func parseUdevMedia(output string) (bool, error) {
	optical := false
	present := false
	for _, line := range strings.Split(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch key {
		case "ID_CDROM":
			optical = value != ""
		case "ID_CDROM_MEDIA":
			present = value != ""
		}
	}
	if !optical {
		return false, errors.New("the udev database does not describe it as an optical drive")
	}
	return present, nil
}

// WithMount implements Drive. An already mounted device is used where it is
// and left mounted afterwards, so the operator's own mount is not disturbed;
// a mount made here is released again.
func (d *device) WithMount(ctx context.Context, fn func(root string) error) error {
	// One mount attempt at a time. Two scans that raced would otherwise ask
	// udisks to mount the same device twice.
	mountMu.Lock()
	defer mountMu.Unlock()

	root, mounted, err := d.mountPoint()
	if err != nil {
		return err
	}
	if mounted {
		return fn(root)
	}

	root, err = d.mount(ctx)
	if err != nil {
		return err
	}
	defer func() {
		// The callback's error is the one worth reporting; a failing unmount
		// is left for the next mount attempt to notice.
		_ = d.unmount(context.WithoutCancel(ctx))
	}()
	return fn(root)
}

// mountPoint returns the mount root when the device is already mounted. It
// only reads /proc/self/mounts: a device that is not there is not mounted as
// far as this process is concerned.
func (d *device) mountPoint() (string, bool, error) {
	mounts, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		return "", false, nil
	}
	for _, line := range strings.Split(string(mounts), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if fields[0] == d.path {
			return unescapeMount(fields[1]), true, nil
		}
	}
	return "", false, nil
}

// mount mounts the device read-only with udisks and returns the mount root.
// udisks is used instead of mount(8) because it works without a root-owned
// helper when the operator's session is allowed to manage removable media.
func (d *device) mount(ctx context.Context) (string, error) {
	out, err := run(ctx, "udisksctl", "mount", "-b", d.path, "--options", "ro")
	if err != nil {
		return "", fmt.Errorf("drive %s: mount: %w", d.path, err)
	}
	root, err := parseMountedPath(out)
	if err != nil {
		return "", fmt.Errorf("drive %s: mount: %w", d.path, err)
	}
	return root, nil
}

func (d *device) unmount(ctx context.Context) error {
	if _, err := run(ctx, "udisksctl", "unmount", "-b", d.path); err != nil {
		return fmt.Errorf("drive %s: unmount: %w", d.path, err)
	}
	return nil
}

// Eject implements Drive. The disc is unmounted first, because eject fails
// while the filesystem is in use.
func (d *device) Eject(ctx context.Context) error {
	if _, mounted, err := d.mountPoint(); err == nil && mounted {
		if err := d.unmount(ctx); err != nil {
			return err
		}
	}

	if _, err := run(ctx, "eject", d.path); err != nil {
		return fmt.Errorf("drive %s: eject: %w", d.path, err)
	}
	return nil
}

// mountMu serializes mount attempts inside the process. Two scans that race
// would otherwise try to mount the same device at once.
var mountMu sync.Mutex

// run executes a helper program and returns its combined output. The output
// of these tools is short, and a failure is reported with it.
func run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	output, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(output))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return text, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), ctxErr)
		}
		if text != "" {
			return text, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, text)
		}
		return text, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return text, nil
}

// parseMountedPath reads the mount root out of udisksctl's
// "Mounted /dev/sr0 at /run/media/user/LABEL" message.
func parseMountedPath(output string) (string, error) {
	index := strings.LastIndex(output, " at ")
	if index < 0 {
		return "", fmt.Errorf("unexpected output %q", output)
	}
	root := strings.TrimSpace(output[index+len(" at "):])
	if root == "" {
		return "", fmt.Errorf("unexpected output %q", output)
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return "", fmt.Errorf("mount point %q does not exist", root)
	}
	return root, nil
}

// unescapeMount decodes the octal escapes that /proc/mounts uses for spaces
// and other characters in a path.
func unescapeMount(field string) string {
	replacer := strings.NewReplacer(
		`\040`, " ",
		`\011`, "\t",
		`\012`, "\n",
		`\134`, `\`,
	)
	return replacer.Replace(field)
}
