package normalize

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// errFileDiffers is returned by WriteDir when a target file already exists
// with other content, for example from an earlier run.
var errFileDiffers = errors.New("file exists with different content")

// WriteDir writes every file below dir, creating directories as needed. An
// existing file with identical content is left alone; one with other content
// is an error, never overwritten: on a case-insensitive file system "A.yaml"
// and "a.yaml" are the same file. All targets are checked before the first
// write, so a conflict leaves dir unchanged.
func (r Rendered) WriteDir(dir string) error {
	paths := r.sortedPaths()

	for _, rel := range paths {
		err := checkTarget(filepath.Join(dir, rel), r[rel])
		if err != nil {
			return err
		}
	}

	for _, rel := range paths {
		target := filepath.Join(dir, rel)

		err := os.MkdirAll(filepath.Dir(target), 0o755)
		if err != nil {
			return fmt.Errorf("failed to create directory: %w", err)
		}

		err = writeNewFile(target, r[rel])
		if err != nil {
			return err
		}
	}

	return nil
}

// checkTarget reports an error unless path is missing or already holds
// exactly data.
func checkTarget(path string, data []byte) error {
	existing, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("failed to read existing %s: %w", path, err)
	}

	if !bytes.Equal(existing, data) {
		return fmt.Errorf("%w: %s", errFileDiffers, path)
	}

	return nil
}

// WriteStream writes all documents as one multi-document YAML stream, sorted
// writeNewFile writes data to a file that must not exist yet, or that already
// holds exactly data.
func writeNewFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, fs.ErrExist) {
		// Identical files passed checkTarget; on a case-insensitive file
		// system two paths of this run can still hit the same file.
		checkErr := checkTarget(path, data)
		if checkErr != nil {
			return checkErr
		}

		return nil
	}

	if err != nil {
		return fmt.Errorf("failed to write %s: %w", path, err)
	}

	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		return fmt.Errorf("failed to write %s: %w", path, err)
	}

	return nil
}

// ErrDirExists is returned by Rendered.WriteDirWith if the directory
// already exists and neither WriteDirOptions.Clean nor
// WriteDirOptions.AllowExisting is set.
var ErrDirExists = errors.New("already exists")

// ErrNotRemovable is returned by Rendered.WriteDirWith with
// WriteDirOptions.Clean if the directory holds something else than
// directories and *.yaml files, or cannot be inspected.
var ErrNotRemovable = errors.New("directory does not look like output of kubenorm, refusing to remove it")

// WriteDirOptions says what Rendered.WriteDirWith does if the directory
// already exists. Without options that is an error (ErrDirExists).
type WriteDirOptions struct {
	// Clean removes the directory first, but only if it holds nothing but
	// directories and *.yaml files (ErrNotRemovable otherwise): a typo
	// like "-o ~" must not remove a home directory.
	Clean bool

	// AllowExisting writes into the existing directory: a file that is
	// already there must have identical content (see WriteDir), files of
	// resources that are not written are kept.
	AllowExisting bool
}

// WriteDirWith is WriteDir with a policy for an existing directory, see
// WriteDirOptions.
func (r Rendered) WriteDirWith(dir string, opts WriteDirOptions) error {
	err := prepareDir(dir, opts)
	if err != nil {
		return err
	}

	return r.WriteDir(dir)
}

func prepareDir(dir string, opts WriteDirOptions) error {
	if opts.Clean && opts.AllowExisting {
		return errors.New("WriteDirOptions: Clean and AllowExisting are mutually exclusive")
	}

	if opts.Clean {
		err := checkRemovable(dir)
		if err != nil {
			return err
		}

		err = os.RemoveAll(dir)
		if err != nil {
			return fmt.Errorf("failed to remove out-dir %s: %w", dir, err)
		}
	}

	info, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("failed to inspect output directory %q: %w", dir, err)
	}

	// WriteDir accepts a file that is already there with identical content
	// and fails on any other.
	if !opts.AllowExisting {
		return fmt.Errorf("output directory %q %w", dir, ErrDirExists)
	}

	if !info.IsDir() {
		return fmt.Errorf("output directory %q is not a directory", dir)
	}

	return nil
}

// checkRemovable makes sure that dir looks like output of kubenorm: only
// directories and *.yaml files.
func checkRemovable(dir string) error {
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

	return notRemovableError{fmt.Errorf("%s: %w", dir, err)}
}

// notRemovableError is an error of checkRemovable. Its message is the one
// of the wrapped error; it matches ErrNotRemovable.
type notRemovableError struct {
	err error
}

func (e notRemovableError) Error() string { return e.err.Error() }

func (e notRemovableError) Unwrap() error { return e.err }

func (e notRemovableError) Is(target error) bool { return target == ErrNotRemovable }
