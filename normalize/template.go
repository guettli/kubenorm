package normalize

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/flosch/pongo2/v6"
	yamlv3 "go.yaml.in/yaml/v3"
)

// Autoescaping is for HTML. pongo2 switches it on and off only globally
// (pongo2.SetAutoescape), so every template is wrapped in an autoescape
// block instead: that leaves other users of pongo2 in the same program
// alone. The prefix has no newline, so line numbers stay as they are.
const (
	templatePrefix = "{% autoescape off %}"
	templateSuffix = "{% endautoescape %}"

	// templateEnvFunc is the name of env("NAME") in a template.
	templateEnvFunc = "env"
)

// TemplateContext is what a template of ReadTemplates can use.
type TemplateContext struct {
	// Values are available as the variable "values", for example
	// {{ values.replicas }}. See ReadTemplateValues.
	Values map[string]any

	// LookupEnv is called by env("NAME"), for example os.LookupEnv. A
	// variable that is not set is an error.
	LookupEnv func(string) (string, bool)
}

// ReadTemplates reads the files and directories (recursively, *.yaml and
// *.yml) of templatePaths, renders each file with pongo2
// (github.com/flosch/pongo2, Django template syntax) and parses the result.
// Autoescaping is off. {% include %} and {% import %} resolve names
// relative to the directory of the template; give included files another
// extension (for example .tpl), so that a directory input does not read
// them as manifests.
//
// The errors of all files are returned together. A template file must not
// be one of the files of otherPaths (the inputs and the --envsubst paths).
func ReadTemplates(templatePaths, otherPaths []string, tctx TemplateContext) ([]Resource, error) {
	files, err := collectFiles(templatePaths)
	if err != nil {
		return nil, err
	}

	err = checkNoOverlapWith(otherPaths, files, "as a template")
	if err != nil {
		return nil, err
	}

	var (
		resources []Resource
		errs      []error
	)

	for _, f := range files {
		data, err := renderTemplateFile(f, tctx)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		parsed, err := ParseYAML(data, f)
		if err != nil {
			errs = append(errs, fmt.Errorf("%w (after rendering the template)", err))

			continue
		}

		resources = append(resources, parsed...)
	}

	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}

	return resources, nil
}

func renderTemplateFile(file string, tctx TemplateContext) ([]byte, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("failed to read file %s: %w", file, err)
	}

	loader, err := pongo2.NewLocalFileSystemLoader(filepath.Dir(file))
	if err != nil {
		return nil, fmt.Errorf("template %s: %w", file, err)
	}

	set := pongo2.NewSet("kubenorm", loader)

	tpl, err := set.FromBytes(slices.Concat([]byte(templatePrefix), data, []byte(templateSuffix)))
	if err != nil {
		return nil, templateError(file, err)
	}

	values := tctx.Values
	if values == nil {
		values = map[string]any{}
	}

	out, err := tpl.ExecuteBytes(pongo2.Context{
		"values":        values,
		templateEnvFunc: envFunc(tctx.LookupEnv),
	})
	if err != nil {
		return nil, templateError(file, err)
	}

	return out, nil
}

// envFunc is env("NAME") in a template.
func envFunc(lookup func(string) (string, bool)) func(string) (string, error) {
	return func(name string) (string, error) {
		if lookup == nil {
			return "", fmt.Errorf("environment variable %s is not set", name)
		}

		v, ok := lookup(name)
		if !ok {
			return "", fmt.Errorf("environment variable %s is not set", name)
		}

		return v, nil
	}
}

// templateError is "FILE:LINE:COL: MESSAGE" for a pongo2 error.
func templateError(errFile string, err error) error {
	file := errFile

	var perr *pongo2.Error
	if !errors.As(err, &perr) {
		return fmt.Errorf("%s: %w", file, err)
	}

	msg := err.Error()
	if perr.OrigError != nil {
		msg = perr.OrigError.Error()
	}

	// An error in an included template names that file.
	included := perr.Filename != "" && !strings.HasPrefix(perr.Filename, "<")
	if included {
		file = perr.Filename
		if !filepath.IsAbs(file) {
			file = filepath.Join(filepath.Dir(errFile), file)
		}
	}

	if perr.Line > 0 {
		col := perr.Column
		if perr.Line == 1 && !included {
			// The autoescape prefix is on line 1.
			col -= len(templatePrefix)
		}

		return fmt.Errorf("%s:%d:%d: %s", file, perr.Line, max(col, 1), msg)
	}

	return fmt.Errorf("%s: %s", file, msg)
}

// ReadTemplateValues reads YAML files with a mapping each and merges them:
// a top-level key of a later file replaces the one of an earlier file.
// Duplicate keys in a file are an error.
func ReadTemplateValues(files []string) (map[string]any, error) {
	values := map[string]any{}

	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("failed to read template values %s: %w", f, err)
		}

		var m map[string]any

		err = yamlv3.Unmarshal(data, &m)
		if err != nil {
			return nil, fmt.Errorf("template values %s: %s", f, strings.TrimPrefix(err.Error(), "yaml: "))
		}

		maps.Copy(values, m)
	}

	return values, nil
}
