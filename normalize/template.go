package normalize

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/flosch/pongo2/v6"
	"github.com/guettli/kubenorm/internal/walk"
	yamlv3 "go.yaml.in/yaml/v3"
)

// templateEnvFunc is the name of env("NAME") in a template.
const templateEnvFunc = "env"

// autoescapeOff switches off the autoescaping of pongo2, which is for HTML.
// pongo2 has only a global switch, which also applies to included
// templates; a {% autoescape off %} block around a template would not.
var autoescapeOff = sync.OnceFunc(func() { pongo2.SetAutoescape(false) })

// TemplateContext is what a template of ReadTemplates can use.
type TemplateContext struct {
	// Values are available as the variable "values", for example
	// {{ values.replicas }}. See ReadTemplateValues.
	Values map[string]any

	// LookupEnv is called by env("NAME"), for example os.LookupEnv. A
	// variable that is not set is an error.
	LookupEnv func(string) (string, bool)
}

// TemplateSuffixes are the file name suffixes of templates: a directory
// of ReadTemplates is searched for them.
var TemplateSuffixes = []string{".yaml.j2", ".yml.j2"}

// ReadTemplates reads the template files (*.yaml.j2, *.yml.j2) and
// directories (recursively) of templatePaths, renders each file with
// pongo2 (github.com/flosch/pongo2, Django template syntax, close to
// Jinja) and parses the result. A file of templatePaths without one of
// TemplateSuffixes is an error, and so is a *.yaml or *.yml file in a
// directory: it is not a template, and would be dropped silently.
//
// Autoescaping is off: ReadTemplates switches it off globally in pongo2
// (pongo2.SetAutoescape), which affects other users of pongo2 in the same
// program. A line with only a tag leaves an empty line, unless the tag
// starts with "{%-", which removes the whitespace before it, the line break
// included. {% include %}, {% extends %} and {% import %} resolve names
// relative to the including file, and only files below the template path
// (the directory, or the directory of the file) can be read; {% ssi %} is
// not available. Included files can have any name: only the files with
// one of TemplateSuffixes are rendered as manifests, so name partials for
// example _labels.j2, not *.yaml (an error) or *.yaml.j2 (rendered on its
// own).
//
// otherPaths are the paths read in another way (inputs, --envsubst-dir,
// --template-values, --patches): a plain YAML file of them may be in a
// template directory. The errors of all files are returned together.
func ReadTemplates(templatePaths, otherPaths []string, tctx TemplateContext) ([]Resource, error) {
	autoescapeOff()

	files, roots, err := collectAllTemplateFiles(templatePaths, otherPaths)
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

	for i, f := range files {
		data, err := renderTemplateFile(f, roots[i], tctx)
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

// collectAllTemplateFiles returns the templates of templatePaths and, for
// each, the directory it may include from.
func collectAllTemplateFiles(templatePaths, otherPaths []string) ([]string, []string, error) {
	readElsewhere, err := absFiles(otherPaths)
	if err != nil {
		return nil, nil, err
	}

	var (
		files []string
		roots []string
		index = map[string]int{}
	)

	for _, p := range templatePaths {
		if p == StdinPath {
			return nil, nil, errors.New("templates can't be read from stdin")
		}

		found, root, err := collectTemplateFiles(p, readElsewhere)
		if err != nil {
			return nil, nil, err
		}

		for _, f := range found {
			abs, err := fileKey(f)
			if err != nil {
				return nil, nil, fmt.Errorf("failed to resolve %s: %w", f, err)
			}

			i, ok := index[abs]
			if !ok {
				index[abs] = len(files)
				files = append(files, f)
				roots = append(roots, root)

				continue
			}

			// Given twice, as a file and in a directory: includes may read
			// everything below the wider root, independent of the order.
			if isBelow(roots[i], root) {
				roots[i] = root
			}
		}
	}

	return files, roots, nil
}

// collectTemplateFiles returns the templates of path, a file or a
// directory, sorted, and the directory templates may include from. A plain
// YAML file in a directory is an error, unless it is in readElsewhere
// (absolute paths), like a --template-values file next to the templates.
func collectTemplateFiles(path string, readElsewhere map[string]bool) ([]string, string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", fmt.Errorf("failed to inspect %q: %w", path, err)
	}

	if !info.IsDir() {
		if !isTemplateFile(path) {
			return nil, "", fmt.Errorf("template %s: the name must end with %s", path, strings.Join(TemplateSuffixes, " or "))
		}

		return []string{path}, filepath.Dir(path), nil
	}

	var (
		files []string
		plain []string
	)

	err = walk.Files(path, nil, func(p string) error {
		switch {
		case isTemplateFile(p):
			files = append(files, p)
		case isYAMLFile(p):
			abs, err := fileKey(p)
			if err != nil {
				return fmt.Errorf("failed to resolve %s: %w", p, err)
			}

			if !readElsewhere[abs] {
				plain = append(plain, p)
			}
		}

		return nil
	})
	if err != nil {
		return nil, "", fmt.Errorf("failed to walk directory %s: %w", path, err)
	}

	if len(plain) > 0 {
		sort.Strings(plain)

		return nil, "", fmt.Errorf("template directory %s contains %s: not a template (%s), rename it or move it out of the directory", path, strings.Join(plain, ", "), strings.Join(TemplateSuffixes, ", "))
	}

	if len(files) == 0 {
		return nil, "", fmt.Errorf("template directory %s contains no templates (%s)", path, strings.Join(TemplateSuffixes, ", "))
	}

	sort.Strings(files)

	return files, path, nil
}

// isTemplateFile reports whether the name ends with one of
// TemplateSuffixes, ignoring case like isYAMLFile.
func isTemplateFile(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	for _, suffix := range TemplateSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}

	return false
}

func templateInputError(path string) error {
	return fmt.Errorf("%s is a template, read it with --template-dir", path)
}

// isBelow reports whether dir is below (or equal to) root; both are
// resolved to absolute paths.
func isBelow(dir, root string) bool {
	absDir, err1 := filepath.Abs(dir)
	absRoot, err2 := filepath.Abs(root)

	if err1 != nil || err2 != nil {
		return false
	}

	rel, err := filepath.Rel(absRoot, absDir)

	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// absFiles returns the resolved paths (see fileKey) of the files of paths (see
// collectFiles), without stdin.
func absFiles(paths []string) (map[string]bool, error) {
	files, err := collectFiles(slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return p == StdinPath }))
	if err != nil {
		return nil, err
	}

	abs := make(map[string]bool, len(files))

	for _, f := range files {
		a, err := fileKey(f)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve %s: %w", f, err)
		}

		abs[a] = true
	}

	return abs, nil
}

func renderTemplateFile(file, root string, tctx TemplateContext) ([]byte, error) {
	absFile, err := filepath.Abs(file)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve %s: %w", file, err)
	}

	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve %s: %w", root, err)
	}

	loader := &templateLoader{root: absRoot}
	set := pongo2.NewSet("kubenorm", loader)

	// ssi includes any file, without the root check of the loader.
	err = set.BanTag("ssi")
	if err != nil {
		return nil, fmt.Errorf("failed to set up templates: %w", err)
	}

	tpl, err := set.FromFile(absFile)
	if err != nil {
		return nil, templateError(file, absFile, loader, err)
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
		return nil, templateError(file, absFile, loader, err)
	}

	return out, nil
}

// templateLoader reads templates relative to the including template, but
// only below root.
type templateLoader struct {
	root string

	// rejected is the last path outside of root, for the error message:
	// pongo2 replaces the error of Get with "unable to resolve template".
	rejected string
}

func (l *templateLoader) Abs(base, name string) string {
	// "/etc/x" is absolute on every OS: on Windows it is not
	// filepath.IsAbs (no drive), but rooted, so Get rejects it instead of
	// reading tpl/etc/x. So is a name with a drive, like C:x.
	if filepath.IsAbs(name) || strings.HasPrefix(filepath.ToSlash(name), "/") || filepath.VolumeName(name) != "" {
		return filepath.Clean(name)
	}

	if base == "" {
		return filepath.Join(l.root, name)
	}

	return filepath.Join(filepath.Dir(base), name)
}

func (l *templateLoader) Get(path string) (io.Reader, error) {
	rel, err := filepath.Rel(l.root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		l.rejected = path

		return nil, fmt.Errorf("%s is outside of %s", path, l.root)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read template: %w", err)
	}

	return bytes.NewReader(data), nil
}

// envFunc is env("NAME") in a template.
func envFunc(lookup func(string) (string, bool)) func(string) (string, error) {
	return func(name string) (string, error) {
		if lookup != nil {
			v, ok := lookup(name)
			if ok {
				return v, nil
			}
		}

		return "", fmt.Errorf("environment variable %s is not set", name)
	}
}

// templateError is "FILE:LINE:COL: MESSAGE" for a pongo2 error. file is
// the template as given, absFile its absolute path: pongo2 names files by
// their absolute path.
func templateError(file, absFile string, loader *templateLoader, err error) error {
	var perr *pongo2.Error
	if !errors.As(err, &perr) {
		return fmt.Errorf("%s: %w", file, err)
	}

	msg := err.Error()
	if perr.OrigError != nil {
		msg = perr.OrigError.Error()
	}

	if loader.rejected != "" && strings.Contains(msg, "unable to resolve template") {
		msg = fmt.Sprintf("%s: %s is outside of the template directory %s", msg, loader.rejected, loader.root)
	}

	// An error in an included template names that file. An include that
	// can't be resolved names the missing file, but the position is the
	// one of the include tag, in a file the error does not name.
	unresolved := strings.Contains(msg, "unable to resolve template")
	if perr.Filename != "" && perr.Filename != absFile && !strings.HasPrefix(perr.Filename, "<") && !unresolved {
		file = perr.Filename
	}

	if perr.Line > 0 {
		return fmt.Errorf("%s:%d:%d: %s", file, perr.Line, perr.Column, msg)
	}

	return fmt.Errorf("%s: %s", file, msg)
}

// ReadTemplateValues reads YAML files with one mapping each and merges
// them: a top-level key of a later file replaces the one of an earlier
// file. Duplicate keys, more than one document and a file that is one of
// the files of otherPaths are errors.
//
// Values render like YAML, not like Go: a float as 1.0 or 0.1 (not
// 1.000000), a timestamp as written, a boolean as true or false, a list or a
// mapping as JSON (which is YAML too). Numbers and booleans keep their type
// for comparisons and arithmetic.
func ReadTemplateValues(files, otherPaths []string) (map[string]any, error) {
	err := checkNoOverlapWith(otherPaths, files, "as template values")
	if err != nil {
		return nil, err
	}

	values := map[string]any{}

	for _, f := range files {
		m, err := readTemplateValuesFile(f)
		if err != nil {
			return nil, err
		}

		maps.Copy(values, m)
	}

	return values, nil
}

func readTemplateValuesFile(file string) (map[string]any, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("failed to read template values %s: %w", file, err)
	}

	dec := yamlv3.NewDecoder(bytes.NewReader(data))

	var doc yamlv3.Node

	err = dec.Decode(&doc)
	if errors.Is(err, io.EOF) {
		return map[string]any{}, nil
	}

	if err != nil {
		return nil, fmt.Errorf("template values %s: %s", file, strings.TrimPrefix(err.Error(), "yaml: "))
	}

	var extra yamlv3.Node

	err = dec.Decode(&extra)
	if !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("template values %s: only one YAML document is allowed", file)
	}

	root := &doc
	if len(doc.Content) > 0 {
		root = deref(doc.Content[0])
	}

	if root.Kind == yamlv3.DocumentNode || isNull(root) {
		return map[string]any{}, nil
	}

	if root.Kind != yamlv3.MappingNode {
		return nil, fmt.Errorf("template values %s: line %d: a mapping is needed", file, root.Line)
	}

	m, err := templateMapping(root)
	if err != nil {
		return nil, fmt.Errorf("template values %s: %w", file, err)
	}

	return m, nil
}

// deref follows aliases.
func deref(n *yamlv3.Node) *yamlv3.Node {
	for n.Kind == yamlv3.AliasNode && n.Alias != nil {
		n = n.Alias
	}

	return n
}

func isNull(n *yamlv3.Node) bool {
	return n.Kind == yamlv3.ScalarNode && n.ShortTag() == "!!null"
}

// Types of template values, which render like YAML and not like Go.
type (
	templateFloat float64
	templateBool  bool
	templateList  []any
	templateMap   map[string]any
)

// String is the shortest representation, with ".0" for a whole number.
func (f templateFloat) String() string {
	s := strconv.FormatFloat(float64(f), 'g', -1, 64)
	if !strings.ContainsAny(s, ".eIN") {
		s += ".0"
	}

	return s
}

func (b templateBool) String() string { return strconv.FormatBool(bool(b)) }

func (l templateList) String() string { return jsonString(l) }

func (m templateMap) String() string { return jsonString(m) }

func jsonString(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("<%v>", err)
	}

	return string(data)
}

// templateValue converts a YAML node, which is not null, to a template
// value.
func templateValue(n *yamlv3.Node) (any, error) {
	n = deref(n)

	switch n.Kind {
	case yamlv3.MappingNode:
		return templateMapping(n)
	case yamlv3.SequenceNode:
		l := make(templateList, 0, len(n.Content))

		for _, c := range n.Content {
			if isNull(deref(c)) {
				l = append(l, nil)

				continue
			}

			val, err := templateValue(c)
			if err != nil {
				return nil, err
			}

			l = append(l, val)
		}

		return l, nil
	case yamlv3.ScalarNode:
		return templateScalar(n)
	case yamlv3.DocumentNode, yamlv3.AliasNode:
		return nil, fmt.Errorf("line %d: unsupported YAML node", n.Line)
	default:
		return nil, fmt.Errorf("line %d: unsupported YAML node", n.Line)
	}
}

func templateMapping(n *yamlv3.Node) (templateMap, error) {
	m := make(templateMap, len(n.Content)/2)

	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Kind != yamlv3.ScalarNode {
			return nil, fmt.Errorf("line %d: a key must be a scalar", k.Line)
		}

		if k.ShortTag() == "!!merge" {
			return nil, fmt.Errorf("line %d: merge keys (<<) are not supported", k.Line)
		}

		if _, dup := m[k.Value]; dup {
			return nil, fmt.Errorf("line %d: duplicate key %q", k.Line, k.Value)
		}

		if isNull(deref(v)) {
			m[k.Value] = nil

			continue
		}

		val, err := templateValue(v)
		if err != nil {
			return nil, err
		}

		m[k.Value] = val
	}

	return m, nil
}

func templateScalar(n *yamlv3.Node) (any, error) {
	var (
		v   any
		err error
	)

	switch n.ShortTag() {
	case "!!bool":
		var b bool

		err = n.Decode(&b)
		v = templateBool(b)
	case "!!int":
		var i int

		err = n.Decode(&i)
		v = i
	case "!!float":
		var f float64

		err = n.Decode(&f)
		v = templateFloat(f)
	default:
		// Strings, and timestamps as written.
		v = n.Value
	}

	if err != nil {
		return nil, fmt.Errorf("line %d: %w", n.Line, err)
	}

	return v, nil
}
