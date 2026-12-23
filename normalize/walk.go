package normalize

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// walkFiles calls fn for every file below dir, in lexical order. Unlike
// filepath.WalkDir it follows symlinks to directories, dir included: a
// symlinked directory of manifests must not be skipped silently. A symlink
// to one of its own parent directories is an error, not an endless loop.
func walkFiles(dir string, fn func(path string) error) error {
	return walkFilesBelow(dir, map[string]bool{}, fn)
}

// walkFilesBelow is walkFiles; parents holds the resolved paths of the
// directories that are being walked.
func walkFilesBelow(dir string, parents map[string]bool, fn func(path string) error) error {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("failed to resolve %s: %w", dir, err)
	}

	if parents[resolved] {
		return fmt.Errorf("%s is a symlink to its parent directory %s, which would be read endlessly", dir, resolved)
	}

	parents[resolved] = true
	defer delete(parents, resolved)

	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("failed to read directory %s: %w", dir, err)
	}

	for _, e := range entries {
		p := filepath.Join(dir, e.Name())

		if isDirOrSymlinkToDir(p, e) {
			err = walkFilesBelow(p, parents, fn)
		} else {
			err = fn(p)
		}

		if err != nil {
			return err
		}
	}

	return nil
}

// isDirOrSymlinkToDir reports whether the entry p is a directory or a
// symlink to one. A broken symlink is a file: reading it fails.
func isDirOrSymlinkToDir(p string, e fs.DirEntry) bool {
	if e.Type()&fs.ModeSymlink == 0 {
		return e.IsDir()
	}

	info, err := os.Stat(p)

	return err == nil && info.IsDir()
}

// fileKey identifies a file: its absolute path with symlinks resolved, so
// "dir/a.yaml", "$PWD/dir/a.yaml" and a symlink to it are one file. A path
// that can't be resolved (a broken symlink) keeps its absolute path; reading
// it reports the error.
func fileKey(f string) (string, error) {
	abs, err := filepath.Abs(f)
	if err != nil {
		return "", err //nolint:wrapcheck // the callers name the file
	}

	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return abs, nil //nolint:nilerr // see above
	}

	return resolved, nil
}
