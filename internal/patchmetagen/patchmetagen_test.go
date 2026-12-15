package patchmetagen

import (
	"bytes"
	"os"
	"testing"
)

// normalize/patchmeta_generated.go is up to date with k8s.io/api.
func TestGeneratedUpToDate(t *testing.T) {
	t.Parallel()

	want, err := Generate()
	if err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile("../../normalize/patchmeta_generated.go")
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(got, want) {
		t.Fatal("normalize/patchmeta_generated.go is not up to date, run: go generate ./normalize")
	}
}
