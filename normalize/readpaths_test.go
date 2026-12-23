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

func TestReadPaths_Symlinks(t *testing.T) {
	t.Parallel()

	cm := func(name string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + name + "\n"
	}

	for _, tc := range []struct {
		name string
		// setup creates the input below dir and returns the input paths.
		setup   func(t *testing.T, dir string) []string
		want    []string // names of the resources read
		errText string
	}{
		{
			// A symlinked subdirectory was skipped silently.
			name: "symlinked subdirectory is read",
			setup: func(t *testing.T, dir string) []string {
				t.Helper()
				writeTestFileAll(t, filepath.Join(dir, "shared", "a.yaml"), cm("a"))
				writeTestFileAll(t, filepath.Join(dir, "in", "b.yaml"), cm("b"))
				symlink(t, filepath.Join("..", "shared"), filepath.Join(dir, "in", "shared"))

				return []string{filepath.Join(dir, "in")}
			},
			want: []string{"b", "a"},
		},
		{
			name: "symlink to a parent directory is an error",
			setup: func(t *testing.T, dir string) []string {
				t.Helper()
				writeTestFileAll(t, filepath.Join(dir, "in", "a.yaml"), cm("a"))
				symlink(t, "..", filepath.Join(dir, "in", "sub", "loop"))

				return []string{filepath.Join(dir, "in")}
			},
			errText: "is a symlink to its parent directory",
		},
		{
			name: "file and symlink to it are read once",
			setup: func(t *testing.T, dir string) []string {
				t.Helper()
				writeTestFileAll(t, filepath.Join(dir, "in", "a.yaml"), cm("a"))
				symlink(t, "a.yaml", filepath.Join(dir, "in", "link.yaml"))

				return []string{filepath.Join(dir, "in")}
			},
			want: []string{"a"},
		},
		{
			// "duplicates dd $PWD/dd" reported every file as its own
			// duplicate.
			name: "relative and absolute path are read once",
			setup: func(t *testing.T, dir string) []string {
				t.Helper()
				writeTestFileAll(t, filepath.Join(dir, "in", "a.yaml"), cm("a"))

				wd, err := os.Getwd()
				if err != nil {
					t.Fatal(err)
				}

				rel, err := filepath.Rel(wd, filepath.Join(dir, "in"))
				if err != nil {
					t.Skip("no relative path to the temp dir:", err)
				}

				return []string{rel, filepath.Join(dir, "in")}
			},
			want: []string{"a"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			resources, err := ReadPaths(tc.setup(t, t.TempDir()), nil)
			if tc.errText != "" {
				if err == nil || !strings.Contains(err.Error(), tc.errText) {
					t.Fatalf("got %v, want %q", err, tc.errText)
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			var got []string
			for _, r := range resources {
				got = append(got, r.Unstructured().GetName())
			}

			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()

	err := os.MkdirAll(filepath.Dir(link), 0o750)
	if err != nil {
		t.Fatal(err)
	}

	err = os.Symlink(target, link)
	if err != nil {
		t.Skip("symlinks not supported:", err)
	}
}

// writeTestFileAll is writeTestFile, which creates the directory first.
func writeTestFileAll(t *testing.T, path, content string) {
	t.Helper()

	err := os.MkdirAll(filepath.Dir(path), 0o750)
	if err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, path, content)
}
