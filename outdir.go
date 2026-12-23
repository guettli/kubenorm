package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/guettli/kubenorm/normalize"
	"github.com/spf13/cobra"
)

// outDirMode says what norm does when --out-dir already exists.
type outDirMode struct {
	clean         bool // replace it (--clean-out-dir)
	allowExisting bool // write into it, identical files are fine (--allow-existing-out-dir)
}

// validateOutDirFlags rejects flag combinations before any input is read.
func validateOutDirFlags(check bool, outDir string, mode outDirMode) error {
	switch {
	case check && outDir != "":
		return errors.New("--check and --out-dir are mutually exclusive")
	case mode.clean && mode.allowExisting:
		return errors.New("--clean-out-dir and --allow-existing-out-dir are mutually exclusive")
	case outDir == "" && mode.clean:
		return errors.New("--clean-out-dir needs --out-dir")
	case outDir == "" && mode.allowExisting:
		return errors.New("--allow-existing-out-dir needs --out-dir")
	}

	return nil
}

// writeOutDir renders the resources into outDir, see writeRendered; verbose
// lists the written files on stderr.
func writeOutDir(cmd *cobra.Command, resources []normalize.Resource, outDir string, mode outDirMode, comment string, verbose bool) error {
	rendered, err := normalize.Render(resources, header(comment)...)
	if err != nil {
		return err
	}

	err = writeRendered(rendered, outDir, mode)
	if err != nil {
		return err
	}

	if verbose {
		for _, rel := range slices.Sorted(maps.Keys(rendered)) {
			fmt.Fprintf(cmd.ErrOrStderr(), "Written: %s/%s\n", outDir, rel)
		}
	}

	return nil
}

// writeRendered writes rendered to outDir, see outDirMode. A new tree is
// written to a temporary directory next to outDir and renamed into place,
// so a failure (a full disk, two names that are one file on a
// case-insensitive file system) leaves outDir as it was.
func writeRendered(rendered normalize.Rendered, outDir string, mode outDirMode) error {
	info, err := os.Lstat(outDir)
	if errors.Is(err, fs.ErrNotExist) {
		return replaceDir(rendered, outDir, false)
	}

	if err != nil {
		return fmt.Errorf("failed to inspect output directory %q: %w", outDir, err)
	}

	switch {
	case mode.clean:
		err = checkRemovable(outDir, info)
		if err != nil {
			return err
		}

		return replaceDir(rendered, outDir, true)
	case mode.allowExisting:
		// A symlink to a directory is fine here: nothing is removed.
		info, err = os.Stat(outDir)
		if err != nil {
			return fmt.Errorf("failed to inspect output directory %q: %w", outDir, err)
		}

		if !info.IsDir() {
			return fmt.Errorf("output directory %q is not a directory", outDir)
		}

		return writeInto(rendered, outDir)
	default:
		return fmt.Errorf("output directory %q already exists, use --clean-out-dir to replace it or --allow-existing-out-dir to write into it", outDir)
	}
}

// replaceDir writes rendered to a temporary directory next to outDir and
// renames it to outDir. If exists, the old outDir is moved aside first and
// removed at the end.
func replaceDir(rendered normalize.Rendered, outDir string, exists bool) error {
	abs, err := filepath.Abs(outDir)
	if err != nil {
		return fmt.Errorf("failed to resolve output directory %q: %w", outDir, err)
	}

	parent := filepath.Dir(abs)
	if parent == abs {
		return fmt.Errorf("output directory %q: refusing to write to the root directory", outDir)
	}

	err = os.MkdirAll(parent, 0o755)
	if err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	tmp, err := os.MkdirTemp(parent, "."+filepath.Base(abs)+".kubenorm-*")
	if err != nil {
		return fmt.Errorf("failed to create a temporary directory next to %q: %w", outDir, err)
	}

	// Best effort: the result is in place.
	defer os.RemoveAll(tmp)

	// A directory of its own in tmp, which MkdirTemp creates with mode
	// 0700: newDir gets the usual mode (0755 minus umask).
	newDir := filepath.Join(tmp, "new")

	err = os.Mkdir(newDir, 0o755)
	if err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	err = rendered.WriteDir(newDir)
	if err != nil {
		return err
	}

	if !exists {
		err = os.Rename(newDir, abs)
		if err != nil {
			return fmt.Errorf("failed to move the new tree to %q: %w", outDir, err)
		}

		return nil
	}

	oldDir := filepath.Join(tmp, "old")

	err = os.Rename(abs, oldDir)
	if err != nil {
		return fmt.Errorf("failed to move the old tree %q aside: %w", outDir, err)
	}

	err = os.Rename(newDir, abs)
	if err != nil {
		restoreErr := os.Rename(oldDir, abs)

		return errors.Join(fmt.Errorf("failed to move the new tree to %q: %w", outDir, err), restoreErr)
	}

	return nil
}

// writeInto writes rendered into the existing directory outDir
// (--allow-existing-out-dir). A file that differs from the existing one
// only in the version header of kubenorm is left alone, so trees written
// by two versions of kubenorm can be combined.
func writeInto(rendered normalize.Rendered, outDir string) error {
	todo := maps.Clone(rendered)

	for rel, data := range rendered {
		existing, err := os.ReadFile(filepath.Join(outDir, filepath.FromSlash(rel)))
		if err == nil && bytes.Equal(withoutVersionHeader(existing), withoutVersionHeader(data)) {
			delete(todo, rel)
		}
	}

	return todo.WriteDir(outDir)
}

// withoutVersionHeader returns data without its first line if that is the
// version header of header().
func withoutVersionHeader(data []byte) []byte {
	if !bytes.HasPrefix(data, []byte("# "+versionHeaderPrefix)) {
		return data
	}

	_, rest, _ := bytes.Cut(data, []byte("\n"))

	return rest
}

// checkRemovable makes sure that dir (info from Lstat) looks like output of
// kubenorm: a directory, not a symlink, with only directories and *.yaml
// files. A typo like "--clean-out-dir -o ~" or "-o values.yaml" must not
// delete a home directory or a file.
func checkRemovable(dir string, info fs.FileInfo) error {
	if !info.IsDir() {
		return fmt.Errorf("--clean-out-dir %s: refusing to replace it, it is not a directory", dir)
	}

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() || (d.Type().IsRegular() && filepath.Ext(path) == ".yaml") {
			return nil
		}

		return fmt.Errorf("refusing to remove it, %s is not a YAML file written by kubenorm", path)
	})
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	return fmt.Errorf("--clean-out-dir %s: %w", dir, err)
}
