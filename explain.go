package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/guettli/kubenorm/normalize"
	"github.com/spf13/cobra"
)

const explainValueLen = 60

func buildExplainCmd() *cobra.Command {
	var (
		flags normFlags
		dirs  inputDirs
	)

	cmd := &cobra.Command{
		Use:   "explain [<file|dir|->...] [--static-dir|--envsubst-dir|--template-dir|--normalized-dir DIR]...",
		Short: "Show which rule changes or drops what",
		Long: `Normalize like "norm" and print, for every resource, each change and the
rule or option that made it. Useful to write and debug your own config.

  - removed field     + added field     ~ changed value

The inputs are read like by norm: files, directories, stdin ("-", or
implicit if there is no other input and stdin is a file), --static-dir,
--envsubst-dir, --template-dir with --template-values, --patches and
--input-namespace. --normalized-dir is read like --static-dir: the
explanation shows what is not normalized. A pod selector that matches no pod and an unknown field are
warnings, so the explanation is still shown. A resource that makes norm
fail because of --reject-kinds or --helm-hooks=fail is shown with
"rejected"; a Helm hook that --helm-hooks=drop drops with "dropped".
Helm hooks are kept silently unless --helm-hooks or the config says
otherwise.

Example:
  kubenorm explain deployment.yaml --config my-rules.yaml`,
		Args: dirs.minimumArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runExplain(cmd, &flags, &dirs, args)
		},
	}

	flags.compareOnly = true
	flags.register(cmd)
	dirs.register(cmd)

	return cmd
}

// runExplain implements "kubenorm explain".
func runExplain(cmd *cobra.Command, flags *normFlags, dirs *inputDirs, args []string) error {
	in, err := dirs.resolve(args)
	if err != nil {
		return err
	}

	err = checkNamespaceFlags(flags, in)
	if err != nil {
		return err
	}

	opts, err := flags.options(cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	// explain is for debugging: a pod selector that matches no pod and an
	// unknown field are warnings, so the explanation is still shown.
	opts.StrictPodSelectors = false
	opts.StrictUnknownFields = false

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

	explanations, err := opts.Explain(resources)
	if err != nil {
		return err
	}

	_, err = fmt.Fprint(cmd.OutOrStdout(), formatExplanations(explanations))
	if err != nil {
		return fmt.Errorf("writing output: %w", err)
	}

	return nil
}

func formatChange(c normalize.Change) string {
	switch {
	case c.New == nil:
		return fmt.Sprintf("- %s: %s  [%s]", c.Path, formatValue(c.Old, explainValueLen), c.Reason)
	case c.Old == nil:
		return fmt.Sprintf("+ %s: %s  [%s]", c.Path, formatValue(c.New, explainValueLen), c.Reason)
	default:
		return fmt.Sprintf("~ %s: %s -> %s  [%s]", c.Path, formatValue(c.Old, explainValueLen), formatValue(c.New, explainValueLen), c.Reason)
	}
}

// formatValue renders a value compactly on one line, shortened to maxLen
// runes.
func formatValue(v any, maxLen int) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}

	if r := []rune(string(data)); len(r) > maxLen {
		return string(r[:maxLen]) + "..."
	}

	return string(data)
}

// formatExplanations writes the explanations for the terminal.
func formatExplanations(explanations []normalize.Explanation) string {
	var b strings.Builder

	for _, e := range explanations {
		fmt.Fprintf(&b, "%s (from %s)\n", e.Path, normalize.SourceLabel(e.Source))

		switch {
		case e.Dropped != "":
			fmt.Fprintf(&b, "  dropped: %s\n", e.Dropped)
		case len(e.Changes) == 0:
			b.WriteString("  unchanged\n")
		}

		if e.Rejected != "" {
			fmt.Fprintf(&b, "  rejected, norm fails: %s\n", e.Rejected)
		}

		for _, c := range e.Changes {
			b.WriteString("  " + formatChange(c) + "\n")
		}
	}

	return b.String()
}
