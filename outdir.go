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
	"strings"

	"github.com/guettli/kubenorm/internal/walk"
	"github.com/guettli/kubenorm/normalize"
	"github.com/spf13/cobra"
)

// outDirMode says what norm does when --out-dir already exists, and
// whether it writes a kustomization.yaml.
type outDirMode struct {
	clean         bool // replace it (--clean-out-dir)
	allowExisting bool // write into it, identical files are fine (--allow-existing-out-dir)
	kustomization bool // add kustomizationFile (--kustomization)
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
func writeOutDir(cmd *cobra.Command, resources []normalize.Resource, outDir string, mode outDirMode, out *outputFlags, verbose bool) error {
	rendered, err := normalize.Render(resources, out.fileHeader(true)...)
	if err != nil {
		return err
	}

	err = checkOwnNames(resources, out.ownFiles(mode))
	if err != nil {
		return err
	}

	out.extraFiles(rendered)

	err = writeRendered(rendered, outDir, mode)
	if err != nil {
		return err
	}

	if verbose {
		written := slices.Collect(maps.Keys(rendered))
		if mode.kustomization {
			written = append(written, kustomizationFile)
		}

		for _, rel := range slices.Sorted(slices.Values(written)) {
			fmt.Fprintf(cmd.ErrOrStderr(), "Written: %s/%s\n", outDir, rel)
		}
	}

	return nil
}

// writeRendered writes rendered to outDir, see outDirMode. A new tree is
// written to a temporary directory next to outDir and renamed into place,
// so a failure (a full disk, two names that are one file on a
// case-insensitive file system) leaves outDir as it was. The
// kustomizationFile of mode.kustomization is part of the new tree; with
// --allow-existing-out-dir it lists the old files too.
func writeRendered(rendered normalize.Rendered, outDir string, mode outDirMode) error {
	// "ln/" would make Lstat follow the symlink ln.
	trimmed := outDir
	for len(trimmed) > 1 && os.IsPathSeparator(trimmed[len(trimmed)-1]) {
		trimmed = trimmed[:len(trimmed)-1]
	}

	info, err := os.Lstat(trimmed)
	exists := !errors.Is(err, fs.ErrNotExist)

	if exists && err != nil {
		return fmt.Errorf("failed to inspect output directory %q: %w", outDir, err)
	}

	// A new tree: the kustomization is part of it. Into an existing
	// directory, writeIntoExisting lists the old files too.
	if mode.kustomization && (!exists || !mode.allowExisting) {
		rendered = maps.Clone(rendered)

		err = withKustomization(rendered)
		if err != nil {
			return err
		}
	}

	if !exists {
		return replaceDir(rendered, trimmed, false)
	}

	switch {
	case mode.clean:
		err = checkRemovable(outDir, info)
		if err != nil {
			return err
		}

		err = checkNotWorkingDir(outDir, trimmed)
		if err != nil {
			return err
		}

		return replaceDir(rendered, trimmed, true)
	case mode.allowExisting:
		return writeIntoExisting(rendered, outDir, mode.kustomization)
	default:
		return fmt.Errorf("output directory %q already exists, use --clean-out-dir to replace it or --allow-existing-out-dir to write into it", outDir)
	}
}

// replaceDir writes rendered to a temporary directory next to outDir and
// renames it to outDir. If exists, it swaps the old outDir with the new
// tree (see swapDirs) and removes the old one at the end.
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

	keepTmp := false

	defer func() {
		if !keepTmp {
			// Best effort: the result is in place.
			_ = os.RemoveAll(tmp)
		}
	}()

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

	err = swapDirs(newDir, abs, filepath.Join(tmp, "old"))

	if _, lost := errors.AsType[*oldTreeError](err); lost {
		keepTmp = true
	}

	return err
}

// oldTreeError is a failed swap that left the old tree at path, outside of
// the output directory.
type oldTreeError struct {
	path string
	err  error
}

func (e *oldTreeError) Error() string {
	return fmt.Sprintf("%v; the old tree is in %s, move it back", e.err, e.path)
}

func (e *oldTreeError) Unwrap() error {
	return e.err
}

// swapDirs puts newDir in place of the existing directory outDir. Where
// the OS can exchange two paths atomically (Linux, see exchangeDirs),
// outDir is never missing and the old tree ends up at newDir. Elsewhere
// outDir is moved to oldDir first: between the two renames, outDir is
// missing, and if kubenorm is killed then, the old tree stays in oldDir.
func swapDirs(newDir, outDir, oldDir string) error {
	err := exchangeDirs(newDir, outDir)
	if !errors.Is(err, errExchangeUnsupported) {
		if err != nil {
			return fmt.Errorf("failed to swap the new tree with %q: %w", outDir, err)
		}

		return nil
	}

	err = os.Rename(outDir, oldDir)
	if err != nil {
		return fmt.Errorf("failed to move the old tree %q aside: %w", outDir, err)
	}

	err = os.Rename(newDir, outDir)
	if err == nil {
		return nil
	}

	err = fmt.Errorf("failed to move the new tree to %q: %w", outDir, err)

	restoreErr := os.Rename(oldDir, outDir)
	if restoreErr != nil {
		return &oldTreeError{path: oldDir, err: errors.Join(err, restoreErr)}
	}

	return err
}

// writeIntoExisting writes rendered into the existing directory outDir
// (--allow-existing-out-dir), see writeInto. With kustomization it then
// writes the kustomizationFile of all files there.
func writeIntoExisting(rendered normalize.Rendered, outDir string, kustomization bool) error {
	// A symlink to a directory is fine here: nothing is removed.
	info, err := os.Stat(outDir)
	if err != nil {
		return fmt.Errorf("failed to inspect output directory %q: %w", outDir, err)
	}

	if !info.IsDir() {
		return fmt.Errorf("output directory %q is not a directory", outDir)
	}

	if !kustomization {
		return writeInto(rendered, outDir)
	}

	// Check first: a refusal must leave outDir as it was.
	err = checkOwnKustomization(outDir)
	if err != nil {
		return err
	}

	err = writeInto(rendered, outDir)
	if err != nil {
		return err
	}

	return writeKustomizationOf(outDir)
}

// writeInto writes rendered into the existing directory outDir
// (--allow-existing-out-dir). A file that differs from the existing one
// only in the version header of kubenorm is left alone, so trees written
// by two versions of kubenorm can be combined.
//
// The versionFile of --version-header=once is replaced if another file is
// written, so it names the version that wrote the last files.
func writeInto(rendered normalize.Rendered, outDir string) error {
	todo := maps.Clone(rendered)

	for rel, data := range rendered {
		existing, err := os.ReadFile(filepath.Join(outDir, filepath.FromSlash(rel)))
		if err == nil && bytes.Equal(withoutVersionHeader(existing), withoutVersionHeader(data)) {
			delete(todo, rel)
		}
	}

	version, hasVersion := rendered[versionFile]
	delete(todo, versionFile)

	versionTarget := filepath.Join(outDir, versionFile)

	if hasVersion {
		// Check first: a refusal must leave outDir as it was.
		err := checkOwnVersionFile(versionTarget)
		if err != nil {
			return err
		}
	}

	err := todo.WriteDir(outDir)
	if err != nil {
		return err
	}

	_, statErr := os.Stat(versionTarget)
	if !hasVersion || (len(todo) == 0 && statErr == nil) {
		return nil
	}

	return replaceFile(versionTarget, version)
}

// checkOwnVersionFile fails if path exists but is not a versionFile of
// kubenorm.
func checkOwnVersionFile(path string) error {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if !isVersionFile(path) {
		return fmt.Errorf("--version-header=once: %s was not written by kubenorm, refusing to replace it; remove it", path)
	}

	return nil
}

// withoutVersionHeader returns data without its first line if that is the
// version header (see outputFlags.fileHeader).
func withoutVersionHeader(data []byte) []byte {
	if !bytes.HasPrefix(data, []byte("# "+versionHeaderPrefix)) {
		return data
	}

	_, rest, _ := bytes.Cut(data, []byte("\n"))

	return rest
}

// checkNotWorkingDir refuses to replace dir if it is the working
// directory or one of its parents: "-o ." would pull the directory away
// under the shell that runs kubenorm.
func checkNotWorkingDir(outDir, dir string) error {
	resolved, err := walk.Resolve(dir)
	if err != nil {
		return fmt.Errorf("failed to resolve output directory %q: %w", outDir, err)
	}

	wd, err := os.Getwd()
	if err == nil {
		wd, err = walk.Resolve(wd)
	}

	if err != nil {
		return fmt.Errorf("failed to resolve the working directory: %w", err)
	}

	rel, err := filepath.Rel(resolved, wd)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("--clean-out-dir %s: refusing to replace the working directory or one of its parents, write to a directory below it", outDir)
	}

	return nil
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

// errExchangeUnsupported: the OS or file system can't swap two paths
// atomically.
var errExchangeUnsupported = errors.New("atomic exchange is not supported")
