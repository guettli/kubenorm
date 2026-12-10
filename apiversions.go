package main

import (
	"fmt"
	"strings"

	"github.com/guettli/kubenorm/normalize"
	"github.com/spf13/cobra"
)

func buildAPIVersionsCmd() *cobra.Command {
	var separator string

	cmd := &cobra.Command{
		Use:   "api-versions <file|dir|->...",
		Short: "List the API versions served by CRDs, for helm template --api-versions",
		Long: `Read CustomResourceDefinitions from files, directories (recursive) and stdin
("-") and print every API version they serve, as "group/version" and
"group/version/Kind", sorted and comma-separated, the format of
helm template --api-versions. Other resources are ignored.

"helm template" does not talk to a cluster, so a chart that checks
.Capabilities.APIVersions (for example to render a ServiceMonitor only if
the CRD exists) silently leaves out resources. Render the CRDs of the
cluster first, then pass their API versions to every other chart. This
works without a cluster and lets you render the charts in parallel.

Examples:
  api_versions=$(kubenorm api-versions zz_rendered/crds)
  helm template my-chart --api-versions "$api_versions"

  kubenorm api-versions zz_rendered/crds --separator ' ' | tr ' ' '\n'`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			resources, err := normalize.ReadPaths(args, cmd.InOrStdin())
			if err != nil {
				return err
			}

			versions := normalize.CRDAPIVersions(resources)
			if len(versions) == 0 {
				fmt.Fprintln(cmd.ErrOrStderr(), "Warning: no served versions of CustomResourceDefinitions found")
				return nil
			}

			fmt.Fprintln(cmd.OutOrStdout(), strings.Join(versions, separator))

			return nil
		},
	}

	cmd.Flags().StringVar(&separator, "separator", ",", "Separator between the versions")

	return cmd
}
