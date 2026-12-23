package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guettli/kubenorm/internal/walk"
	"github.com/guettli/kubenorm/normalize"
	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/util/validation"
)

// inputDirs are the input flags of norm and explain: the directories, and
// the files of --template-values and --patches.
type inputDirs struct {
	static, envsubst, template []string
	normalized                 []string
	templateValues, patches    []string
	namespaces                 []string // --input-namespace PATH=NS

	// implicitStdin is set by minimumArgs if stdin is read without "-".
	implicitStdin bool

	// Deprecated flags of norm, which also take files.
	oldEnvsubst, oldTemplate []string
}

func (d *inputDirs) register(cmd *cobra.Command) {
	cmd.Flags().StringArrayVar(&d.static, "static-dir", nil, "Read the manifests of this directory as they are, like a directory argument (repeatable)")
	cmd.Flags().StringArrayVar(&d.envsubst, "envsubst-dir", nil, "Read the manifests of this directory, but replace ${NAME} with the environment variable NAME first; fails if a variable is not set (repeatable)")
	cmd.Flags().StringArrayVar(&d.template, "template-dir", nil, "Render the templates (*.yaml.j2, *.yml.j2) of this directory with pongo2 (Django/Jinja syntax) and read the result, with {{ values.KEY }} of --template-values and {{ env(\"NAME\") }} (repeatable)")
	cmd.Flags().StringArrayVar(&d.normalized, "normalized-dir", nil, "Read the manifests of this directory like --static-dir, but fail with exit code 2, and write nothing, if one is not normalized; the diff goes to stderr (repeatable)")
	cmd.Flags().StringArrayVar(&d.namespaces, "input-namespace", nil, "PATH=NS: like --add-namespace-if-missing NS, but only for the resources of the input PATH (an argument, a directory of --static-dir, --envsubst-dir or --template-dir, or \"-\", as given); wins over --add-namespace-if-missing (repeatable)")
	cmd.Flags().StringArrayVar(&d.templateValues, "template-values", nil, "YAML file with a mapping, available as \"values\" in the templates of --template-dir; a top-level key of a later file replaces an earlier one (repeatable)")
	registerPatchesFlag(cmd, &d.patches)
}

// registerDeprecated registers the deprecated forms of --envsubst-dir and
// --template-dir, which also take files. Only norm has them.
func (d *inputDirs) registerDeprecated(cmd *cobra.Command) {
	const hint = "it will be removed, use %s (directories only: move a single file into a directory)"

	cmd.Flags().StringArrayVar(&d.oldEnvsubst, "envsubst", nil, "")
	cmd.Flags().StringArrayVar(&d.oldTemplate, "template", nil, "")
	_ = cmd.Flags().MarkDeprecated("envsubst", fmt.Sprintf(hint, "--envsubst-dir"))
	_ = cmd.Flags().MarkDeprecated("template", fmt.Sprintf(hint, "--template-dir"))
}

func (d *inputDirs) any() bool {
	return len(d.static)+len(d.envsubst)+len(d.template)+len(d.normalized)+len(d.oldEnvsubst)+len(d.oldTemplate) > 0
}

// minimumArgs requires an argument, unless a directory flag is given or
// stdin is a regular file with unread content ("kubenorm norm < x.yaml"):
// then stdin is read as if "-" was given. A pipe is never read without "-":
// whether its writer has written yet is a matter of timing, and in a
// "while read" loop it is the input of the loop.
func (d *inputDirs) minimumArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 || d.any() {
		return nil
	}

	if f, ok := cmd.InOrStdin().(*os.File); ok && fileHasUnreadContent(f) {
		d.implicitStdin = true

		return nil
	}

	flags := ""
	if cmd.Flags().Lookup("static-dir") != nil {
		flags = " or a directory flag"
	}

	return fmt.Errorf(`requires at least 1 arg (a file, a directory or "-" for stdin)%s; `+
		`without "-", stdin is read only if it is a file ("%s < x.yaml"), never a pipe`, flags, cmd.CommandPath())
}

// resolve checks that the directory flags name directories and returns the
// inputs: the arguments and --static-dir, --envsubst-dir and --template-dir
// (with their deprecated forms, which also take files).
func (d *inputDirs) resolve(args []string) (inputs, error) {
	for _, f := range []struct {
		name  string
		paths []string
	}{{"--static-dir", d.static}, {"--envsubst-dir", d.envsubst}, {"--template-dir", d.template}, {"--normalized-dir", d.normalized}} {
		for _, p := range f.paths {
			info, err := os.Stat(p)
			if err != nil {
				return inputs{}, fmt.Errorf("%s %s: %w", f.name, p, err)
			}

			if !info.IsDir() {
				return inputs{}, fmt.Errorf("%s %s: not a directory", f.name, p)
			}
		}
	}

	if d.implicitStdin {
		args = []string{normalize.StdinPath}
	}

	in := inputs{
		args:           slices.Concat(args, d.static, d.normalized),
		envsubst:       slices.Concat(d.envsubst, d.oldEnvsubst),
		templates:      slices.Concat(d.template, d.oldTemplate),
		templateValues: d.templateValues,
		patches:        d.patches,
	}

	in.list = in.inputList()
	for i := len(args) + len(d.static); i < len(in.args); i++ {
		in.list[i].normalized = true
	}

	err := setInputNamespaces(in.list, d.namespaces)
	if err != nil {
		return inputs{}, err
	}

	return in, nil
}

// checkNamespaceFlags fails if --input-namespace is combined with
// --overwrite-namespace. It runs before the inputs are read.
func checkNamespaceFlags(flags *normFlags, in inputs) error {
	if strings.TrimSpace(flags.overwriteNamespace) == "" {
		return nil
	}

	if slices.ContainsFunc(in.list, func(i input) bool { return i.namespace != "" }) {
		return errors.New("--input-namespace and --overwrite-namespace are mutually exclusive: --overwrite-namespace sets the namespace of every input")
	}

	return nil
}

// setInputNamespaces sets the namespaces of the PATH=NS values of
// --input-namespace. PATH must be one of the inputs, as given (a trailing
// slash does not count), and not a --normalized-dir.
func setInputNamespaces(list []input, values []string) error {
	for _, v := range values {
		// A namespace has no "=", a path might.
		i := strings.LastIndex(v, "=")
		if i <= 0 {
			return fmt.Errorf("--input-namespace %q: want PATH=NAMESPACE", v)
		}

		path, ns := v[:i], v[i+1:]

		if errs := validation.IsDNS1123Label(ns); len(errs) > 0 {
			return fmt.Errorf("--input-namespace %q: invalid namespace %q: %s", v, ns, strings.Join(errs, "; "))
		}

		found := false

		for j := range list {
			in := &list[j]
			if !samePath(in.path, path) {
				continue
			}

			found = true

			switch {
			case in.normalized:
				return fmt.Errorf("--input-namespace %q: %s is a --normalized-dir, whose manifests must have their namespace already; read it with --static-dir", v, path)
			case in.namespace != "":
				return fmt.Errorf("--input-namespace %q: %s is given twice", v, path)
			}

			in.namespace = ns
		}

		if !found {
			return fmt.Errorf("--input-namespace %q: %s is not an input: give it as an argument or with --static-dir, --envsubst-dir or --template-dir, exactly as in --input-namespace", v, path)
		}
	}

	return nil
}

// samePath reports whether a and b are the same input path, as given:
// "dir" and "dir/" are, "dir" and "./dir" too, "dir" and "/abs/dir" not.
func samePath(a, b string) bool {
	if a == normalize.StdinPath || b == normalize.StdinPath {
		return a == b
	}

	return filepath.Clean(a) == filepath.Clean(b)
}

func registerPatchesFlag(cmd *cobra.Command, patches *[]string) {
	cmd.Flags().StringArrayVar(patches, "patches", nil, "Apply the patches of this file or directory (sorted by path) before normalizing, with ${NAME} replaced like --envsubst-dir; a patch that matches nothing is an error (repeatable)")
}

// inputs are the paths a command reads.
type inputs struct {
	args           []string // inputs: files, directories, "-"
	envsubst       []string
	templates      []string
	templateValues []string
	patches        []string
	// list holds args, envsubst and templates with their attributes; nil
	// means inputList.
	list []input
}

// How an input is read.
const (
	readAsIs     = ""
	readEnvsubst = "via envsubst"
	readTemplate = "as a template"
)

// input is one input path and how it is read.
type input struct {
	path       string
	how        string // readAsIs, readEnvsubst or readTemplate
	namespace  string // --input-namespace
	normalized bool   // --normalized-dir
}

// inputOrigin holds the attributes of the input a resource was read from.
type inputOrigin struct {
	namespace  string
	normalized bool
}

// inputList returns args, envsubst and templates as inputs, in this order.
func (in inputs) inputList() []input {
	if in.list != nil {
		return in.list
	}

	var list []input

	for _, group := range []struct {
		how   string
		paths []string
	}{{readAsIs, in.args}, {readEnvsubst, in.envsubst}, {readTemplate, in.templates}} {
		for _, p := range group.paths {
			list = append(list, input{path: p, how: group.how})
		}
	}

	return list
}

// readsStdin reports whether one of the inputs is stdin ("-").
func (in inputs) readsStdin() bool {
	for _, paths := range [][]string{in.args, in.envsubst, in.templates} {
		if slices.Contains(paths, normalize.StdinPath) {
			return true
		}
	}

	return false
}

// withPatches returns opts with the patches of in.patches.
func withPatches(opts *normalize.Options, in inputs) (*normalize.Options, error) {
	if len(in.patches) == 0 {
		return opts, nil
	}

	other := slices.DeleteFunc(slices.Concat(in.args, in.envsubst, in.templateValues), func(p string) bool { return p == normalize.StdinPath })

	patches, err := normalize.ReadPatches(in.patches, other, os.LookupEnv)
	if err != nil {
		return nil, err
	}

	with := *opts
	with.Patches = patches

	return &with, nil
}

// readInputs is the input reader of every command: it reads in (see
// readInputSets).
func readInputs(cmd *cobra.Command, in inputs) ([]normalize.Resource, error) {
	resources, _, err := readInputsOrigins(cmd, in)

	return resources, err
}

// readInputsOrigins is readInputs, and also returns the inputOrigin of every
// resource.
func readInputsOrigins(cmd *cobra.Command, in inputs) ([]normalize.Resource, []inputOrigin, error) {
	sets, origins, err := readInputSets(cmd, in)
	if err != nil {
		return nil, nil, err
	}

	return sets[0], origins[0], nil
}

// readInputSets reads each set of inputs (see readSet), diff reads its two
// sides as two sets. Then it fails if stdin has unread content (see
// checkUnreadStdin).
func readInputSets(cmd *cobra.Command, sets ...inputs) ([][]normalize.Resource, [][]inputOrigin, error) {
	out := make([][]normalize.Resource, len(sets))
	origins := make([][]inputOrigin, len(sets))
	readsStdin := false

	for i, in := range sets {
		resources, from, err := readSet(cmd.InOrStdin(), in)
		if err != nil {
			return nil, nil, err
		}

		out[i], origins[i] = resources, from
		readsStdin = readsStdin || in.readsStdin()
	}

	if !readsStdin {
		err := checkUnreadStdin(cmd, cmd.InOrStdin())
		if err != nil {
			return nil, nil, err
		}
	}

	var dirs []string
	for _, in := range sets {
		dirs = slices.Concat(dirs, in.args, in.envsubst, in.templates, in.patches)
	}

	warnSkippedDirs(cmd.ErrOrStderr(), dirs)

	return out, origins, nil
}

// warnSkippedDirs warns about the directories that reading paths skips,
// see walk.Files.
func warnSkippedDirs(w io.Writer, paths []string) {
	for _, msg := range walk.Warnings(slices.Compact(slices.Sorted(slices.Values(paths)))) {
		fmt.Fprintln(w, "Warning: "+msg)
	}
}

// readSet reads every input on its own, so that each resource gets the
// inputOrigin of its input: the templates of --template-dir first (see
// normalize.ReadTemplates), then the files and directories, as they are or
// with ${NAME} replaced (normalize.ReadPathsEnvsubst), then stdin. An error
// comes at once and not after a slow "helm template" in front of kubenorm.
// The resources of stdin come first, the templated ones last. A file that
// is read via several inputs is read once (see mergeInputs).
func readSet(stdin io.Reader, in inputs) ([]normalize.Resource, []inputOrigin, error) {
	if len(in.templateValues) > 0 && len(in.templates) == 0 {
		return nil, nil, errors.New("--template-values needs --template-dir")
	}

	list := in.inputList()
	perInput := make([][]normalize.Resource, len(list))

	read, err := inputReader(in)
	if err != nil {
		return nil, nil, err
	}

	stdinAt := -1

	// Templates first, then the other files: their errors come at once.
	for _, how := range []string{readTemplate, readAsIs, readEnvsubst} {
		for i, input := range list {
			if input.how != how {
				continue
			}

			if input.path == normalize.StdinPath && how == readAsIs {
				if stdinAt < 0 {
					stdinAt = i
				}

				continue
			}

			perInput[i], err = read(input)
			if err != nil {
				return nil, nil, err
			}
		}
	}

	if stdinAt >= 0 {
		resources, err := normalize.ReadPaths([]string{normalize.StdinPath}, stdin)
		if err != nil {
			return nil, nil, err
		}

		perInput[stdinAt] = resources
	}

	return mergeInputs(list, perInput, stdinAt)
}

// inputReader returns a function that reads one input, but not stdin.
func inputReader(in inputs) (func(input) ([]normalize.Resource, error), error) {
	other := slices.DeleteFunc(slices.Concat(in.args, in.envsubst), func(p string) bool { return p == normalize.StdinPath })

	var tctx normalize.TemplateContext

	if len(in.templates) > 0 {
		values, err := normalize.ReadTemplateValues(in.templateValues, other)
		if err != nil {
			return nil, err
		}

		tctx = normalize.TemplateContext{Values: values, LookupEnv: os.LookupEnv}
	}

	return func(input input) ([]normalize.Resource, error) {
		switch input.how {
		case readTemplate:
			return normalize.ReadTemplates([]string{input.path}, slices.Concat(other, in.templateValues, in.patches), tctx)
		case readEnvsubst:
			return normalize.ReadPathsEnvsubst(nil, []string{input.path}, os.LookupEnv, nil)
		default:
			return normalize.ReadPaths([]string{input.path}, nil)
		}
	}, nil
}

// mergeInputs concatenates the resources of the inputs: stdin first, the
// templates last. A file read via several inputs (a directory and a file in
// it, a symlink to it) is kept once, with the attributes of all of them: it
// is checked if one is a --normalized-dir, and the inputs must agree on
// --input-namespace. A file must not be read both as it is and via
// envsubst or as a template.
func mergeInputs(list []input, perInput [][]normalize.Resource, stdinAt int) ([]normalize.Resource, []inputOrigin, error) {
	order := make([]int, 0, len(list))
	if stdinAt >= 0 {
		order = append(order, stdinAt)
	}

	for _, how := range []string{readAsIs, readEnvsubst, readTemplate} {
		for i, input := range list {
			if input.how == how && i != stdinAt && input.path != normalize.StdinPath {
				order = append(order, i)
			}
		}
	}

	type seenFile struct {
		input   int   // index in list
		indices []int // of its resources in the result
	}

	var (
		resources []normalize.Resource
		origins   []inputOrigin
		seen      = map[string]*seenFile{}
	)

	for _, i := range order {
		keys := map[string]string{} // source -> file key

		for _, r := range perInput[i] {
			key, ok := keys[r.Source]
			if !ok {
				var err error

				key, err = sourceKey(r.Source)
				if err != nil {
					return nil, nil, err
				}

				keys[r.Source] = key
			}

			first, ok := seen[key]
			if !ok {
				first = &seenFile{input: i}
				seen[key] = first
			}

			if first.input == i {
				first.indices = append(first.indices, len(resources))
				resources = append(resources, r)
				origins = append(origins, inputOrigin{namespace: list[i].namespace, normalized: list[i].normalized})

				continue
			}

			err := mergeOrigin(r.Source, list[first.input], list[i], first.indices, origins)
			if err != nil {
				return nil, nil, err
			}
		}
	}

	return resources, origins, nil
}

// mergeOrigin merges the attributes of the input b into the resources of a
// file that was read via the input a first.
func mergeOrigin(source string, a, b input, indices []int, origins []inputOrigin) error {
	if a.how != b.how {
		how := b.how
		if how == readAsIs {
			how = a.how
		}

		return fmt.Errorf("%s is read both as an input and %s", source, how)
	}

	if a.namespace != b.namespace {
		return fmt.Errorf("%s is read via %s and via %s, with different --input-namespace: read it via one input only", source, a.path, b.path)
	}

	if b.normalized {
		for _, j := range indices {
			origins[j].normalized = true
		}
	}

	return nil
}

// sourceKey identifies the file of a source: its absolute path with
// symlinks resolved, so that a file read via two paths is one file.
func sourceKey(source string) (string, error) {
	if source == normalize.StdinPath {
		return source, nil
	}

	abs, err := filepath.Abs(filepath.FromSlash(source))
	if err != nil {
		return "", fmt.Errorf("failed to resolve %s: %w", source, err)
	}

	resolved, err := walk.Resolve(abs)
	if err != nil {
		return abs, nil //nolint:nilerr // the file was read, so this does not happen; abs still identifies it
	}

	return resolved, nil
}

// withInputNamespaces returns opts with the namespaces of --input-namespace:
// origins are the origins of the resources given to Process.
func withInputNamespaces(opts *normalize.Options, origins []inputOrigin) *normalize.Options {
	if !slices.ContainsFunc(origins, func(o inputOrigin) bool { return o.namespace != "" }) {
		return opts
	}

	with := *opts
	with.AddNamespaceIfMissingFunc = func(i int, _ normalize.Resource) string { return origins[i].namespace }

	return &with
}

// normalizedOnly returns the resources of a --normalized-dir.
func normalizedOnly(resources []normalize.Resource, origins []inputOrigin) []normalize.Resource {
	var out []normalize.Resource

	for i, r := range resources {
		if origins[i].normalized {
			out = append(out, r)
		}
	}

	return out
}

// readCRDs reads the files and directories of --crds with the reader of
// the inputs. Stdin is not supported: it is for the inputs.
func readCRDs(paths []string) ([]normalize.Resource, error) {
	if slices.Contains(paths, normalize.StdinPath) {
		return nil, errors.New("--crds: stdin is not supported")
	}

	crds, _, err := readSet(nil, inputs{args: paths})
	if err != nil {
		return nil, fmt.Errorf("--crds: %w", err)
	}

	return crds, nil
}

// noteSOPS notes skipped SOPS-encrypted documents on stderr. Only the
// commands that normalize skip them; duplicates and api-versions do not.
func noteSOPS(cmd *cobra.Command, resources []normalize.Resource) {
	for _, r := range resources {
		if r.SOPSEncrypted {
			fmt.Fprintf(cmd.ErrOrStderr(), "Skipped SOPS-encrypted %s (normalizing would break its MAC)\n", r.RelPath())
		}
	}
}

// checkUnreadStdin fails if stdin has unread content; the caller calls it
// only if "-" is not one of the inputs. Then kubenorm would ignore stdin:
// the output would silently miss the piped resources ("cat out.yaml |
// kubenorm norm --static-dir x/"), or the writer of the pipe would die of
// SIGPIPE. It runs after the inputs are read, before anything is written,
// so a writer had time to fill the pipe.
//
// An empty pipe is fine: CI runners like GitHub Actions hand over an empty
// pipe as stdin. Sockets and terminals are not checked.
func checkUnreadStdin(cmd *cobra.Command, stdin io.Reader) error {
	f, ok := stdin.(*os.File)
	if !ok {
		return nil
	}

	if !hasUnreadContent(f) {
		return nil
	}

	return fmt.Errorf(`stdin has content, but "-" is not given, so stdin would be ignored: `+
		`pass "-" to read stdin (for example "helm template ... | %s - DIR"), or redirect stdin from %s`, cmd.CommandPath(), os.DevNull)
}

// fileHasUnreadContent reports whether f is a regular file with content
// after the current offset.
func fileHasUnreadContent(f *os.File) bool {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}

	return hasUnreadContent(f)
}

// hasUnreadContent reports whether f is a regular file with content after
// the current offset, or a pipe with buffered content (pipeBuffered).
func hasUnreadContent(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false // stdin closed or unusable: nothing to read anyway.
	}

	switch mode := info.Mode(); {
	case mode&os.ModeNamedPipe != 0:
		return pipeBuffered(f) > 0
	case mode.IsRegular():
		offset, err := f.Seek(0, io.SeekCurrent)

		return err == nil && info.Size() > offset
	default:
		return false
	}
}
