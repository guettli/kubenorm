// Command kubenorm normalizes Kubernetes YAML manifests on disk, so that two
// representations of the same desired state become byte-identical. It never
// connects to a cluster.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"

	"github.com/guettli/kubenorm/normalize"
	"github.com/spf13/cobra"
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

		if errors.Is(err, normalize.ErrHelmHook) {
			fmt.Fprintln(stderr, `Render without hooks ("helm template --no-hooks"; tests: --skip-tests) or use --helm-hooks=drop, but check what the hooks do first: some charts create objects they need in hooks, for example webhook certificates. --helm-hooks=keep keeps them (Argo CD runs them as hooks).`)
		}

		if errors.Is(err, normalize.ErrRejectedKind) {
			fmt.Fprintln(stderr, "Remove these resources from the input, or drop them with --exclude-kinds or a skipResources rule.")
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

  NAMESPACE/[GROUP_]KIND/NAME.yaml   (without metadata.namespace: _cluster/...)

This makes rendered manifests (Rendered Manifests Pattern), helm output and
cluster dumps comparable. kubenorm never connects to a cluster; use dumpall
(https://github.com/guettli/dumpall) to dump live resources.

Every command that reads manifests reads stdin only if "-" is given, and
fails if stdin has content (a pipe or a file) but "-" is not given, instead
of silently ignoring it. Redirect stdin from /dev/null where stdin has
unrelated content, for example in a "while read" loop.

Exit codes: 0 ok, 1 differences found (diff, norm --check, duplicates), 2 error.`,
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)

	root.AddCommand(buildNormCmd(), buildDiffCmd(), buildExplainCmd(), buildAPIVersionsCmd(), buildDuplicatesCmd(), buildShowCommonConfigCmd(), buildVersionCmd())
	addDocLinks(root)
	warnToStderr(root, stderr)

	return root
}

// warnToStderr sends the warnings of the flag parser (a deprecated flag) to
// stderr, each once, even if the flag is given several times. Cobra would
// print them to the output of the command, stdout, where they would end
// up in the YAML of norm.
func warnToStderr(cmd *cobra.Command, stderr io.Writer) {
	w := &onceWriter{w: stderr, seen: map[string]bool{}}

	var walk func(c *cobra.Command)

	walk = func(c *cobra.Command) {
		c.Flags().SetOutput(w)

		for _, sub := range c.Commands() {
			walk(sub)
		}
	}

	walk(cmd)
}

// onceWriter writes each distinct message (one Write call) once.
type onceWriter struct {
	w    io.Writer
	seen map[string]bool
}

func (o *onceWriter) Write(p []byte) (int, error) {
	if o.seen[string(p)] {
		return len(p), nil
	}

	o.seen[string(p)] = true

	return o.w.Write(p) //nolint:wrapcheck // a writer passes the error on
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

// versionHeaderPrefix starts the first header line of a written file.
const versionHeaderPrefix = "https://github.com/guettli/kubenorm version: "

func header(comment string) []string {
	lines := []string{versionHeaderPrefix + getBuildVersion()}
	if comment != "" {
		lines = append(lines, comment)
	}

	return lines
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
			return writeStdout(cmd, getBuildVersion()+"\n")
		},
	}
}

// writeStdout writes text to stdout. A failed write (a full disk, a closed
// pipe) is an error, so the exit code tells.
func writeStdout(cmd *cobra.Command, text string) error {
	_, err := io.WriteString(cmd.OutOrStdout(), text)
	if err != nil {
		return fmt.Errorf("writing output: %w", err)
	}

	return nil
}

func getBuildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}

	return info.Main.Version
}
