// Package frontend serves the web interface.
//
// The files are embedded in the binary, so a deployment is one file. When a
// directory named frontend sits next to the executable, its files take
// precedence one by one: editing index.html, style.css, or a module is enough
// to change the interface after a browser reload, without rebuilding. Anything
// missing from that directory still comes from the embedded copy, so a
// half-finished edit does not break the server.
package frontend

import (
	"embed"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"hanstheripper/internal/exedir"
)

// embedded is the copy that ships inside the binary.
//
//go:embed index.html style.css js vendor i18n
var embedded embed.FS

// Source is where the frontend files come from.
type Source struct {
	// Files is the filesystem to serve. It always works: the embedded copy is
	// the fallback for every file the disk does not provide.
	Files fs.FS
	// DiskDir is the frontend directory next to the executable when it holds
	// an index.html. It is empty when the embedded copy is the only source.
	// It exists for logging.
	DiskDir string
}

// NewSource returns the frontend source for this executable.
func NewSource() Source {
	dir := filepath.Join(exedir.Dir(), "frontend")
	files := fallbackFS{disk: os.DirFS(dir), embedded: embedded}

	if info, err := os.Stat(filepath.Join(dir, "index.html")); err == nil && !info.IsDir() {
		return Source{Files: files, DiskDir: dir}
	}
	return Source{Files: files}
}

// fallbackFS reads from disk first and from the embedded copy when the disk
// does not have the requested path.
type fallbackFS struct {
	disk     fs.FS
	embedded fs.FS
}

func (f fallbackFS) Open(name string) (fs.File, error) {
	file, err := f.disk.Open(name)
	if err == nil {
		return file, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return f.embedded.Open(name)
	}
	return nil, err
}

func (f fallbackFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(f.disk, name)
	if err == nil {
		return entries, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return fs.ReadDir(f.embedded, name)
	}
	return nil, err
}
