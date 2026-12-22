// Command kubenorm normalizes Kubernetes YAML manifests on disk, so that two
// representations of the same desired state become byte-identical. It never
// connects to a cluster.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/guettli/kubenorm/normalize"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const (
	toolName = "kubenorm"

	exitDifferences = 1
	exitError       = 2
)

// errDifferences signals exit code 1 without printing an error message.
var errDifferences = errors.New("differences found")

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	root := buildRootCmd(stdin, stdout, stderr)
	root.SetArgs(args)

	err := root.Execute()

	switch {
	case err == nil:
		return 0
	case errors.Is(err, errDifferences):
		return exitDifferences
	default:
		fmt.Fprintf(stderr, "Error: %v\n", err)

		if errors.Is(err, normalize.ErrUnmatchedPodSelector) {
			fmt.Fprintln(stderr, "A typo in the selector or in the labels of the pod? If the selector selects pods of another input or of an operator, use --allow-unmatched-pod-selectors.")
		}

		if errors.Is(err, normalize.ErrUnknownField) {
			fmt.Fprintln(stderr, "A typo? Fix the field. If you cannot change the input (a chart), remove the field with a removeFields rule. If the cluster and kubenorm (or the CRD) differ in version, so that the cluster knows the field, use --allow-unknown-fields: it keeps the field.")
		}

		return exitError
	}
}

func buildRootCmd(stdin io.Reader, stdout, stderr io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:   toolName,
		Short: "Normalize Kubernetes YAML manifests for clean diffs",
		Long: `kubenorm normalizes Kubernetes YAML manifests on disk.

It removes server-managed and defaulted fields (status, managedFields,
creationTimestamp, default values, tool labels, ...), drops noise resources
and writes every resource to a stable path:

  NAMESPACE/[GROUP_]KIND/NAME.yaml   (cluster-scoped: _cluster/...)

This makes rendered manifests (Rendered Manifests Pattern), helm output and
cluster dumps comparable. kubenorm never connects to a cluster; use dumpall
(https://github.com/guettli/dumpall) to dump live resources.

Exit codes: 0 ok, 1 differences found (diff, norm --check, duplicates), 2 error.`,
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)

	root.AddCommand(buildNormCmd(), buildDiffCmd(), buildExplainCmd(), buildAPIVersionsCmd(), buildDuplicatesCmd(), buildShowCommonConfigCmd(), buildVersionCmd(), buildGendocsCmd())
	addDocLinks(root)

	return root
}

// docsURL is the documentation, built from docs/ with GitHub Pages.
const docsURL = "https://guettli.github.io/kubenorm/"

// docPages maps a command to its page below docsURL.
var docPages = map[string]string{
	toolName:             "",
	"norm":               "norm.html",
	"diff":               "diff.html",
	"explain":            "diff.html#kubenorm-explain",
	"api-versions":       "rmp.html#split-the-render-by-component",
	"duplicates":         "rmp.html#split-the-render-by-component",
	"show-common-config": "config.html",
}

// addDocLinks appends a link to the documentation to the help of cmd and
// its subcommands.
func addDocLinks(cmd *cobra.Command) {
	page, ok := docPages[cmd.Name()]
	if ok {
		long := cmd.Long
		if long == "" {
			long = cmd.Short
		}

		cmd.Long = long + "\n\nDocumentation: " + docsURL + page
	}

	for _, c := range cmd.Commands() {
		addDocLinks(c)
	}
}

// normFlags are shared by norm and diff.
type normFlags struct {
	configFiles           []string
	noCommonConfig        bool
	namespacesCSV         string
	kindsCSV              string
	excludeKindsCSV       string
	nameRegex             string
	skipNameGlob          string
	keepFields            []string
	excludeNamespacesCSV  string
	skipOwned             bool
	keepManagedFields     bool
	redactSecrets         bool
	secretsAsStringData   bool
	addNamespaceIfMissing string
	overwriteNamespace    string
	noConfigDiscovery     bool
	crdPaths              []string
	setLabels             []string
	setAnnotations        []string
	renderedBy            string
	allowUnmatchedPodSels bool
	allowUnknownFields    bool
	// flagSet tells which flags were given.
	flagSet *pflag.FlagSet
}

func (f *normFlags) register(cmd *cobra.Command) {
	fl := cmd.Flags()
	f.flagSet = fl
	fl.StringArrayVarP(&f.configFiles, "config", "c", nil, "YAML config with removeFields/skipResources/excludeNamespaces/quantityFields/clusterScopedResources/setMetadata/ownerHints/keepFields rules (repeatable; merged with the common config)")
	fl.BoolVar(&f.noCommonConfig, "no-common-config", false, "Do not apply the embedded common config (see show-common-config)")
	fl.StringVarP(&f.namespacesCSV, "namespaces", "n", "", "Only keep resources in these namespaces (names or globs, comma-separated; "+normalize.ClusterNamespace+" selects cluster-scoped resources and Namespace objects)")
	fl.StringVar(&f.kindsCSV, "kind", "", "Only keep kinds matching these globs (comma-separated, e.g. 'ConfigMap,Cluster*')")
	fl.StringVar(&f.excludeKindsCSV, "exclude-kinds", "", "Drop kinds matching these globs (comma-separated, e.g. 'CustomResourceDefinition')")
	fl.StringVarP(&f.nameRegex, "name-regex", "x", "", "Only keep resources whose metadata.name matches this regex")
	fl.StringVar(&f.skipNameGlob, "skip-name-glob", "", "Drop resources whose metadata.name matches this anchored glob")
	fl.StringVar(&f.excludeNamespacesCSV, "exclude-namespaces", "", "Drop these namespaces (globs, comma-separated): the Namespace object and everything inside")
	fl.BoolVarP(&f.skipOwned, "skip-owned", "O", false, "Drop resources with an ownerReference (controlling or not) and objects Kubernetes autogenerates")
	fl.StringArrayVar(&f.keepFields, "keep-field", nil, "Never remove this field, not even by the common config (config path syntax, e.g. 'metadata.annotations.example\\.com/build'; repeatable)")
	fl.BoolVar(&f.keepManagedFields, "keep-managed-fields", false, "Keep metadata.managedFields")
	fl.BoolVar(&f.redactSecrets, "redact-secrets", false, "Replace values of Secrets with "+normalize.RedactionMarker+" and drop the annotations holding a copy of them (last-applied-configuration, Fleet, kapp); also credentials outside of Secrets: Rancher tokens, Helm release ConfigMaps, env values with a credential name, private keys, JWTs, provider tokens and passwords in URLs")
	fl.BoolVar(&f.secretsAsStringData, "secrets-as-stringdata", false, "Convert base64 Secret data to stringData")
	fl.StringVar(&f.addNamespaceIfMissing, "add-namespace-if-missing", "", "Set metadata.namespace on namespaced resources without namespace, and fill empty namespace references (cluster-scoped kinds are left alone)")
	fl.StringVar(&f.overwriteNamespace, "overwrite-namespace", "", "Set metadata.namespace on all namespaced resources, replacing existing values, and move references to the replaced namespaces")
	fl.StringArrayVar(&f.crdPaths, "crds", nil, "Also read CustomResourceDefinitions from this file or directory (repeatable; other resources there are ignored): their quantity fields, schema defaults and scope are used like CRDs in the input")
	fl.StringArrayVar(&f.setLabels, "set-label", nil, "Set this label (key=value, repeatable) on every resource, replacing an existing value")
	fl.StringArrayVar(&f.setAnnotations, "set-annotation", nil, "Set this annotation (key=value, repeatable) on every resource, replacing an existing value")
	fl.StringVar(&f.renderedBy, "rendered-by", "", "Set the annotation "+normalize.RenderedByAnnotation+" to this value (e.g. the script that renders the manifests) on every resource")
	fl.BoolVar(&f.allowUnmatchedPodSels, "allow-unmatched-pod-selectors", false, "Warn instead of failing when a selector of a pod affinity, pod anti-affinity or topology spread constraint matches no pod of the input in its namespace (it selects pods of another input or of an operator)")
	fl.BoolVar(&f.allowUnknownFields, "allow-unknown-fields", false, "Warn and keep the field instead of failing when a resource has a field that its type does not have (built-in kinds, custom resources whose CRD is known): for a cluster of another version than kubenorm or the CRD, which knows the field")
	fl.BoolVar(&f.noConfigDiscovery, "no-config-discovery", false, "Do not load "+discoveredConfigName+" from the current directory or its parents")
}

// cliConfig returns a config with only the rules given as flags.
func (f *normFlags) cliConfig() (*normalize.Config, error) {
	cfg := &normalize.Config{}

	return cfg, f.addCLIRules(cfg)
}

// addCLIRules adds the rules of --skip-name-glob, --keep-field and
// --exclude-namespaces to cfg.
func (f *normFlags) addCLIRules(cfg *normalize.Config) error {
	err := cfg.AddSkipNameGlob(f.skipNameGlob)
	if err != nil {
		return err
	}

	for _, field := range f.keepFields {
		err = cfg.AddKeepField(field)
		if err != nil {
			return err
		}
	}

	return cfg.AddExcludeNamespacesCSV(f.excludeNamespacesCSV)
}

func (f *normFlags) options(stderr io.Writer) (*normalize.Options, error) {
	configFiles := f.configFiles

	if !f.noConfigDiscovery {
		discovered, err := discoverConfig()
		if err != nil {
			return nil, err
		}

		if discovered != "" {
			configFiles = append([]string{discovered}, configFiles...)
		}
	}

	cfg, err := normalize.LoadConfig(!f.noCommonConfig, configFiles...)
	if err != nil {
		return nil, err
	}

	err = f.addCLIRules(cfg)
	if err != nil {
		return nil, err
	}

	opts, err := f.scopeOptions(cfg)
	if err != nil {
		return nil, err
	}

	err = f.setChangeOptions(opts)
	if err != nil {
		return nil, err
	}

	// diff processes both sides with these options: print each warning once.
	warned := map[string]bool{}
	opts.Warn = func(msg string) {
		if !warned[msg] {
			warned[msg] = true
			fmt.Fprintln(stderr, "Warning: "+msg)
		}
	}

	if slices.Contains(f.crdPaths, normalize.StdinPath) {
		return nil, errors.New("--crds: stdin is not supported")
	}

	if len(f.crdPaths) > 0 {
		crds, err := normalize.ReadPaths(f.crdPaths, nil)
		if err != nil {
			return nil, fmt.Errorf("--crds: %w", err)
		}

		opts = opts.WithCRDs(crds)
	}

	return opts, nil
}

// setChangeOptions sets the options that change resources, not which ones
// are kept.
func (f *normFlags) setChangeOptions(opts *normalize.Options) error {
	opts.KeepManagedFields = f.keepManagedFields
	opts.StrictPodSelectors = !f.allowUnmatchedPodSels
	opts.StrictUnknownFields = !f.allowUnknownFields
	opts.RedactSecrets = f.redactSecrets
	opts.SecretsAsStringData = f.secretsAsStringData
	opts.AddNamespaceIfMissing = strings.TrimSpace(f.addNamespaceIfMissing)
	opts.OverwriteNamespace = strings.TrimSpace(f.overwriteNamespace)

	var err error

	opts.SetLabels, err = parseKeyValues("--set-label", f.setLabels)
	if err != nil {
		return err
	}

	opts.SetAnnotations, err = parseKeyValues("--set-annotation", f.setAnnotations)
	if err != nil {
		return err
	}

	opts.RenderedBy = strings.TrimSpace(f.renderedBy)
	if opts.RenderedBy == "" && f.flagSet != nil && f.flagSet.Changed("rendered-by") {
		return errors.New("--rendered-by: empty value")
	}

	return nil
}

// parseKeyValues parses "key=value" flag values. The value may contain "=".
func parseKeyValues(flag string, pairs []string) (map[string]string, error) {
	out := make(map[string]string, len(pairs))

	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("%s %q: want key=value", flag, p)
		}

		out[k] = v
	}

	return out, nil
}

// scopeOptions returns options with only the filters set.
func (f *normFlags) scopeOptions(cfg *normalize.Config) (*normalize.Options, error) {
	namespaces, err := normalize.ParseNamespacesCSV(f.namespacesCSV)
	if err != nil {
		return nil, fmt.Errorf("--namespaces: %w", err)
	}

	kinds, err := normalize.ParseKindsCSV(f.kindsCSV)
	if err != nil {
		return nil, fmt.Errorf("--kind: %w", err)
	}

	excludeKinds, err := normalize.ParseKindsCSV(f.excludeKindsCSV)
	if err != nil {
		return nil, fmt.Errorf("--exclude-kinds: %w", err)
	}

	nameRegex, err := normalize.ParseNameRegex(f.nameRegex)
	if err != nil {
		return nil, fmt.Errorf("--name-regex: %w", err)
	}

	return &normalize.Options{
		Config:       cfg,
		Namespaces:   namespaces,
		Kinds:        kinds,
		ExcludeKinds: excludeKinds,
		NameRegex:    nameRegex,
		SkipOwned:    f.skipOwned,
	}, nil
}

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

// runCheckOnly is norm --check, which reads the inputs as they are.
func runCheckOnly(cmd *cobra.Command, flags *normFlags, in normInputs) error {
	if len(in.envsubst) > 0 {
		return errors.New("--check and --envsubst-dir are mutually exclusive")
	}

	if len(in.templates) > 0 || len(in.templateValues) > 0 {
		return errors.New("--check and --template-dir are mutually exclusive")
	}

	if len(in.patches) > 0 {
		return errors.New("--check and --patches are mutually exclusive")
	}

	return runCheck(cmd, flags, in.args)
}

func registerPatchesFlag(cmd *cobra.Command, patches *[]string) {
	cmd.Flags().StringArrayVar(patches, "patches", nil, "Apply the patches of this file or directory (sorted by path) before normalizing, with ${NAME} replaced like --envsubst-dir; a patch that matches nothing is an error (repeatable)")
}

// normInputs are the paths norm reads.
type normInputs struct {
	args           []string // inputs: files, directories, "-"
	envsubst       []string
	templates      []string
	templateValues []string
	patches        []string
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

func header(comment string) []string {
	lines := []string{fmt.Sprintf("https://github.com/guettli/kubenorm version: %s", getBuildVersion())}
	if comment != "" {
		lines = append(lines, comment)
	}

	return lines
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

// checkPairs pairs every resource with its normalized version. Process
// changed the originals in place and returned the kept ones; clones are the
// copies taken before. A resource that normalization drops (for example by a
// skipResources rule) stays as raw side only, so the check fails, unless the
// scope filters of rawOpts exclude it too.
func checkPairs(originals, clones, kept []normalize.Resource, rawOpts *normalize.Options) []checkPair {
	keptObjects := make(map[uintptr]bool, len(kept))
	for _, r := range kept {
		keptObjects[reflect.ValueOf(r.Object).Pointer()] = true
	}

	pairs := make([]checkPair, 0, len(originals))

	for i := range originals {
		r := &originals[i]
		if r.SOPSEncrypted {
			continue
		}

		p := checkPair{raw: clones[i], path: r.RelPath()}

		switch {
		case keptObjects[reflect.ValueOf(r.Object).Pointer()]:
			p.normalized = r
		case !rawOpts.Include(r.Unstructured(), r.Namespaced()):
			continue
		}

		pairs = append(pairs, p)
	}

	return pairs
}

// writeSourceDiffs writes the diffs and returns the labels of the sources
// that differ.
func writeSourceDiffs(w io.Writer, sourceDiffs []sourceDiff) ([]string, error) {
	var (
		differ []string
		out    strings.Builder
	)

	for _, sd := range sourceDiffs {
		if len(sd.Diffs) == 0 {
			continue
		}

		differ = append(differ, diffLabel(sd.Source))

		for _, d := range sd.Diffs {
			out.WriteString(d)
		}
	}

	_, err := io.WriteString(w, out.String())
	if err != nil {
		return nil, fmt.Errorf("writing diff: %w", err)
	}

	return differ, nil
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

// warnUnmatchedNamespaces warns about --namespaces entries that match no
// resource of the input, for example a misspelled namespace, which would
// otherwise look like an empty result.
func warnUnmatchedNamespaces(w io.Writer, opts *normalize.Options, input ...[]normalize.Resource) {
	for _, pattern := range opts.UnmatchedNamespaces(input...) {
		fmt.Fprintf(w, "Warning: --namespaces: %q matches no resource of the input\n", pattern)
	}
}

func runCheck(cmd *cobra.Command, flags *normFlags, inputs []string) error {
	normOpts, err := flags.options(cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	resources, err := readNormInputs(cmd, normInputs{args: inputs})
	if err != nil {
		return err
	}

	// Only the scope filters (CLI flags) limit the raw side, so every change
	// and every resource dropped by the config shows up in the diff.
	cli, err := flags.cliConfig()
	if err != nil {
		return err
	}

	rawOpts, err := flags.scopeOptions(cli)
	if err != nil {
		return err
	}

	// Process modifies the objects in place, so keep a copy of the input.
	clones := normalize.CloneResources(resources)

	var redacted []string
	if normOpts.RedactSecrets {
		redacted = redactInputs(clones)
	}

	kept, err := normOpts.Process(resources)
	if err != nil {
		return err
	}

	warnUnmatchedNamespaces(cmd.ErrOrStderr(), normOpts, resources)

	// Compare file by file: separate trees (one per cluster, say) may
	// legitimately contain the same resource.
	sourceDiffs, err := diffBySource(checkPairs(resources, clones, kept, rawOpts), func(source string) labels {
		return func(rel string) (string, string) {
			return diffLabel(source), "normalized: " + rel
		}
	})
	if err != nil {
		return err
	}

	notNormalized, err := writeSourceDiffs(cmd.OutOrStdout(), sourceDiffs)
	if err != nil {
		return err
	}

	notNormalized = addRedacted(cmd.ErrOrStderr(), notNormalized, redacted)

	if len(notNormalized) == 0 {
		return nil
	}

	fmt.Fprintf(cmd.ErrOrStderr(), "not normalized: %s\n", strings.Join(notNormalized, " "))

	return errDifferences
}

// redactInputs redacts the input side of the diff of norm --check
// --redact-secrets, so the diff never shows what the normalized side hides,
// and returns the labels of the sources with such values.
func redactInputs(clones []normalize.Resource) []string {
	var redacted []string

	for i := range clones {
		if !clones[i].SOPSEncrypted && normalize.Redact(clones[i].Object) {
			redacted = append(redacted, diffLabel(clones[i].Source))
		}
	}

	slices.Sort(redacted)

	return slices.Compact(redacted)
}

// addRedacted reports the sources with values which --redact-secrets hides
// as not normalized, even if nothing else differs.
func addRedacted(w io.Writer, notNormalized, redacted []string) []string {
	if len(redacted) == 0 {
		return notNormalized
	}

	fmt.Fprintf(w, "values which --redact-secrets hides (not shown in the diff): %s\n", strings.Join(redacted, " "))

	for _, label := range redacted {
		if !slices.Contains(notNormalized, label) {
			notNormalized = append(notNormalized, label)
		}
	}

	return notNormalized
}

func diffLabel(input string) string {
	return normalize.SourceLabel(input)
}

const diffLong = `Normalize both sides (file, directory or "-" for stdin) with the same
options and print a unified diff. Resources are paired by identity
(namespace, group, kind, name), not by file name, so differently organized
trees can be compared. Each side must contain a resource only once
(identical copies are fine), so compare one cluster at a time. A resource that exists on one side only is
reported with one "Only in <old|new>: <file>" line (plus "(<path>)" if
the file holds several resources or is stdin), followed by the tools that
seem to manage it: helm, argocd, flux, fleet/wrangler, rancher, kapp,
kubectl apply, the rendered-by annotation, app.kubernetes.io/managed-by,
the owners (ownerReferences) and managedFields managers. The ---/+++ headers of a changed resource
name the files it was read from (<file>/<path> for stdin or a file with
several resources).

A namespace that exists on one side only (neither its Namespace object nor
any resource in it is on the other side) is reported with one line,
"Only in <old|new>: namespace <name> (<n> resources)" plus the tools that
seem to manage them, instead of one line per resource. <n> counts the
Namespace object too. Filters (--kind, --skip-owned, ...) do not change
which namespaces a side has.

--full shows the content of one-sided resources instead and labels every
resource with a/<normalized path> and b/<normalized path>, in the format of
"git apply" and "patch -p1". It includes the header comment of files where
norm -o writes them, so the patch applies to a tree written by norm -o
(run it in the old directory).

--output json writes one JSON object {"version": 1, "resources": [...]}
with one entry per differing resource (path, status, the file and managers
of each side, the unified diff) for scripts, and "skipped" (see below).
It lists every resource, also those of a namespace on one side only.

--output stat writes a summary like "git diff --stat": one line per
differing resource with its status (A added, D deleted, M modified), path
and number of changed lines, and a total. A namespace on one side only
gets one line, like in the text output.

If filters dropped resources (skip rules of the config, --skip-owned,
--namespaces, --kind, ...), a summary on stderr counts them per reason and
kind, separately for the old and the new side. --no-skip-summary hides it
(the "skipped" field of --output json stays).

Exits 1 if there are differences.

Examples:
  kubenorm diff zz_generated-main/tc zz_generated-pr/tc
  helm template ./chart | kubenorm diff deployed-dump/ -`

func buildDiffCmd() *cobra.Command {
	var (
		flags normFlags
		out   diffOutput
	)

	cmd := &cobra.Command{
		Use:   "diff <old> <new>",
		Short: "Normalize both sides and show a unified diff",
		Long:  diffLong,
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDiff(cmd, &flags, args[0], args[1], out)
		},
	}

	flags.register(cmd)
	cmd.Flags().StringVar(&out.format, "output", outputText, "Output format: text (unified diff), stat (summary per resource) or json (for scripts: {\"version\": 1, \"resources\": [...]} with one entry per differing resource)")
	cmd.Flags().BoolVar(&out.noSkipSummary, "no-skip-summary", false, "Do not write the summary of skipped resources to stderr")
	cmd.Flags().BoolVar(&out.full, "full", false, "Show the whole content of resources that exist on one side only, as a diff from or to /dev/null (git apply compatible output)")

	return cmd
}

// readDiffSide reads one side of kubenorm diff.
func readDiffSide(cmd *cobra.Command, opts *normalize.Options, input string) (diffSide, error) {
	resources, err := readInputs(cmd, input)
	if err != nil {
		return diffSide{}, err
	}

	return newDiffSide(resources, opts)
}

// checkDiffOutput validates --output and its combination with --full.
func checkDiffOutput(output string, full bool) error {
	switch output {
	case outputText, outputJSON:
	case outputStat:
		if full {
			return errors.New("--full and --output stat exclude each other")
		}
	default:
		return fmt.Errorf("--output %q: want %s, %s or %s", output, outputText, outputStat, outputJSON)
	}

	return nil
}

// diffOutput holds the output flags of kubenorm diff.
type diffOutput struct {
	format        string // --output
	full          bool
	noSkipSummary bool
}

// runDiff implements "kubenorm diff".
func runDiff(cmd *cobra.Command, flags *normFlags, oldPath, newPath string, out diffOutput) error {
	if oldPath == normalize.StdinPath && newPath == normalize.StdinPath {
		return errors.New("only one side can be read from stdin")
	}

	err := checkDiffOutput(out.format, out.full)
	if err != nil {
		return err
	}

	opts, err := flags.options(cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	oldSide, err := readDiffSide(cmd, opts, oldPath)
	if err != nil {
		return err
	}

	newSide, err := readDiffSide(cmd, opts, newPath)
	if err != nil {
		return err
	}

	warnUnmatchedNamespaces(cmd.ErrOrStderr(), opts, oldSide.input, newSide.input)

	// --full is for git apply: label both sides with the normalized path
	// below the argument, so the names match after -p1. Otherwise name the
	// files the resources come from.
	labels := originLabels(oldSide, newSide)

	var headers *fileHeaders

	if out.full {
		// a/ and b/ like git: -p1 strips them, whatever the arguments are.
		labels = prefixLabels("a", "b")
		// The header comments of norm -o files are part of the patch, so
		// that it applies to them.
		headers = &fileHeaders{old: oldSide.headerFunc(oldPath), new: newSide.headerFunc(newPath)}
	}

	diffs := compareRendered(oldSide.rendered, newSide.rendered, labels, out.full, headers)

	err = writeDiffOutput(cmd, out, diffs, oldSide, newSide)
	if err != nil {
		return err
	}

	if len(diffs) == 0 {
		return nil
	}

	return errDifferences
}

// writeDiffOutput writes the differences in the format of --output to
// stdout and the summary of skipped resources to stderr, so stdout stays a
// patch (--full), a stat or JSON.
func writeDiffOutput(cmd *cobra.Command, out diffOutput, diffs []resourceDiff, oldSide, newSide diffSide) error {
	skips := normalize.NewSkipCounts("old", "new")
	skips.AddSkipped(0, oldSide.skipped)
	skips.AddSkipped(1, newSide.skipped)

	var err error

	switch out.format {
	case outputJSON:
		err = writeDiffJSON(cmd.OutOrStdout(), diffs, oldSide, newSide, skips)
	case outputStat:
		err = writeDiffStat(cmd.OutOrStdout(), computeStats(diffs, oldSide, newSide))
	default:
		err = writeDiffText(cmd.OutOrStdout(), diffs, oldSide, newSide)
	}

	if err != nil || out.noSkipSummary {
		return err
	}

	return skips.WriteSummary(cmd.ErrOrStderr())
}

func buildShowCommonConfigCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show-common-config",
		Short: "Print the embedded common config",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := cmd.OutOrStdout().Write(normalize.CommonConfig())
			if err != nil {
				return fmt.Errorf("writing common config: %w", err)
			}

			return nil
		},
	}
}

func buildVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintln(cmd.OutOrStdout(), getBuildVersion())
			return nil
		},
	}
}

func buildGendocsCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "gendocs",
		Short:  "Generate docs/reference.md and the examples in docs/*.md",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out, err := referenceDoc(cmd.Root())
			if err != nil {
				return err
			}

			err = os.WriteFile("docs/reference.md", out, 0o600)
			if err != nil {
				return fmt.Errorf("writing docs/reference.md: %w", err)
			}

			return generateExamples()
		},
	}
}

// referenceDoc returns the help of every command as a page of the
// documentation. Each help is a text block, so --flags and <placeholders>
// are shown as they are.
func referenceDoc(root *cobra.Command) ([]byte, error) {
	b := &bytes.Buffer{}
	// Front matter for the GitHub Pages theme (docs/_config.yml).
	b.WriteString("---\ntitle: CLI reference\nnav_order: 7\n---\n\n# CLI reference\n\n")
	b.WriteString("The output of `kubenorm COMMAND --help`, generated by `go run . gendocs`.\n")
	// Jekyll reads {{ and {% as Liquid, also inside code blocks, and the
	// help of --template-dir shows template syntax.
	b.WriteString("{% raw %}\n")

	start := b.Len()

	var walk func(c *cobra.Command)

	walk = func(c *cobra.Command) {
		if c.Hidden || c.Name() == "help" {
			return
		}

		help := c.Long
		if help == "" {
			help = c.Short
		}

		fmt.Fprintf(b, "\n## `%s`\n\n```text\n%s\n\n%s```\n", c.CommandPath(), strings.TrimSpace(help), c.UsageString())

		for _, sub := range c.Commands() {
			walk(sub)
		}
	}

	root.InitDefaultHelpCmd()
	root.InitDefaultCompletionCmd()
	walk(root)

	if bytes.Contains(b.Bytes()[start:], []byte("endraw")) {
		return nil, errors.New("the help texts contain endraw, which ends the Liquid raw block")
	}

	b.WriteString("{% endraw %}\n")

	return b.Bytes(), nil
}

func getBuildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}

	return info.Main.Version
}
