package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guettli/kubenorm/internal/walk"
	"github.com/guettli/kubenorm/normalize"
	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"
)

// Values of --version-header.
const (
	versionHeaderPerFile = "per-file"
	versionHeaderOnce    = "once"
	versionHeaderNone    = "none"
)

const (
	// versionFile holds the version header with --version-header=once. It
	// is a comment-only YAML file: readers of manifests (kubenorm,
	// kustomize, Flux) find no resource in it, --clean-out-dir replaces
	// it like the others.
	versionFile = "_kubenorm.yaml"
	// versionFileNote is the line after the version header in versionFile.
	versionFileNote = "The version of kubenorm that wrote the files of this directory (norm --version-header=once)."

	// kustomizationFile is written by --kustomization. Without metadata
	// it is no resource for kubenorm.
	kustomizationFile = "kustomization.yaml"
	// kustomizationMarker is the first line of kustomizationFile:
	// --allow-existing-out-dir replaces only a file that starts with it.
	kustomizationMarker = "# Written by kubenorm norm --kustomization: lists every resource file of this directory."
)

// outputFlags are the flags of norm that shape the written files, not the
// resources.
type outputFlags struct {
	comment       string
	versionHeader string
	kustomization bool
	allowEmpty    bool
}

func (o *outputFlags) register(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&o.comment, "comment", "", "Additional comment line at the top of each output file")
	fl.StringVar(&o.versionHeader, "version-header", versionHeaderPerFile,
		"Where to write the version of kubenorm: per-file (a comment line at the top of each file), once (with --out-dir only into "+versionFile+", a comment-only YAML file, so that a new version of kubenorm changes one file, not all) or none")
	fl.BoolVar(&o.kustomization, "kustomization", false, "Also write "+kustomizationFile+" into --out-dir, with every resource file of the directory (sorted) as resources")
	fl.BoolVar(&o.allowEmpty, "allow-empty", false, "Write the output even if no resource is left after the filters (norm fails by default: an empty tree with --clean-out-dir and Flux prune deletes everything)")
}

// validate rejects bad flags before any input is read.
func (o *outputFlags) validate(outDir string) error {
	switch o.versionHeader {
	case versionHeaderPerFile, versionHeaderOnce, versionHeaderNone:
	default:
		return fmt.Errorf("--version-header %q: want %s, %s or %s", o.versionHeader, versionHeaderPerFile, versionHeaderOnce, versionHeaderNone)
	}

	if o.kustomization && outDir == "" {
		return errors.New("--kustomization needs --out-dir")
	}

	return nil
}

// fileHeader returns the comment lines at the top of every resource file
// with --out-dir, or of stdout without (where per-file and once are the
// same: the header is written once at the top).
func (o *outputFlags) fileHeader(toOutDir bool) []string {
	var lines []string

	if o.versionHeader == versionHeaderPerFile || (o.versionHeader == versionHeaderOnce && !toOutDir) {
		lines = append(lines, versionHeaderPrefix+getBuildVersion())
	}

	if o.comment != "" {
		lines = append(lines, o.comment)
	}

	return lines
}

// extraFiles adds the files with --out-dir that hold no resource to
// rendered: versionFile with --version-header=once.
func (o *outputFlags) extraFiles(rendered normalize.Rendered) {
	if o.versionHeader == versionHeaderOnce {
		rendered[versionFile] = []byte("# " + versionHeaderPrefix + getBuildVersion() + "\n# " + versionFileNote + "\n")
	}
}

// checkNotEmpty fails if no resource is left, unless --allow-empty: an
// empty output is a broken render or filter far more often than intended,
// and an empty tree makes Flux prune everything.
func (o *outputFlags) checkNotEmpty(read, kept int, toOutDir bool) error {
	if kept > 0 || o.allowEmpty {
		return nil
	}

	what := "the input has no resources"
	if read > 0 {
		what = fmt.Sprintf("none of the %d resources of the input is left after the filters", read)
	}

	danger := ""
	if toOutDir {
		danger = " (with --clean-out-dir and Flux prune, an empty tree deletes everything it deployed)"
	}

	return fmt.Errorf("nothing written: %s%s; check the input and the filters, or use --allow-empty if the result may be empty.", what, danger) //nolint:revive,staticcheck // a sentence, the last line of the output
}

// ownFiles returns the names of the files that norm writes into the top
// of --out-dir next to the resources.
func (o *outputFlags) ownFiles(mode outDirMode) []string {
	var names []string

	if o.versionHeader == versionHeaderOnce {
		names = append(names, versionFile)
	}

	if mode.kustomization {
		names = append(names, kustomizationFile)
	}

	return names
}

// checkOwnNames fails if the path of a resource starts with one of names
// (a namespace "kustomization.yaml"), which norm writes as a file.
func checkOwnNames(resources []normalize.Resource, names []string) error {
	for _, r := range resources {
		first, _, _ := strings.Cut(r.RelPath(), "/")
		if !slices.Contains(names, first) {
			continue
		}

		u := r.Unstructured()

		return fmt.Errorf("%s %s/%s from %s: its namespace %q is the name of a file that norm writes into --out-dir; fix the namespace",
			u.GetKind(), u.GetNamespace(), u.GetName(), normalize.SourceLabel(r.Source), first)
	}

	return nil
}

// isOwnFile reports whether rel (slash-separated, relative to the output
// directory) is a file that kubenorm writes next to the resources.
func isOwnFile(rel string) bool {
	return rel == versionFile || rel == kustomizationFile
}

// kustomization returns the content of kustomizationFile with paths (the
// files of the resources, slash-separated) as resources, sorted.
func kustomization(paths []string) ([]byte, error) {
	resources := slices.Sorted(slices.Values(paths))
	if resources == nil {
		resources = []string{} // "resources: []", not null
	}

	data, err := yaml.Marshal(struct {
		APIVersion string   `json:"apiVersion"`
		Kind       string   `json:"kind"`
		Resources  []string `json:"resources"`
	}{"kustomize.config.k8s.io/v1beta1", "Kustomization", resources})
	if err != nil {
		return nil, fmt.Errorf("encoding %s: %w", kustomizationFile, err)
	}

	return append([]byte(kustomizationMarker+"\n"), data...), nil
}

// withKustomization adds kustomizationFile to rendered, which is the whole
// new tree, listing its resource files.
func withKustomization(rendered normalize.Rendered) error {
	paths := make([]string, 0, len(rendered))

	for rel := range rendered {
		if !isOwnFile(rel) {
			paths = append(paths, rel)
		}
	}

	data, err := kustomization(paths)
	if err != nil {
		return err
	}

	rendered[kustomizationFile] = data

	return nil
}

// checkOwnKustomization fails if dir has a kustomizationFile that kubenorm
// did not write: --allow-existing-out-dir must not replace it.
func checkOwnKustomization(dir string) error {
	target := filepath.Join(dir, kustomizationFile)

	data, err := os.ReadFile(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("failed to read %s: %w", target, err)
	}

	if !strings.HasPrefix(string(data), kustomizationMarker+"\n") {
		return fmt.Errorf("--kustomization: %s was not written by kubenorm, refusing to replace it; remove it or drop --kustomization", target)
	}

	return nil
}

// writeKustomizationOf writes kustomizationFile into dir, listing every
// *.yaml file below dir (written now or before, see
// --allow-existing-out-dir). A subdirectory with a kustomizationFile of
// kubenorm is listed as a directory, not its files, like Flux generates
// it; a versionFile is no resource. It replaces an existing
// kustomizationFile with a rename, so a failure leaves no partial file.
func writeKustomizationOf(dir string) error {
	var files []string

	err := walk.Files(dir, nil, func(p string) error {
		if filepath.Ext(p) != ".yaml" {
			return nil
		}

		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return fmt.Errorf("failed to resolve %s: %w", p, err)
		}

		files = append(files, path.Clean(filepath.ToSlash(rel)))

		return nil
	})
	if err != nil {
		return err
	}

	var kustomized []string // subdirectories with a kustomization of kubenorm

	for _, rel := range files {
		if path.Base(rel) == kustomizationFile && rel != kustomizationFile && hasPrefixLine(filepath.Join(dir, rel), kustomizationMarker) {
			kustomized = append(kustomized, path.Dir(rel))
		}
	}

	var paths []string

	for _, rel := range files {
		entry := rel
		if d, ok := kustomizedDir(rel, kustomized); ok {
			entry = d
		} else if rel == kustomizationFile || (path.Base(rel) == versionFile && isVersionFile(filepath.Join(dir, rel))) {
			continue
		}

		if !slices.Contains(paths, entry) {
			paths = append(paths, entry)
		}
	}

	data, err := kustomization(paths)
	if err != nil {
		return err
	}

	return replaceFile(filepath.Join(dir, kustomizationFile), data)
}

// kustomizedDir returns the outermost directory of kustomized that
// contains rel.
func kustomizedDir(rel string, kustomized []string) (string, bool) {
	best := ""

	for _, d := range kustomized {
		if strings.HasPrefix(rel, d+"/") && (best == "" || len(d) < len(best)) {
			best = d
		}
	}

	return best, best != ""
}

// hasPrefixLine reports whether the file path starts with the line.
func hasPrefixLine(path, line string) bool {
	data, err := os.ReadFile(path)

	return err == nil && strings.HasPrefix(string(data), line+"\n")
}

// isVersionFile reports whether path holds a versionFile of kubenorm.
func isVersionFile(path string) bool {
	data, err := os.ReadFile(path)

	return err == nil && bytes.HasPrefix(data, []byte("# "+versionHeaderPrefix)) && string(withoutVersionHeader(data)) == "# "+versionFileNote+"\n"
}

// replaceFile writes data to a temporary file next to target and renames
// it to target.
func replaceFile(target string, data []byte) error {
	existing, err := os.ReadFile(target)
	if err == nil && string(existing) == string(data) {
		return nil
	}

	f, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".kubenorm-*")
	if err != nil {
		return fmt.Errorf("failed to write %s: %w", target, err)
	}

	tmp := f.Name()

	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(0o644)
	}

	if closeErr := f.Close(); err == nil {
		err = closeErr
	}

	if err == nil {
		err = os.Rename(tmp, target)
	}

	if err != nil {
		return errors.Join(fmt.Errorf("failed to write %s: %w", target, err), os.Remove(tmp))
	}

	return nil
}
