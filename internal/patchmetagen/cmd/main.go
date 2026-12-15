// Command cmd writes normalize/patchmeta_generated.go, see package
// patchmetagen. Run it with go generate ./normalize.
package main

import (
	"fmt"
	"os"

	"github.com/guettli/kubenorm/internal/patchmetagen"
)

func main() {
	out, err := patchmetagen.Generate()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	err = os.WriteFile("patchmeta_generated.go", out, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
