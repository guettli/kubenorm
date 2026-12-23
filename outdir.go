package main

import (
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
	clean         bool // remove it first (--clean-out-dir)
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

// writeOutDir renders the resources into outDir, see outDirMode; verbose
// lists the written files on stderr.
func writeOutDir(cmd *cobra.Command, resources []normalize.Resource, outDir string, mode outDirMode, comment string, verbose bool) error {
	rendered, err := normalize.Render(resources, header(comment)...)
	if err != nil {
		return err
	}

	err = prepareOutDir(outDir, mode)
	if err != nil {
		return err
	}

	err = rendered.WriteDir(outDir)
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

// prepareOutDir applies mode to an existing outDir before norm writes it.
func prepareOutDir(outDir string, mode outDirMode) error {
	if mode.clean {
		err := checkRemovable(outDir)
		if err != nil {
			return err
		}

		err = os.RemoveAll(outDir)
		if err != nil {
			return fmt.Errorf("failed to remove out-dir %s: %w", outDir, err)
		}
	}

	info, err := os.Stat(outDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("failed to inspect output directory %q: %w", outDir, err)
	}

	// WriteDir accepts a file that is already there with identical content
	// and fails on any other.
	if !mode.allowExisting {
		return fmt.Errorf("output directory %q already exists, use --clean-out-dir to replace it or --allow-existing-out-dir to write into it", outDir)
	}

	if !info.IsDir() {
		return fmt.Errorf("output directory %q is not a directory", outDir)
	}

	return nil
}

// checkRemovable makes sure that dir looks like output of kubenorm: only
// directories and *.yaml files. A typo like "--clean-out-dir -o ~" must not delete a home
// directory.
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

	return fmt.Errorf("--clean-out-dir %s: %w", dir, err)
}
