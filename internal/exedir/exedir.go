// Package exedir locates the directory of the running executable.
//
// Storage defaults live next to the executable, so a copied binary works
// without a configuration file and without knowing the current directory.
package exedir

import (
	"os"
	"path/filepath"
)

// Dir returns the directory that holds the running executable. Symlinks are
// resolved, so an installation through a symlink uses the real location.
func Dir() string {
	executable, err := os.Executable()
	if err != nil {
		return "."
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	return filepath.Dir(executable)
}
