package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/guettli/kubenorm/normalize"
	"github.com/spf13/cobra"
)

// inputDirs are the input flags of norm: the directories, and the files
// of --template-values and --patches.
type inputDirs struct {
	static, envsubst, template []string
	templateValues, patches    []string

	// Deprecated flags, which also take files.
	oldEnvsubst, oldTemplate []string
}

func (d *inputDirs) register(cmd *cobra.Command) {
	cmd.Flags().StringArrayVar(&d.static, "static-dir", nil, "Read the manifests of this directory as they are, like a directory argument (repeatable)")
	cmd.Flags().StringArrayVar(&d.envsubst, "envsubst-dir", nil, "Read the manifests of this directory, but replace ${NAME} with the environment variable NAME first; fails if a variable is not set (repeatable)")
	cmd.Flags().StringArrayVar(&d.template, "template-dir", nil, "Render the templates (*.yaml.j2, *.yml.j2) of this directory with pongo2 (Django/Jinja syntax) and read the result, with {{ values.KEY }} of --template-values and {{ env(\"NAME\") }} (repeatable)")
	cmd.Flags().StringArrayVar(&d.oldEnvsubst, "envsubst", nil, "")
	cmd.Flags().StringArrayVar(&d.oldTemplate, "template", nil, "")
	_ = cmd.Flags().MarkHidden("envsubst")
	_ = cmd.Flags().MarkHidden("template")
	cmd.Flags().StringArrayVar(&d.templateValues, "template-values", nil, "YAML file with a mapping, available as \"values\" in the templates of --template-dir; a top-level key of a later file replaces an earlier one (repeatable)")
	registerPatchesFlag(cmd, &d.patches)
}

func (d *inputDirs) any() bool {
	return len(d.static)+len(d.envsubst)+len(d.template)+len(d.oldEnvsubst)+len(d.oldTemplate) > 0
}

// inputs checks that the directory flags name directories and returns the
// inputs: the arguments and --static-dir, --envsubst-dir and --template-dir
// (with their deprecated forms, which also take files).
func (d *inputDirs) inputs(cmd *cobra.Command, args []string) (normInputs, error) {
	for _, f := range []struct {
		name  string
		paths []string
	}{{"--static-dir", d.static}, {"--envsubst-dir", d.envsubst}, {"--template-dir", d.template}} {
		for _, p := range f.paths {
			info, err := os.Stat(p)
			if err != nil {
				return normInputs{}, fmt.Errorf("%s %s: %w", f.name, p, err)
			}

			if !info.IsDir() {
				return normInputs{}, fmt.Errorf("%s %s: not a directory", f.name, p)
			}
		}
	}

	for _, old := range []struct {
		name, replacement string
		paths             []string
	}{{"--envsubst", "--envsubst-dir", d.oldEnvsubst}, {"--template", "--template-dir", d.oldTemplate}} {
		if len(old.paths) > 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s is deprecated and will be removed, use %s (directories only: move a single file into a directory)\n", old.name, old.replacement)
		}
	}

	in := normInputs{
		args:           slices.Concat(args, d.static),
		envsubst:       slices.Concat(d.envsubst, d.oldEnvsubst),
		templates:      slices.Concat(d.template, d.oldTemplate),
		templateValues: d.templateValues,
		patches:        d.patches,
	}

	return in, nil
}

// normInputs are the paths norm reads.
type normInputs struct {
	args           []string // inputs: files, directories, "-"
	envsubst       []string
	templates      []string
	templateValues []string
	patches        []string
}

func registerPatchesFlag(cmd *cobra.Command, patches *[]string) {
	cmd.Flags().StringArrayVar(patches, "patches", nil, "Apply the patches of this file or directory (sorted by path) before normalizing, with ${NAME} replaced like --envsubst-dir; a patch that matches nothing is an error (repeatable)")
}

// withPatches returns opts with the patches of in.patches.
func withPatches(opts *normalize.Options, in normInputs) (*normalize.Options, error) {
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

// readInputs reads all resources from the inputs (files, directories or
// "-" for stdin) and notes skipped SOPS-encrypted documents on stderr.
func readInputs(cmd *cobra.Command, inputs ...string) ([]normalize.Resource, error) {
	resources, err := normalize.ReadPaths(inputs, cmd.InOrStdin())
	if err != nil {
		return nil, err
	}

	noteSOPS(cmd, resources)

	return resources, nil
}

// noteSOPS notes skipped SOPS-encrypted documents on stderr.
func noteSOPS(cmd *cobra.Command, resources []normalize.Resource) {
	for _, r := range resources {
		if r.SOPSEncrypted {
			fmt.Fprintf(cmd.ErrOrStderr(), "Skipped SOPS-encrypted %s (normalizing would break its MAC)\n", r.RelPath())
		}
	}
}

// readNormInputs reads the inputs, the --envsubst-dir paths (see
// normalize.ReadPathsEnvsubst) and the --template-dir paths (see
// normalize.ReadTemplates). The templates are rendered before stdin is
// read, so an error comes at once and not after a slow "helm template" in
// front of kubenorm; their resources come last. Unread content on stdin is
// an error, see checkUnreadStdin.
func readNormInputs(cmd *cobra.Command, in normInputs) ([]normalize.Resource, error) {
	if len(in.templateValues) > 0 && len(in.templates) == 0 {
		return nil, errors.New("--template-values needs --template-dir")
	}

	var templated []normalize.Resource

	if len(in.templates) > 0 {
		other := slices.DeleteFunc(slices.Concat(in.args, in.envsubst), func(p string) bool { return p == normalize.StdinPath })

		values, err := normalize.ReadTemplateValues(in.templateValues, other)
		if err != nil {
			return nil, err
		}

		templated, err = normalize.ReadTemplates(in.templates, slices.Concat(other, in.templateValues, in.patches), normalize.TemplateContext{Values: values, LookupEnv: os.LookupEnv})
		if err != nil {
			return nil, err
		}
	}

	resources, err := readArgsEnvsubst(cmd, in)
	if err != nil {
		return nil, err
	}

	resources = append(resources, templated...)

	err = checkUnreadStdin(cmd.InOrStdin(), in)
	if err != nil {
		return nil, err
	}

	noteSOPS(cmd, resources)

	return resources, nil
}

// readArgsEnvsubst reads the inputs and the --envsubst-dir paths.
func readArgsEnvsubst(cmd *cobra.Command, in normInputs) ([]normalize.Resource, error) {
	if len(in.envsubst) == 0 {
		return normalize.ReadPaths(in.args, cmd.InOrStdin())
	}

	return normalize.ReadPathsEnvsubst(in.args, in.envsubst, os.LookupEnv, cmd.InOrStdin())
}

// checkUnreadStdin fails if stdin has unread content, but "-" is not one of
// the inputs. Then kubenorm would ignore stdin: the output would silently
// miss the piped resources ("cat out.yaml | kubenorm norm --static-dir x/"),
// or the writer of the pipe would die of SIGPIPE. It runs after the inputs
// are read, before anything is written, so a writer had time to fill the
// pipe.
//
// An empty pipe is fine: CI runners like GitHub Actions hand over an empty
// pipe as stdin. Sockets and terminals are not checked.
func checkUnreadStdin(stdin io.Reader, in normInputs) error {
	for _, paths := range [][]string{in.args, in.envsubst, in.templates} {
		if slices.Contains(paths, normalize.StdinPath) {
			return nil
		}
	}

	f, ok := stdin.(*os.File)
	if !ok {
		return nil
	}

	if !hasUnreadContent(f) {
		return nil
	}

	return errors.New(`stdin has content, but "-" is not given, so stdin would be ignored: ` +
		`pass "-" to read stdin (for example "helm template ... | kubenorm norm - --static-dir DIR"), ` +
		`or redirect stdin from /dev/null`)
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
