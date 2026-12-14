package normalize

import (
	"errors"
	"fmt"
	"os"

	"github.com/guettli/simplesub"
)

// ReadEnvsubstPaths reads all resources from files and directories
// (recursively, *.yaml and *.yml) like ReadPaths, but replaces ${NAME} with
// the environment variable NAME first, see github.com/guettli/simplesub:
// only ${NAME} with 1 to 64 characters a-z, A-Z, 0-9 and _ is replaced,
// $NAME stays as it is, a variable that is not set or an invalid ${...} is
// an error. All files are checked, and all errors are returned as
// "FILE:LINE: MESSAGE", before the first resource is returned.
func ReadEnvsubstPaths(paths []string) ([]Resource, error) {
	files, err := collectFiles(paths)
	if err != nil {
		return nil, err
	}

	var (
		resources []Resource
		errs      []error
	)

	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("failed to read file %s: %w", f, err)
		}

		data, err = simplesub.SubstituteEnv(data)
		if err != nil {
			errs = append(errs, withFile(f, err))

			continue
		}

		parsed, err := ParseYAML(data, f)
		if err != nil {
			errs = append(errs, err)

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
