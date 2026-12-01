package discid

import (
	"os"
	"path/filepath"
	"testing"

	"hanstheripper/internal/domain"
)

func write(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func dvdTree(t *testing.T, root string) {
	t.Helper()
	write(t, filepath.Join(root, "VIDEO_TS", "VIDEO_TS.IFO"), "video manager")
	write(t, filepath.Join(root, "VIDEO_TS", "VTS_01_0.IFO"), "title set one")
	write(t, filepath.Join(root, "VIDEO_TS", "VTS_01_0.BUP"), "backup")
	write(t, filepath.Join(root, "VIDEO_TS", "VTS_01_1.VOB"), "content")
}

func TestFormatDVD(t *testing.T) {
	root := t.TempDir()
	dvdTree(t, root)

	format, err := Format(root)
	if err != nil {
		t.Fatalf("Format: %v", err)
	}
	if format != domain.FormatDVD {
		t.Fatalf("Format = %s, want dvd", format)
	}
}

func TestFormatBluRay(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "BDMV", "index.bdmv"), "index")
	write(t, filepath.Join(root, "BDMV", "PLAYLIST", "00001.mpls"), "playlist")

	format, err := Format(root)
	if err != nil {
		t.Fatalf("Format: %v", err)
	}
	if format != domain.FormatBluRay {
		t.Fatalf("Format = %s, want bluray", format)
	}
}

func TestFormatRejectsNonVideoDisc(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "track01.cdda"), "audio")

	format, err := Format(root)
	if err != nil {
		t.Fatalf("Format: %v", err)
	}
	if format != domain.FormatUnknown {
		t.Fatalf("Format = %s, want unknown", format)
	}
}

func TestHashDVDIsStableAndIgnoresContentFiles(t *testing.T) {
	first := t.TempDir()
	dvdTree(t, first)
	firstHash, err := Hash(first, domain.FormatDVD)
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if len(firstHash) != 64 {
		t.Fatalf("hash %q is not a hex SHA-256", firstHash)
	}

	// The same navigation files under a different mount point and with a
	// different .VOB must produce the same id: the label and the content files
	// are not part of the identity.
	second := t.TempDir()
	dvdTree(t, second)
	write(t, filepath.Join(second, "VIDEO_TS", "VTS_01_1.VOB"), "different content")
	secondHash, err := Hash(second, domain.FormatDVD)
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if firstHash != secondHash {
		t.Fatalf("hash changed with the mount point or the content files: %s vs %s", firstHash, secondHash)
	}
}

func TestHashChangesWithNavigationContent(t *testing.T) {
	root := t.TempDir()
	dvdTree(t, root)
	before, err := Hash(root, domain.FormatDVD)
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}

	write(t, filepath.Join(root, "VIDEO_TS", "VTS_01_0.IFO"), "title set one, changed")
	after, err := Hash(root, domain.FormatDVD)
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if before == after {
		t.Fatal("hash did not change when a navigation file changed")
	}
}

func TestHashOrdersByPathNotByDirectoryOrder(t *testing.T) {
	// Two trees with the same files created in opposite order must hash the
	// same; the algorithm sorts by relative path.
	one := t.TempDir()
	write(t, filepath.Join(one, "VIDEO_TS", "A.IFO"), "a")
	write(t, filepath.Join(one, "VIDEO_TS", "B.IFO"), "b")

	two := t.TempDir()
	write(t, filepath.Join(two, "VIDEO_TS", "B.IFO"), "b")
	write(t, filepath.Join(two, "VIDEO_TS", "A.IFO"), "a")

	oneHash, err := Hash(one, domain.FormatDVD)
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	twoHash, err := Hash(two, domain.FormatDVD)
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if oneHash != twoHash {
		t.Fatalf("hash depends on directory order: %s vs %s", oneHash, twoHash)
	}
}

func TestHashBluRayUsesIndexMovieObjectAndPlaylists(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "BDMV", "index.bdmv"), "index")
	write(t, filepath.Join(root, "BDMV", "MovieObject.bdmv"), "movie objects")
	write(t, filepath.Join(root, "BDMV", "PLAYLIST", "00001.mpls"), "playlist one")
	write(t, filepath.Join(root, "BDMV", "PLAYLIST", "00002.mpls"), "playlist two")
	write(t, filepath.Join(root, "BDMV", "STREAM", "00001.m2ts"), "content")
	write(t, filepath.Join(root, "BDMV", "PLAYLIST", "notes.txt"), "not a playlist")

	before, err := Hash(root, domain.FormatBluRay)
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}

	// A changed content file must not change the identity.
	write(t, filepath.Join(root, "BDMV", "STREAM", "00001.m2ts"), "changed content")
	if got, err := Hash(root, domain.FormatBluRay); err != nil || got != before {
		t.Fatalf("content file influenced the hash: %v %s vs %s", err, got, before)
	}

	// A changed playlist must.
	write(t, filepath.Join(root, "BDMV", "PLAYLIST", "00002.mpls"), "playlist two, changed")
	after, err := Hash(root, domain.FormatBluRay)
	if err != nil {
		t.Fatalf("Hash: %v", err)
	}
	if before == after {
		t.Fatal("hash did not change when a playlist changed")
	}
}

func TestHashRejectsUnknownFormat(t *testing.T) {
	if _, err := Hash(t.TempDir(), domain.FormatUnknown); err == nil {
		t.Fatal("Hash accepted an unknown format")
	}
}

func TestHashRejectsDiscWithoutNavigationFiles(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "VIDEO_TS", "VTS_01_1.VOB"), "content only")

	if _, err := Hash(root, domain.FormatDVD); err == nil {
		t.Fatal("Hash accepted a disc without .IFO files")
	}
}

func TestMetadataUsesMountNameAsLabel(t *testing.T) {
	root := filepath.Join(t.TempDir(), "SOME_LABEL")
	write(t, filepath.Join(root, "VIDEO_TS", "VIDEO_TS.IFO"), "video manager")

	label, discName, err := Metadata(root, domain.FormatDVD)
	if err != nil {
		t.Fatalf("Metadata: %v", err)
	}
	if label != "SOME_LABEL" {
		t.Fatalf("label = %q, want SOME_LABEL", label)
	}
	if discName != "" {
		t.Fatalf("disc name = %q, want empty for a DVD", discName)
	}
}

func TestMetadataReadsBluRayDiscName(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "BDMV", "index.bdmv"), "index")
	write(t, filepath.Join(root, "BDMV", "META", "DL", "bdmt_eng.xml"), `<?xml version="1.0" encoding="UTF-8"?>
<disclib xmlns="urn:BDA:bdmv;disclib" xmlns:di="urn:BDA:bdmv;discinfo">
  <di:discinfo>
    <di:title>
      <di:name>THE SHOW, SEASON ONE</di:name>
    </di:title>
  </di:discinfo>
</disclib>`)

	_, discName, err := Metadata(root, domain.FormatBluRay)
	if err != nil {
		t.Fatalf("Metadata: %v", err)
	}
	if discName != "THE SHOW, SEASON ONE" {
		t.Fatalf("disc name = %q", discName)
	}
}
