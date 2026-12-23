package main

import (
	"errors"
	"fmt"

	"github.com/guettli/kubenorm/normalize"
	"github.com/spf13/cobra"
)

const diffLong = `Normalize both sides (file, directory or "-" for stdin) with the same
options and print a unified diff. Resources are paired by identity
(namespace, group, kind, name), not by file name, so differently organized
trees can be compared. Each side must contain a resource only once
(identical copies are fine), so compare one cluster at a time. A resource that exists on one side only is
reported with one "Only in <old|new>: <file>" line (plus "(<path>)" if
the file holds several resources or is stdin), followed by the tools that
seem to manage it: helm, argocd, flux, fleet/wrangler, rancher, kapp,
kubectl apply, controllers of cluster platforms and operators that create
resources, the rendered-by annotation, app.kubernetes.io/managed-by, the
ownerHints of the config, the owners (ownerReferences) and managedFields
managers. The ---/+++ headers of a changed resource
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

diff never fails because of --reject-kinds or --helm-hooks=fail (also from
the config): it warns once per such resource. Helm hooks are kept silently
unless --helm-hooks or the config says otherwise.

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

	flags.compareOnly = true
	flags.register(cmd)
	cmd.Flags().StringVar(&out.format, "output", outputText, "Output format: text (unified diff), stat (summary per resource) or json (for scripts: {\"version\": 1, \"resources\": [...]} with one entry per differing resource)")
	cmd.Flags().BoolVar(&out.noSkipSummary, "no-skip-summary", false, "Do not write the summary of skipped resources to stderr")
	cmd.Flags().BoolVar(&out.full, "full", false, "Show the whole content of resources that exist on one side only, as a diff from or to /dev/null (git apply compatible output)")

	return cmd
}

// diffOutput holds the output flags of kubenorm diff.
type diffOutput struct {
	format        string // --output
	full          bool
	noSkipSummary bool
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

	sides, _, err := readInputSets(cmd, inputs{args: []string{oldPath}}, inputs{args: []string{newPath}})
	if err != nil {
		return err
	}

	noteSOPS(cmd, sides[0])
	noteSOPS(cmd, sides[1])

	oldSide, err := newDiffSide(sides[0], opts)
	if err != nil {
		return err
	}

	newSide, err := newDiffSide(sides[1], opts)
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
