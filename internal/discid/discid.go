// Package discid identifies a disc by the content of its navigation files.
//
// The navigation files are not encrypted by CSS or AACS, so the hash can be
// computed from a read-only mount without a decryption key and without the
// MakeMKV version influencing the result. The hash is the primary key of the
// disc record, so it must only change when the disc content changes.
package discid

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"hanstheripper/internal/domain"
)

// Format inspects a mounted disc and reports its format. Media that is not a
// video disc (audio CD, data disc) is reported as domain.FormatUnknown; it is
// for the caller to decide that this means rejection.
func Format(root string) (domain.Format, error) {
	dvd := filepath.Join(root, "VIDEO_TS", "VIDEO_TS.IFO")
	if existsFold(dvd) {
		return domain.FormatDVD, nil
	}

	bluray := filepath.Join(root, "BDMV", "index.bdmv")
	if existsFold(bluray) {
		return domain.FormatBluRay, nil
	}

	return domain.FormatUnknown, nil
}

// Metadata returns the volume label and, on Blu-ray, the disc name from
// BDMV/META/DL. Both are used only as candidates for the metadata search and
// for display; neither is part of the disc identity.
//
// The label is taken from the name of the mount root, which is what udisks
// names after the volume label. When the disc is mounted by other means this
// is just a directory name, so the caller may prefer the name that MakeMKV
// reports for the disc.
func Metadata(root string, format domain.Format) (label string, discName string, err error) {
	label = filepath.Base(strings.TrimRight(root, string(filepath.Separator)))
	if label == "." || label == string(filepath.Separator) {
		label = ""
	}

	if format != domain.FormatBluRay {
		return label, "", nil
	}

	discName, err = blurayDiscName(root)
	if err != nil {
		return label, "", err
	}
	return label, discName, nil
}

// blurayDiscName reads the authoring text from the Blu-ray metadata
// directory. The file is optional: many discs ship no META/DL at all.
func blurayDiscName(root string) (string, error) {
	dir, err := findDir(filepath.Join(root, "BDMV"), "META")
	if err != nil {
		return "", nil
	}
	dir, err = findDir(dir, "DL")
	if err != nil {
		return "", nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", nil
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".xml") {
			continue
		}
		content, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		if name := xmlElementText(string(content), "name"); name != "" {
			return name, nil
		}
	}
	return "", nil
}

// xmlElementText returns the text of the first element with the given local
// name, so that the namespace prefix the disc uses does not matter.
func xmlElementText(document, local string) string {
	decoder := xml.NewDecoder(strings.NewReader(document))
	for {
		token, err := decoder.Token()
		if err != nil {
			return ""
		}
		start, ok := token.(xml.StartElement)
		if !ok || !strings.EqualFold(start.Name.Local, local) {
			continue
		}
		var value string
		if err := decoder.DecodeElement(&value, &start); err != nil {
			return ""
		}
		return strings.TrimSpace(value)
	}
}

// Hash returns the hex SHA-256 over the sorted navigation files of the disc.
// The navigation files are the .IFO files in VIDEO_TS for a DVD, and
// BDMV/index.bdmv, BDMV/MovieObject.bdmv, and the .mpls files in BDMV/PLAYLIST
// for a Blu-ray.
//
// The digest is computed over one line per file, each line being the relative
// path, a NUL byte, the hex SHA-256 of the file content, and a newline, with
// the lines ordered by relative path. The order makes the result independent
// of the order the filesystem returns entries in.
func Hash(root string, format domain.Format) (string, error) {
	files, err := navigationFiles(root, format)
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", fmt.Errorf("discid: %s has no navigation files for format %s", root, format)
	}

	type entry struct {
		path string
		sum  [sha256.Size]byte
	}

	entries := make([]entry, 0, len(files))
	for _, file := range files {
		relative, err := filepath.Rel(root, file)
		if err != nil {
			return "", fmt.Errorf("discid: %s: %w", file, err)
		}
		sum, err := fileHash(file)
		if err != nil {
			return "", err
		}
		entries = append(entries, entry{path: path.Clean(filepath.ToSlash(relative)), sum: sum})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].path < entries[j].path })

	outer := sha256.New()
	for _, item := range entries {
		io.WriteString(outer, item.path)
		outer.Write([]byte{0})
		io.WriteString(outer, hex.EncodeToString(item.sum[:]))
		outer.Write([]byte{'\n'})
	}
	return hex.EncodeToString(outer.Sum(nil)), nil
}

func navigationFiles(root string, format domain.Format) ([]string, error) {
	switch format {
	case domain.FormatDVD:
		dir, err := findDir(root, "VIDEO_TS")
		if err != nil {
			return nil, fmt.Errorf("discid: %s: no VIDEO_TS directory", root)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, fmt.Errorf("discid: read %s: %w", dir, err)
		}

		var files []string
		for _, entry := range entries {
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".ifo") {
				continue
			}
			files = append(files, filepath.Join(dir, entry.Name()))
		}
		return files, nil

	case domain.FormatBluRay:
		bdmv, err := findDir(root, "BDMV")
		if err != nil {
			return nil, fmt.Errorf("discid: %s: no BDMV directory", root)
		}

		var files []string
		for _, name := range []string{"index.bdmv", "MovieObject.bdmv"} {
			if file, ok := findFile(bdmv, name); ok {
				files = append(files, file)
			}
		}

		playlists, err := findDir(bdmv, "PLAYLIST")
		if err != nil {
			return files, nil
		}
		entries, err := os.ReadDir(playlists)
		if err != nil {
			return nil, fmt.Errorf("discid: read %s: %w", playlists, err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".mpls") {
				continue
			}
			files = append(files, filepath.Join(playlists, entry.Name()))
		}
		return files, nil

	default:
		return nil, fmt.Errorf("discid: cannot hash a disc of format %s", format)
	}
}

func fileHash(path string) ([sha256.Size]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return [sha256.Size]byte{}, fmt.Errorf("discid: read %s: %w", path, err)
	}
	defer file.Close()

	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return [sha256.Size]byte{}, fmt.Errorf("discid: read %s: %w", path, err)
	}

	var sum [sha256.Size]byte
	copy(sum[:], hasher.Sum(nil))
	return sum, nil
}

// findDir returns the path of a subdirectory, matching the name without
// regard to case because DVD and Blu-ray filesystems differ in how they
// present the same authored names.
func findDir(parent, name string) (string, error) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.EqualFold(entry.Name(), name) {
			return filepath.Join(parent, entry.Name()), nil
		}
	}
	return "", errors.New("not found")
}

func findFile(parent, name string) (string, bool) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.EqualFold(entry.Name(), name) {
			return filepath.Join(parent, entry.Name()), true
		}
	}
	return "", false
}

// existsFold reports whether path exists, matching the base name without
// regard to case.
func existsFold(path string) bool {
	if info, err := os.Stat(path); err == nil {
		return !info.IsDir()
	}
	dir, base := filepath.Split(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.EqualFold(entry.Name(), base) {
			return true
		}
	}
	return false
}
