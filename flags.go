package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/guettli/kubenorm/normalize"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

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
	rejectKinds           []string
	helmHooks             string
	// compareOnly is set by diff and explain, which write no manifests:
	// they never fail for rejected resources, and keep Helm hooks
	// silently unless --helm-hooks or the config says otherwise.
	compareOnly bool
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
	rejectKindsUsage, helmHooksDefault, helmHooksUsage := f.rejectUsages()
	fl.StringArrayVar(&f.rejectKinds, "reject-kinds", nil, rejectKindsUsage)
	fl.StringVar(&f.helmHooks, "helm-hooks", string(helmHooksDefault), helmHooksUsage)
	fl.BoolVar(&f.noConfigDiscovery, "no-config-discovery", false, "Do not load "+discoveredConfigName+" from the current directory or its parents")
}

// rejectUsages returns the help of --reject-kinds, and the default and the
// help of --helm-hooks, which differ for norm and the compareOnly commands.
func (f *normFlags) rejectUsages() (string, normalize.HelmHooks, string) {
	if f.compareOnly {
		return "Warn about each resource of a kind matching these globs (comma-separated, repeatable) that is left after the filters, where norm fails (adds to rejectKinds of the config)",
			normalize.HelmHooksKeep,
			"What to do with Helm hooks (annotation " + normalize.HelmHookAnnotation + "): keep, warn (one warning per hook), drop, or fail, which only warns here (overrides helmHooks of the config)"
	}

	return "Fail, and write nothing, if a resource of a kind matching these globs (comma-separated, repeatable, e.g. 'Secret') is left after the filters (adds to rejectKinds of the config)",
		normalize.HelmHooksWarn,
		"What to do with Helm hooks (annotation " + normalize.HelmHookAnnotation + "), which Flux and kubectl apply like normal resources: warn (one warning per hook), fail (and write nothing), drop or keep (overrides helmHooks of the config)"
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

	opts.RejectedAsWarnings = f.compareOnly

	// diff processes both sides with these options: print each warning once.
	warned := map[string]bool{}
	opts.Warn = func(msg string) {
		if !warned[msg] {
			warned[msg] = true
			fmt.Fprintln(stderr, "Warning: "+msg)
		}
	}

	if len(f.crdPaths) > 0 {
		crds, err := readCRDs(f.crdPaths)
		if err != nil {
			return nil, err
		}

		warnSkippedDirs(stderr, f.crdPaths)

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

	var rejectKinds []string

	for _, csv := range f.rejectKinds {
		patterns, err := normalize.ParseKindsCSV(csv)
		if err != nil {
			return nil, fmt.Errorf("--reject-kinds: %w", err)
		}

		rejectKinds = append(rejectKinds, patterns...)
	}

	helmHooks, err := f.helmHooksMode(cfg)
	if err != nil {
		return nil, err
	}

	return &normalize.Options{
		Config:       cfg,
		Namespaces:   namespaces,
		Kinds:        kinds,
		ExcludeKinds: excludeKinds,
		NameRegex:    nameRegex,
		SkipOwned:    f.skipOwned,
		RejectKinds:  rejectKinds,
		HelmHooks:    helmHooks,
	}, nil
}

// helmHooksMode returns the mode of --helm-hooks if given, else "" if the
// config sets helmHooks (Options then uses it), else the default of the
// command: warn for norm, keep for diff and explain.
func (f *normFlags) helmHooksMode(cfg *normalize.Config) (normalize.HelmHooks, error) {
	changed := f.flagSet != nil && f.flagSet.Changed("helm-hooks")
	if !changed && cfg.HelmHooks() != "" {
		return "", nil
	}

	mode, err := normalize.ParseHelmHooks(f.helmHooks)
	if err != nil {
		return "", fmt.Errorf("--helm-hooks: %w", err)
	}

	return mode, nil
}

// warnUnmatchedNamespaces warns about --namespaces entries that match no
// resource of the input, for example a misspelled namespace, which would
// otherwise look like an empty result.
func warnUnmatchedNamespaces(w io.Writer, opts *normalize.Options, input ...[]normalize.Resource) {
	for _, pattern := range opts.UnmatchedNamespaces(input...) {
		fmt.Fprintf(w, "Warning: --namespaces: %q matches no resource of the input\n", pattern)
	}
}
