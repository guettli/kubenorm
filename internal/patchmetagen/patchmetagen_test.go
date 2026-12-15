package patchmetagen

import (
	"bytes"
	"os"
	"testing"
)

// The generated files (normalize/patchmeta_generated.go,
// internal/builtinfields/builtinfields_generated.go) are up to date with
// k8s.io/api.
func TestGeneratedUpToDate(t *testing.T) {
	t.Parallel()

	for file, generate := range map[string]func() ([]byte, error){
		"patchmeta_generated.go":                               Generate,
		"../internal/builtinfields/builtinfields_generated.go": GenerateOmitEmpty,
	} {
		want, err := generate()
		if err != nil {
			t.Fatal(err)
		}

		got, err := os.ReadFile("../../normalize/" + file)
		if err != nil {
			t.Fatal(err)
		}

		if !bytes.Equal(got, want) {
			t.Fatalf("%s (relative to normalize) is not up to date, run: go generate ./normalize", file)
		}
	}
}
