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

// WriteDir writes every file below dir, creating directories as needed. The
// keys of r are slash-separated on every OS (see RelPath). An
// existing file with identical content is left alone; one with other content
// is an error, never overwritten: on a case-insensitive file system "A.yaml"
// and "a.yaml" are the same file. All targets are checked before the first
// write, so a conflict leaves dir unchanged.
func (r Rendered) WriteDir(dir string) error {
	paths := r.sortedPaths()

	for _, rel := range paths {
		err := checkTarget(filepath.Join(dir, filepath.FromSlash(rel)), r[rel])
		if err != nil {
			return err
		}
	}

	for _, rel := range paths {
		target := filepath.Join(dir, filepath.FromSlash(rel))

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

	return fillNewFile(f, path, data)
}

// fillNewFile writes data to f, the new file path, and closes it. If that
// fails, it removes the file: a partial file would pass for output of an
// earlier run.
func fillNewFile(f *os.File, path string, data []byte) error {
	_, err := f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		return errors.Join(fmt.Errorf("failed to write %s: %w", path, err), os.Remove(path))
	}

	return nil
}
