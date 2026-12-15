// Command cmd writes normalize/patchmeta_generated.go and
// internal/builtinfields/builtinfields_generated.go, see package
// patchmetagen. Run it with go generate ./normalize.
package main

import (
	"fmt"
	"os"

	"github.com/guettli/kubenorm/internal/patchmetagen"
)

func main() {
	for file, generate := range map[string]func() ([]byte, error){
		"patchmeta_generated.go":                               patchmetagen.Generate,
		"../internal/builtinfields/builtinfields_generated.go": patchmetagen.GenerateOmitEmpty,
	} {
		out, err := generate()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}

		err = os.WriteFile(file, out, 0o600)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}
