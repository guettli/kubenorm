package normalize

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guettli/simplesub"
)

// ReadPathsEnvsubst reads inputPaths like ReadPaths, plus the files and
// directories (recursively, *.yaml and *.yml) of envsubstPaths, in which
// ${NAME} is replaced with the value lookup returns for NAME first (for
// example os.LookupEnv), see github.com/guettli/simplesub: only ${NAME}
// with 1 to 64 characters a-z, A-Z, 0-9 and _ is replaced, $NAME stays as
// it is, a variable that is not set or an invalid ${...} is an error.
//
// The envsubst files are read before stdin, so an error comes at once and
// not after a slow "helm template" in front of kubenorm has finished. The
// substitution errors of all files are returned together, as
// "FILE:LINE: MESSAGE". A file that is read both via inputPaths and via
// envsubstPaths is an error. The resources of the envsubst files come last.
func ReadPathsEnvsubst(inputPaths, envsubstPaths []string, lookup func(string) (string, bool), stdin io.Reader) ([]Resource, error) {
	substFiles, err := collectFiles(envsubstPaths)
	if err != nil {
		return nil, err
	}

	err = checkNoOverlap(inputPaths, substFiles)
	if err != nil {
		return nil, err
	}

	substituted, err := readSubstituted(substFiles, lookup)
	if err != nil {
		return nil, err
	}

	resources, err := ReadPaths(inputPaths, stdin)
	if err != nil {
		return nil, err
	}

	return append(resources, substituted...), nil
}

// checkNoOverlap fails if one of substFiles is also one of the files of
// inputPaths.
func checkNoOverlap(inputPaths, substFiles []string) error {
	return checkNoOverlapWith(inputPaths, substFiles, "via envsubst")
}

// checkNoOverlapWith fails if one of files is also one of the files of
// inputPaths; how names the way files are read, for the error.
func checkNoOverlapWith(inputPaths, files []string, how string) error {
	paths := slices.DeleteFunc(slices.Clone(inputPaths), func(p string) bool { return p == StdinPath })

	inputFiles, err := collectFiles(paths)
	if err != nil {
		return err
	}

	seen := make(map[string]bool, len(inputFiles))

	for _, f := range inputFiles {
		abs, err := filepath.Abs(f)
		if err != nil {
			return fmt.Errorf("failed to resolve %s: %w", f, err)
		}

		seen[abs] = true
	}

	for _, f := range files {
		abs, err := filepath.Abs(f)
		if err != nil {
			return fmt.Errorf("failed to resolve %s: %w", f, err)
		}

		if seen[abs] {
			return fmt.Errorf("%s is read both as an input and %s", f, how)
		}
	}

	return nil
}

func readSubstituted(files []string, lookup func(string) (string, bool)) ([]Resource, error) {
	return readSubstitutedWith(files, lookup, ParseYAML)
}

// readSubstitutedWith is readSubstituted with another parser.
func readSubstitutedWith(files []string, lookup func(string) (string, bool), parse func([]byte, string) ([]Resource, error)) ([]Resource, error) {
	var (
		resources []Resource
		errs      []error
	)

	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			errs = append(errs, fmt.Errorf("failed to read file %s: %w", f, err))

			continue
		}

		data, err = simplesub.Substitute(data, lookup)
		if err != nil {
			errs = append(errs, withFile(f, err))

			continue
		}

		parsed, err := parse(data, f)
		if err != nil {
			// Values are inserted as they are: a value with a newline or
			// ": " can break the YAML, and shifts the line numbers.
			errs = append(errs, fmt.Errorf("%w (after envsubst)", err))

			continue
		}

		resources = append(resources, parsed...)
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	return resources, nil
}

// withFile prefixes every simplesub error with "FILE:LINE: ".
func withFile(file string, err error) error {
	var subErrs simplesub.Errors
	if !errors.As(err, &subErrs) {
		return fmt.Errorf("%s: %w", file, err)
	}

	errs := make([]error, len(subErrs))
	for i, e := range subErrs {
		errs[i] = fmt.Errorf("%s:%d: %s", file, e.Line, e.Message())
	}

	return errors.Join(errs...)
}

// ReadPatches reads the patches of Options.Patches from files and
// directories (recursively, *.yaml and *.yml). The order is the order of
// patchPaths, and within a directory the files sorted by path (byte order),
// then the documents of a file. ${NAME} is replaced with the value lookup
// returns for NAME, like in ReadPathsEnvsubst. A patch file must not be one
// of the files of otherPaths (the inputs and the envsubst paths).
func ReadPatches(patchPaths, otherPaths []string, lookup func(string) (string, bool)) ([]Resource, error) {
	files, err := collectFiles(patchPaths)
	if err != nil {
		return nil, err
	}

	err = checkNoOverlapWith(otherPaths, files, "as a patch")
	if err != nil {
		return nil, err
	}

	return readSubstitutedWith(files, lookup, parsePatches)
}

// parsePatches parses the documents of a patch file. Unlike ParseYAML, a
// document without metadata or a List is an error, not skipped: a patch
// with a typo in "metadata" must not be ignored. SOPS-encrypted patches
// are an error too.
func parsePatches(data []byte, source string) ([]Resource, error) {
	docs, err := splitDocuments(data, source)
	if err != nil {
		return nil, err
	}

	for i, doc := range docs {
		if _, ok := doc[fieldMetadata].(map[string]any); !ok {
			return nil, fmt.Errorf("document %d in %s: a patch needs apiVersion, kind and metadata with name", i+1, source)
		}

		if items, ok := doc["items"].([]any); ok && strings.HasSuffix(fmt.Sprint(doc[fieldKind]), "List") && items != nil {
			return nil, fmt.Errorf("document %d in %s: a List is not a patch, write one document per patch", i+1, source)
		}

		if isSOPSEncrypted(doc) {
			return nil, fmt.Errorf("document %d in %s: SOPS-encrypted patches are not supported", i+1, source)
		}
	}

	resources, err := ParseYAML(data, source)
	if err != nil {
		return nil, err
	}

	if len(resources) != len(docs) {
		return nil, fmt.Errorf("%s: a List is not a patch, write one document per patch", source)
	}

	return resources, nil
}
