package main

import (
	"fmt"
	"strings"

	"github.com/guettli/kubenorm/normalize"
	"github.com/spf13/cobra"
)

const normLong = `Normalize YAML manifests from files, directories (recursive) and stdin ("-").
Several inputs are read together, stdin included. Stdin is read if "-" is
given, or if there is no other input and stdin is a file with content
("kubenorm norm -o out < x.yaml"). A pipe is never read without "-": an
empty file, /dev/null, a pipe and a terminal are no input, and norm without
an input fails. With other inputs but without "-", norm fails if stdin has
content instead of silently ignoring it. This is best effort: it
catches only content that is already there when the inputs are read, an
empty pipe is fine. Redirect stdin from /dev/null to run norm without "-"
where stdin has unrelated content, for example in a "while read" loop.

Without --out-dir the result is written to stdout as one multi-document YAML
stream, sorted by the path NAMESPACE/[GROUP_]KIND/NAME.yaml. With --out-dir
every resource is written to its own file at that path. The directory must
not exist, unless --clean-out-dir or --allow-existing-out-dir is given.
--clean-out-dir writes the tree to a temporary directory next to it and
renames it into place, so a failure leaves the old tree as it was.

With --allow-existing-out-dir a file that is already there must have
identical content (the version header of kubenorm does not count), otherwise
nothing is written. Files of resources that are
no longer in the input are kept; use --clean-out-dir to start from an empty
directory.

norm fails, and writes nothing, if no resource is left after the filters:
an empty result is usually a failed render or a wrong filter, and an empty
tree, with --clean-out-dir and Flux prune, deletes everything that the
directory deployed. --allow-empty writes it anyway. --check, diff and
explain report an empty result like any other.

Every file starts with a comment with the version of kubenorm, so a new
version of kubenorm changes every file of a tree. --version-header=once
writes the version into ` + versionFile + ` only, a file with nothing but
comments that readers of manifests (kubenorm, kustomize, Flux) ignore;
=none writes no version. On stdout, per-file and once both write it once
at the top. --comment adds a line to every file in any case.

--kustomization also writes ` + kustomizationFile + ` into --out-dir, with
every resource file of the directory (sorted) as resources. With
--allow-existing-out-dir it lists the files that were there before too,
and replaces only a ` + kustomizationFile + ` written by kubenorm.

With --check nothing is written: kubenorm shows what normalization would
change and exits 1 if anything would change. Comments, key order and the file
layout are ignored by --check.

Helm hooks (resources with the annotation helm.sh/hook: pre-install, test,
...) are applied by Flux and kubectl like normal resources, once and
together with the others. --helm-hooks=warn (the default) keeps them and
writes one warning per hook to stderr, fail makes them an error (nothing is
written), drop drops them like a filter, keep keeps them silently (right
for Argo CD, which runs them as hooks).
--reject-kinds Secret fails, and writes nothing, if a Secret is left after
the filters; the error names each resource and its source. Both apply after
the filters, also with --check. diff and explain only report them.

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
error, unless it is read in another way (an argument, --envsubst-dir,
--template-values or --patches). {{ values.KEY }} is KEY of the YAML mappings of --template-values (a
top-level key of a later file replaces an earlier one), {{ env("NAME") }}
the environment variable NAME. env() fails if NAME is not set, but an
unknown variable or key renders as "", as in Django. Autoescaping is off.
Includes resolve names relative to the including file and must stay below
the template directory; name them for example _labels.j2 (not *.yaml, and
*.yaml.j2 would be rendered on its own too). A template given as an
argument or found in an input directory is an error: use --template-dir.

--normalized-dir reads a directory like --static-dir, but every resource
in it must already be normalized: as norm would write it with the same
flags, config and CRDs (comments, key order and the file layout are
ignored, like by --check). Otherwise norm writes the diff to stderr, fails
with exit code 2 (not 1 like --check: norm refuses to write, as for
--reject-kinds) and writes nothing. Use it for hand-written manifests that are copied into
the output, instead of a separate "norm --check" call.

--static-dir, --envsubst-dir, --template-dir and --normalized-dir take
directories only, and can be repeated.

--input-namespace PATH=NS sets the namespace NS on the namespaced resources
without namespace of one input, like --add-namespace-if-missing does for all
inputs. PATH is an input as given: an argument, a directory of
--static-dir, --envsubst-dir or --template-dir, or "-" (a trailing slash
does not matter); another PATH is an error, and so is a --normalized-dir,
whose manifests must have their namespace already. It wins over
--add-namespace-if-missing, which applies to the other inputs, and excludes
--overwrite-namespace. A file read via two inputs (a file and its directory,
or a symlink) must get the same namespace from both. Repeatable.

--patches applies the patches of a file or directory (recursive, sorted by
path) to the input, after the namespace flags and before normalization. A
patch names its target with apiVersion, kind, metadata.name and
metadata.namespace (required unless the kind is cluster-scoped; a glob, "*"
patches the resource in every namespace). Built-in kinds get a strategic
merge patch (like kubectl patch), other kinds a JSON merge patch (lists are
replaced); "$patch: delete" alone drops the resource. A patch with a
"$jsonPatch" list instead applies JSON patch operations (RFC 6902: add,
remove, replace, move, copy, test) to any kind; a failing test is an error.
${NAME} is replaced in patches like in --envsubst-dir. A patch that matches
no resource is an error.

Examples:
  helm template my-chart | kubenorm norm - -o zz_rendered/
  helm template my-chart | kubenorm norm - -o zz_rendered/ --clean-out-dir --version-header=once --kustomization
  helm template my-chart | kubenorm norm - --static-dir static-input/ -o zz_rendered/
  kubenorm norm --static-dir ./k8s/static-input --check
  kubenorm norm liqo.yaml --add-namespace-if-missing liqo -o out/
  helm template my-chart | kubenorm norm - --input-namespace -=my-ns --normalized-dir plain/ -o zz_rendered/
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
		out         outputFlags
		verbose     bool
		dirs        inputDirs
	)

	cmd := &cobra.Command{
		Use:   "norm [<file|dir|->...] [--static-dir|--envsubst-dir|--template-dir|--normalized-dir DIR]...",
		Short: "Normalize YAML manifests",
		Long:  normLong,
		Args:  dirs.minimumArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			mode := outDirMode{clean: cleanOutDir, allowExisting: allowExists, kustomization: out.kustomization}

			err := validateOutDirFlags(check, outDir, mode)
			if err != nil {
				return err
			}

			err = out.validate(outDir)
			if err != nil {
				return err
			}

			in, err := dirs.resolve(args)
			if err != nil {
				return err
			}

			err = checkNamespaceFlags(&flags, in)
			if err != nil {
				return err
			}

			if check {
				return runCheckOnly(cmd, &flags, in)
			}

			return runNorm(cmd, &flags, in, outDir, mode, &out, verbose)
		},
	}

	flags.register(cmd)
	cmd.Flags().StringVarP(&outDir, "out-dir", "o", "", "Write one file per resource into this directory (must not exist, see --clean-out-dir and --allow-existing-out-dir)")
	cmd.Flags().BoolVar(&cleanOutDir, "clean-out-dir", false, "Replace --out-dir (only a directory that contains nothing but *.yaml files)")
	cmd.Flags().BoolVarP(&cleanOutDir, "remove-out-dir", "r", false, "")
	_ = cmd.Flags().MarkDeprecated("remove-out-dir", "it will be removed, use --clean-out-dir (also instead of -r)")
	cmd.Flags().BoolVar(&allowExists, "allow-existing-out-dir", false, "Write into an existing --out-dir; existing files must have identical content (apart from the version header), stale files are kept")
	cmd.Flags().BoolVar(&check, "check", false, "Do not write; exit 1 and show a diff if the input is not normalized")
	out.register(cmd)
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "Print every written file to stderr")
	dirs.register(cmd)
	dirs.registerDeprecated(cmd)

	return cmd
}

func runNorm(cmd *cobra.Command, flags *normFlags, in inputs, outDir string, mode outDirMode, out *outputFlags, verbose bool) error {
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

	resources, origins, err := readInputsOrigins(cmd, in)
	if err != nil {
		return err
	}

	noteSOPS(cmd, resources)

	opts = withInputNamespaces(opts, origins)
	input := resources
	check := newNormalizedCheck(normalizedOnly(input, origins), opts.RedactSecrets)

	resources, err = opts.Process(input)
	if err != nil {
		return err
	}

	warnUnmatchedNamespaces(cmd.ErrOrStderr(), opts, input)

	err = checkNormalizedDirs(cmd, flags, check, resources)
	if err != nil {
		return err
	}

	err = out.checkNotEmpty(len(input), len(resources), outDir != "")
	if err != nil {
		return err
	}

	if outDir == "" {
		rendered, err := normalize.Render(resources)
		if err != nil {
			return err
		}

		var head strings.Builder
		for _, line := range out.fileHeader(false) {
			fmt.Fprintf(&head, "# %s\n", line)
		}

		err = writeStdout(cmd, head.String())
		if err != nil {
			return err
		}

		return rendered.WriteStream(cmd.OutOrStdout())
	}

	return writeOutDir(cmd, resources, outDir, mode, out, verbose)
}

// checkNormalizedDirs fails if a resource of --normalized-dir is not
// normalized, with the diff on stderr: stdout may be the output.
func checkNormalizedDirs(cmd *cobra.Command, flags *normFlags, check normalizedCheck, kept []normalize.Resource) error {
	if len(check.originals) == 0 {
		return nil
	}

	notNormalized, err := check.compare(cmd.ErrOrStderr(), cmd.ErrOrStderr(), flags, kept)
	if err != nil {
		return err
	}

	if len(notNormalized) == 0 {
		return nil
	}

	return fmt.Errorf("--normalized-dir: not normalized (see the diff above), nothing was written: %s", strings.Join(notNormalized, " "))
}
