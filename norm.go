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

const normLong = `Normalize YAML manifests from files, directories (recursive) and stdin ("-").
Several inputs are read together, stdin included. Stdin is read only if
"-" is given. Without "-", norm fails if stdin has content (a pipe or a file)
instead of silently ignoring it. This is best effort: it catches only content
that is already there when the inputs are read, an empty pipe is fine. Redirect
stdin from /dev/null to run norm without "-" where stdin has unrelated
content, for example in a "while read" loop.

Without --out-dir the result is written to stdout as one multi-document YAML
stream, sorted by NAMESPACE/KIND/NAME. With --out-dir every resource is
written to its own file NAMESPACE/[GROUP_]KIND/NAME.yaml. The directory must
not exist, unless --clean-out-dir or --allow-existing-out-dir is given.

With --allow-existing-out-dir a file that is already there must have
identical content, otherwise nothing is written. Files of resources that are
no longer in the input are kept; use --clean-out-dir to start from an empty
directory.

With --check nothing is written: kubenorm shows what normalization would
change and exits 1 if anything would change. Comments, key order and the file
layout are ignored by --check.

--static-dir reads the manifests of a directory (recursive, *.yaml and
*.yml) as they are, like a directory given as an argument.

--envsubst-dir reads a directory like --static-dir, but replaces ${NAME}
with the value of the environment variable NAME first. NAME is 1 to 64
characters a-z, A-Z, 0-9 and _. $NAME without braces stays as it is; there
are no defaults like ${NAME:-x} and no escape. kubenorm fails, and writes
nothing, if a variable is not set (set to "" is fine) or if ${ is not
followed by a valid name and }. Values are inserted as they are, not quoted.
A file must not be read both as an argument and via --envsubst-dir.

--template-dir renders the templates (*.yaml.j2, *.yml.j2) of a directory
(recursive) with pongo2 (Django syntax, close to Jinja: {{ ... }},
{% if %}, {% for %}, {% include %}, {% extends %}) and reads the result
like the arguments. A *.yaml or *.yml file in a template directory is an
error. {{ values.KEY }} is KEY of the YAML mappings of --template-values (a
top-level key of a later file replaces an earlier one), {{ env("NAME") }}
the environment variable NAME. env() fails if NAME is not set, but an
unknown variable or key renders as "", as in Django. Autoescaping is off.
Includes resolve names relative to the including file and must stay below
the template directory; name them for example _labels.j2 (not *.yaml, and
*.yaml.j2 would be rendered on its own too). A template given as an
argument or found in an input directory is an error: use --template-dir.

--static-dir, --envsubst-dir and --template-dir take directories only, and
can be repeated.

--patches applies the patches of a file or directory (recursive, sorted by
path) to the input, after the namespace flags and before normalization. A
patch names its target with apiVersion, kind, metadata.name and
metadata.namespace (required unless the kind is cluster-scoped; a glob, "*"
patches the resource in every namespace). Built-in kinds get a strategic
merge patch (like kubectl patch), other kinds a JSON merge patch (lists are
replaced); "$patch: delete" alone drops the resource. ${NAME} is replaced in
patches like in --envsubst-dir. A patch that matches no resource is an error.

Examples:
  helm template my-chart | kubenorm norm - -o zz_rendered/
  helm template my-chart | kubenorm norm - --static-dir static-input/ -o zz_rendered/
  kubenorm norm --static-dir ./k8s/static-input --check
  kubenorm norm liqo.yaml --add-namespace-if-missing liqo -o out/
  CLUSTER=prod kubenorm norm --static-dir static-input/ --envsubst-dir envsubst-input/ -o zz_rendered/prod
  kubenorm norm --static-dir static-input/ --template-dir template-input/ --template-values prod.yaml -o zz_rendered/prod
  helm template my-chart | kubenorm norm - --patches patches/ -o zz_rendered/`

func buildNormCmd() *cobra.Command {
	var (
		flags       normFlags
		outDir      string
		cleanOutDir bool
		allowExists bool
		check       bool
		comment     string
		verbose     bool
		dirs        inputDirs
	)

	cmd := &cobra.Command{
		Use:   "norm [<file|dir|->...] [--static-dir|--envsubst-dir|--template-dir DIR]...",
		Short: "Normalize YAML manifests",
		Long:  normLong,
		Args: func(cmd *cobra.Command, args []string) error {
			if dirs.any() {
				return nil
			}

			return cobra.MinimumNArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			mode := outDirMode{clean: cleanOutDir, allowExisting: allowExists}

			err := validateOutDirFlags(check, outDir, mode)
			if err != nil {
				return err
			}

			in, err := dirs.inputs(cmd, args)
			if err != nil {
				return err
			}

			if check {
				return runCheckOnly(cmd, &flags, in)
			}

			if cmd.Flags().Changed("remove-out-dir") {
				fmt.Fprintln(cmd.ErrOrStderr(), "Warning: --remove-out-dir (-r) is deprecated and will be removed, use --clean-out-dir")
			}

			return runNorm(cmd, &flags, in, outDir, mode, comment, verbose)
		},
	}

	flags.register(cmd)
	cmd.Flags().StringVarP(&outDir, "out-dir", "o", "", "Write one file per resource into this directory (must not exist, see --clean-out-dir and --allow-existing-out-dir)")
	cmd.Flags().BoolVar(&cleanOutDir, "clean-out-dir", false, "Remove --out-dir before writing (only if it contains nothing but *.yaml files)")
	cmd.Flags().BoolVarP(&cleanOutDir, "remove-out-dir", "r", false, "")
	_ = cmd.Flags().MarkHidden("remove-out-dir")
	cmd.Flags().BoolVar(&allowExists, "allow-existing-out-dir", false, "Write into an existing --out-dir; existing files must have identical content, stale files are kept")
	cmd.Flags().BoolVar(&check, "check", false, "Do not write; exit 1 and show a diff if the input is not normalized")
	cmd.Flags().StringVar(&comment, "comment", "", "Additional comment line at the top of each output file")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "Print every written file to stderr")
	dirs.register(cmd)

	return cmd
}

func runNorm(cmd *cobra.Command, flags *normFlags, in normInputs, outDir string, mode outDirMode, comment string, verbose bool) error {
	opts, err := flags.options(cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	// Patches first: a syntax error or an unset variable shows at once, not
	// after a slow "helm template" on stdin.
	opts, err = withPatches(opts, in)
	if err != nil {
		return err
	}

	resources, err := readNormInputs(cmd, in)
	if err != nil {
		return err
	}

	input := resources

	resources, err = opts.Process(input)
	if err != nil {
		return err
	}

	warnUnmatchedNamespaces(cmd.ErrOrStderr(), opts, input)

	if outDir == "" {
		rendered, err := normalize.Render(resources)
		if err != nil {
			return err
		}

		out := cmd.OutOrStdout()
		for _, line := range header(comment) {
			fmt.Fprintf(out, "# %s\n", line)
		}

		return rendered.WriteStream(out)
	}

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
