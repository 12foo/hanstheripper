// Package discid identifies a disc by the content of its navigation files.
//
// The navigation files are not encrypted by CSS or AACS, so the hash can be
// computed from a read-only mount without a decryption key and without the
// MakeMKV version influencing the result. The hash is the primary key of the
// disc record, so it must only change when the disc content changes.
package discid

import (
	"fmt"

	"hanstheripper/internal/domain"
	"hanstheripper/internal/stub"
)

// Format inspects a mounted disc and reports its format. Media that is not a
// video disc (audio CD, data disc) is reported as domain.FormatUnknown; it is
// for the caller to decide that this means rejection.
func Format(root string) (domain.Format, error) {
	return domain.FormatUnknown, fmt.Errorf("discid: detect format of %s: %w", root, stub.ErrNotImplemented)
}

// Metadata returns the volume label and, on Blu-ray, the disc name from
// BDMV/META/DL. Both are used only as candidates for the metadata search and
// for display; neither is part of the disc identity.
func Metadata(root string, format domain.Format) (label string, discName string, err error) {
	return "", "", fmt.Errorf("discid: read metadata of %s: %w", root, stub.ErrNotImplemented)
}

// Hash returns the hex SHA-256 over the sorted navigation files of the disc.
// The navigation files are the .IFO files in VIDEO_TS for a DVD, and
// BDMV/index.bdmv, BDMV/MovieObject.bdmv, and the .mpls files in BDMV/PLAYLIST
// for a Blu-ray.
func Hash(root string, format domain.Format) (string, error) {
	return "", fmt.Errorf("discid: hash %s: %w", root, stub.ErrNotImplemented)
}
