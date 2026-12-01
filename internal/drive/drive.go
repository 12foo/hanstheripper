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
	"fmt"

	"hanstheripper/internal/stub"
)

// Drive is the one optical drive the system supports.
type Drive interface {
	// Device is the block device path, for example /dev/sr0.
	Device() string

	// Present reports whether a disc is in the drive. It does not attempt to
	// read or identify the disc.
	Present(ctx context.Context) (bool, error)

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

func (d *device) Present(ctx context.Context) (bool, error) {
	return false, fmt.Errorf("drive %s: detect: %w", d.path, stub.ErrNotImplemented)
}

func (d *device) WithMount(ctx context.Context, fn func(root string) error) error {
	return fmt.Errorf("drive %s: mount: %w", d.path, stub.ErrNotImplemented)
}

func (d *device) Eject(ctx context.Context) error {
	return fmt.Errorf("drive %s: eject: %w", d.path, stub.ErrNotImplemented)
}
