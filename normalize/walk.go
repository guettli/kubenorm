package normalize

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
)

// tempDirPattern matches the temporary directories that "kubenorm norm
// --clean-out-dir" writes next to the output directory. One is left only if
// kubenorm was killed; it must not be read back as input.
const tempDirPattern = ".*.kubenorm-*"

// walkFiles calls fn for every file below dir, in lexical order. Unlike
// filepath.WalkDir it follows symlinks to directories, dir included: a
// symlinked directory of manifests must not be skipped silently. A
// directory that is read already in this walk (a symlink loop like
// "self -> .", or a second link to one directory) and a temporary directory
// of norm --clean-out-dir are skipped, see WalkWarnings.
func walkFiles(dir string, fn func(path string) error) error {
	w := walker{visited: map[string]string{}, warn: func(string) {}}

	return w.walk(dir, fn)
}

// WalkWarnings returns a warning for every directory that reading paths
// (files, directories and "-", as for ReadPaths) skips: a directory that is
// read already in the same input (a symlink loop, or two links to one
// directory), and a temporary directory left by an interrupted "kubenorm
// norm --clean-out-dir". A path that can't be read is left to the reader,
// which reports the error.
func WalkWarnings(paths []string) []string {
	var warnings []string

	for _, p := range paths {
		info, err := os.Stat(p)
		if p == StdinPath || err != nil || !info.IsDir() {
			continue
		}

		w := walker{visited: map[string]string{}, warn: func(msg string) {
			if !slices.Contains(warnings, msg) {
				warnings = append(warnings, msg)
			}
		}}

		_ = w.walk(p, func(string) error { return nil })
	}

	return warnings
}

// walker walks one input directory.
type walker struct {
	// visited maps the resolved path of every directory that is walked to
	// the path it was walked as.
	visited map[string]string
	warn    func(msg string)
}

func (w *walker) walk(dir string, fn func(path string) error) error {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return fmt.Errorf("failed to resolve %s: %w", dir, err)
	}

	w.visited[resolved] = dir

	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("failed to read directory %s: %w", dir, err)
	}

	for _, e := range entries {
		p := filepath.Join(dir, e.Name())

		if !isDirOrSymlinkToDir(p, e) {
			err = fn(p)
			if err != nil {
				return err
			}

			continue
		}

		if w.skip(p, e.Name()) {
			continue
		}

		err = w.walk(p, fn)
		if err != nil {
			return err
		}
	}

	return nil
}

// skip reports whether the directory p is skipped, and warns why.
func (w *walker) skip(p, name string) bool {
	if match, _ := path.Match(tempDirPattern, name); match {
		w.warn(fmt.Sprintf("skipped %s: a temporary directory of an interrupted \"kubenorm norm --clean-out-dir\", delete it", p))

		return true
	}

	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false // walk reports the error
	}

	if first, ok := w.visited[resolved]; ok {
		w.warn(fmt.Sprintf("skipped %s: it is the directory %s, which is read already as %s", p, resolved, first))

		return true
	}

	return false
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
