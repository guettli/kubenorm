// Package walk walks input directories of kubenorm: it follows symlinks to
// directories, but reads every directory once and never leaves the input.
package walk

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// TempDirPattern matches the temporary directories that "kubenorm norm
// --clean-out-dir" writes next to the output directory. One is left only if
// kubenorm was killed; it must not be read back as input.
const TempDirPattern = ".*.kubenorm-*"

// Files calls fn for every file below dir. Unlike filepath.WalkDir it
// follows symlinks to directories, dir included: a symlinked directory of
// manifests must not be skipped silently. The real directories are walked
// first, then the symlinked ones, so a link to a directory of the input is
// the one that is skipped. Skipped, with a call of warn (nil: no warning),
// are:
//   - a directory that is read already (a second link to it, a loop like
//     "self -> ."),
//   - a link to the input directory or one of its parents ("up -> .." would
//     read the parent tree, "root -> /" the whole file system),
//   - a temporary directory of norm --clean-out-dir (TempDirPattern).
//
// The order of the calls of fn is not defined; sort the result.
func Files(dir string, warn func(msg string), fn func(path string) error) error {
	if warn == nil {
		warn = func(string) {}
	}

	root, err := Resolve(dir)
	if err != nil {
		return fmt.Errorf("failed to resolve %s: %w", dir, err)
	}

	w := walker{root: root, visited: map[string]string{root: dir}, warn: warn, fn: fn}

	err = w.walkReal(dir)
	if err != nil {
		return err
	}

	// Links found below a link are appended while the queue is processed.
	for len(w.links) > 0 {
		link := w.links[0]
		w.links = w.links[1:]

		resolved, ok := w.follow(link)
		if !ok {
			continue
		}

		w.visited[resolved] = link

		err = w.walkReal(link)
		if err != nil {
			return err
		}
	}

	return nil
}

// Resolve returns the absolute path of p with symlinks resolved.
//
// On Windows, filepath.EvalSymlinks drops the drive of a symlink to a
// rooted path (a link to \ resolves to \ alone), and filepath.Abs would
// then put the drive of the working directory in front. The OS follows
// such a link on the drive of the link: Resolve does that too.
func Resolve(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err //nolint:wrapcheck // the callers name the path
	}

	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err //nolint:wrapcheck // the callers name the path
	}

	if filepath.VolumeName(resolved) == "" && filepath.VolumeName(abs) != "" {
		resolved = filepath.VolumeName(abs) + resolved
	}

	return filepath.Abs(resolved) //nolint:wrapcheck // the callers name the path
}

// Warnings returns the warnings of Files for every directory of paths
// (files, directories and "-" for stdin), each once. A path that can't be
// read is left to the reader, which reports the error.
func Warnings(paths []string) []string {
	var warnings []string

	warn := func(msg string) {
		if !slices.Contains(warnings, msg) {
			warnings = append(warnings, msg)
		}
	}

	for _, p := range paths {
		info, err := os.Stat(p)
		if p == "-" || err != nil || !info.IsDir() {
			continue
		}

		_ = Files(p, warn, func(string) error { return nil })
	}

	return warnings
}

type walker struct {
	root string // resolved absolute path of the input directory
	// visited maps the resolved path of every directory that is walked to
	// the path it was walked as.
	visited map[string]string
	links   []string // symlinks to directories, walked after the real ones
	warn    func(msg string)
	fn      func(path string) error
}

// walkReal calls fn for the files below dir, walks its real subdirectories
// and queues its symlinks to directories.
func (w *walker) walkReal(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("failed to read directory %s: %w", dir, err)
	}

	for _, e := range entries {
		p := filepath.Join(dir, e.Name())

		switch {
		case e.IsDir():
			if w.skipTemp(p, e.Name()) {
				continue
			}

			resolved, err := Resolve(p)
			if err != nil {
				return fmt.Errorf("failed to resolve %s: %w", p, err)
			}

			w.visited[resolved] = p

			err = w.walkReal(p)
			if err != nil {
				return err
			}
		case isSymlinkToDir(p, e):
			w.links = append(w.links, p)
		default:
			err = w.fn(p)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// follow returns the resolved path of the symlink p to a directory, and
// false if p is skipped (with a warning).
func (w *walker) follow(p string) (string, bool) {
	if w.skipTemp(p, filepath.Base(p)) {
		return "", false
	}

	resolved, err := Resolve(p)
	if err != nil {
		return "", false // removed meanwhile: nothing to read
	}

	if first, ok := w.visited[resolved]; ok {
		w.warn(fmt.Sprintf("skipped %s: it is the directory %s, which is read already as %s", p, resolved, first))

		return "", false
	}

	if isAncestor(resolved, w.root) {
		w.warn(fmt.Sprintf("skipped %s: it is the directory %s, which contains the input %s", p, resolved, w.root))

		return "", false
	}

	return resolved, true
}

func (w *walker) skipTemp(p, name string) bool {
	match, _ := path.Match(TempDirPattern, name)
	if match {
		w.warn(fmt.Sprintf("skipped %s: a temporary directory of an interrupted \"kubenorm norm --clean-out-dir\", delete it", p))
	}

	return match
}

// isAncestor reports whether dir is a parent of (or equal to) p; both are
// absolute and resolved.
func isAncestor(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)

	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// isSymlinkToDir reports whether the entry p is a symlink to a directory.
// A broken symlink is a file: reading it fails.
func isSymlinkToDir(p string, e fs.DirEntry) bool {
	if e.Type()&fs.ModeSymlink == 0 {
		return false
	}

	info, err := os.Stat(p)

	return err == nil && info.IsDir()
}
