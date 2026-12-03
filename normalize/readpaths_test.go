package normalize

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// onceReader fails if it is read again after it returned io.EOF.
type onceReader struct {
	r    io.Reader
	done bool
}

func (o *onceReader) Read(p []byte) (int, error) {
	if o.done {
		return 0, errors.New("stdin read twice")
	}

	n, err := o.r.Read(p)
	if errors.Is(err, io.EOF) {
		o.done = true
	}

	return n, err //nolint:wrapcheck // io.ReadAll expects io.EOF unwrapped
}

func TestReadPaths_StdinWithPaths(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	file := filepath.Join(dir, "sub", "b.yaml")

	err := os.MkdirAll(filepath.Dir(file), 0o750)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(file, []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: from-file\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	stdin := &onceReader{r: strings.NewReader("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: from-stdin\n")}

	inputs := []string{dir, StdinPath, StdinPath}

	resources, err := ReadPaths(inputs, stdin)
	if err != nil {
		t.Fatal(err)
	}

	if len(inputs) != 3 || inputs[1] != StdinPath {
		t.Fatalf("ReadPaths modified its input slice: %v", inputs)
	}

	if len(resources) != 2 {
		t.Fatalf("expected 2 resources, got %d", len(resources))
	}

	// Stdin comes first, then the files.
	want := []struct{ name, source string }{
		{"from-stdin", StdinPath},
		{"from-file", file},
	}
	for i, w := range want {
		if got := resources[i].Unstructured().GetName(); got != w.name || resources[i].Source != w.source {
			t.Errorf("resource %d: got %s from %s, want %s from %s", i, got, resources[i].Source, w.name, w.source)
		}
	}
}

func TestReadPaths_MissingPathFailsBeforeReadingStdin(t *testing.T) {
	t.Parallel()

	stdin := &failingReader{}

	_, err := ReadPaths([]string{StdinPath, filepath.Join(t.TempDir(), "missing")}, stdin)
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("expected an error for the missing path, got %v", err)
	}

	if stdin.read {
		t.Fatal("stdin was read before the paths were checked")
	}
}

type failingReader struct{ read bool }

func (f *failingReader) Read([]byte) (int, error) {
	f.read = true

	return 0, errors.New("unexpected read")
}

func TestSourceLabel(t *testing.T) {
	t.Parallel()

	if got := SourceLabel(StdinPath); got != "stdin" {
		t.Errorf("SourceLabel(%q) = %q", StdinPath, got)
	}

	if got := SourceLabel("a.yaml"); got != "a.yaml" {
		t.Errorf("SourceLabel(a.yaml) = %q", got)
	}
}
