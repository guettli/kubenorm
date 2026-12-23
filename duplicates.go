package main

import (
	"fmt"
	"strings"

	"github.com/guettli/kubenorm/normalize"
	"github.com/spf13/cobra"
)

func buildDuplicatesCmd() *cobra.Command {
	var stdin inputDirs // no directory flags: only implicit stdin

	return &cobra.Command{
		Use:   "duplicates <file|dir|->...",
		Short: "Find resources that are defined more than once",
		Long: `Read manifests from files, directories (recursive) and stdin ("-", or
implicit if there is no argument and stdin is a file) and list every
resource that is defined more than once, with the files that define
it. Exit 1 if there is a duplicate. The resources are not normalized. A
resource is identified by group, kind, namespace and name, like in the
api-server: the same resource in two API versions is a duplicate, and the
namespace of a cluster-scoped resource does not count.

"norm" rejects a duplicate with different content within one call, and
writes an identical one once. If you render each component
into its own directory, with its own "norm --clean-out-dir", nothing checks
across the directories. Two components that render the same resource would
fight over it in the cluster. Run "duplicates" on the directories that are
applied to one cluster together.

Example:
  kubenorm duplicates zz_rendered`,
		Args: stdin.minimumArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := stdin.resolve(args)
			if err != nil {
				return err
			}

			resources, err := readInputs(cmd, in)
			if err != nil {
				return err
			}

			dups := normalize.Duplicates(resources)
			if len(dups) == 0 {
				return nil
			}

			var out strings.Builder

			for _, d := range dups {
				fmt.Fprintln(&out, d.Path)

				for _, s := range d.Sources {
					fmt.Fprintf(&out, "  %s\n", normalize.SourceLabel(s))
				}
			}

			err = writeStdout(cmd, out.String())
			if err != nil {
				return err
			}

			fmt.Fprintf(cmd.ErrOrStderr(), "duplicates: %d\n", len(dups))

			return errDifferences
		},
	}
}
