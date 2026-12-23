//go:build !windows

package walk

import "path/filepath"

// Resolve returns the absolute path of p with symlinks resolved, as the
// key of a directory or file: two paths of one file resolve to the same
// string.
func Resolve(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err //nolint:wrapcheck // the callers name the path
	}

	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err //nolint:wrapcheck // the callers name the path
	}

	return filepath.Abs(resolved) //nolint:wrapcheck // the callers name the path
}
