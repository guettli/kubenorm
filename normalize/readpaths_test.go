package normalize

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/guettli/kubenorm/internal/walk"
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
		setup     func(t *testing.T, dir string) []string
		want      []string // names of the resources read
		wantCount int      // number of resources, if want is nil
		warnings  []string // parts of the warnings of WalkWarnings, in order
		warnCount int      // number of warnings, if warnings is nil
		errText   string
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
			// Skipped with a warning: such trees worked before symlinks
			// were followed.
			name: "symlink to the directory itself is skipped",
			setup: func(t *testing.T, dir string) []string {
				t.Helper()
				writeTestFileAll(t, filepath.Join(dir, "in", "a.yaml"), cm("a"))
				symlink(t, ".", filepath.Join(dir, "in", "self"))
				symlink(t, "..", filepath.Join(dir, "in", "sub", "loop"))

				return []string{filepath.Join(dir, "in")}
			},
			want:     []string{"a"},
			warnings: []string{"in/self: it is the directory", "in/sub/loop: it is the directory"},
		},
		{
			name: "symlink cycle between two directories is skipped",
			setup: func(t *testing.T, dir string) []string {
				t.Helper()
				writeTestFileAll(t, filepath.Join(dir, "in", "a", "a.yaml"), cm("a"))
				writeTestFileAll(t, filepath.Join(dir, "in", "b", "b.yaml"), cm("b"))
				symlink(t, filepath.Join("..", "b"), filepath.Join(dir, "in", "a", "to-b"))
				symlink(t, filepath.Join("..", "a"), filepath.Join(dir, "in", "b", "to-a"))

				return []string{filepath.Join(dir, "in")}
			},
			want: []string{"a", "b"},
			// The real directories are read first: the links are skipped.
			warnings: []string{"in/a/to-b: it is the directory", "in/b/to-a: it is the directory"},
		},
		{
			// An alias of a real directory: the warning names the link,
			// not the real directory, also if the link comes first.
			name: "link to a real directory is skipped, not the directory",
			setup: func(t *testing.T, dir string) []string {
				t.Helper()
				writeTestFileAll(t, filepath.Join(dir, "s", "sub", "a.yaml"), cm("a"))
				symlink(t, "sub", filepath.Join(dir, "s", "alias"))

				return []string{filepath.Join(dir, "s")}
			},
			want:     []string{"a"},
			warnings: []string{"s/alias: it is the directory"},
		},
		{
			// "up -> .." would read the parent tree of the input.
			name: "link to a parent of the input is skipped",
			setup: func(t *testing.T, dir string) []string {
				t.Helper()
				writeTestFileAll(t, filepath.Join(dir, "outside.yaml"), cm("outside"))
				writeTestFileAll(t, filepath.Join(dir, "p", "a.yaml"), cm("a"))
				symlink(t, "..", filepath.Join(dir, "p", "up"))

				return []string{filepath.Join(dir, "p")}
			},
			want:     []string{"a"},
			warnings: []string{"p/up: it is the directory"},
		},
		{
			name: "link to the file system root is skipped",
			setup: func(t *testing.T, dir string) []string {
				t.Helper()
				writeTestFileAll(t, filepath.Join(dir, "esc", "a.yaml"), cm("a"))
				symlink(t, string(filepath.Separator), filepath.Join(dir, "esc", "root"))

				return []string{filepath.Join(dir, "esc")}
			},
			want:     []string{"a"},
			warnings: []string{"esc/root: it is the directory"},
		},
		{
			// Every level links twice to the next one: without the
			// visited set the walk would take 2^20 steps.
			name: "directories reached twice are walked once",
			setup: func(t *testing.T, dir string) []string {
				t.Helper()

				const depth = 20

				for i := range depth {
					writeTestFileAll(t, filepath.Join(dir, "levels", strconv.Itoa(i), "cm.yaml"), cm("l"+strconv.Itoa(i)))
				}

				// After the directories: on Windows a symlink to a
				// directory that does not exist yet is a file symlink.
				for i := range depth - 1 {
					level := filepath.Join(dir, "levels", strconv.Itoa(i))
					next := filepath.Join("..", strconv.Itoa(i+1))
					symlink(t, next, filepath.Join(level, "x"))
					symlink(t, next, filepath.Join(level, "y"))
				}

				return []string{filepath.Join(dir, "levels", "0")}
			},
			wantCount: 20,
			warnCount: 19,
		},
		{
			// Left by a killed "norm --clean-out-dir" next to the out-dir.
			name: "temporary directory of norm is skipped",
			setup: func(t *testing.T, dir string) []string {
				t.Helper()
				writeTestFileAll(t, filepath.Join(dir, "in", "out", "a.yaml"), cm("a"))
				writeTestFileAll(t, filepath.Join(dir, "in", ".out.kubenorm-123", "new", "a.yaml"), cm("a"))

				return []string{filepath.Join(dir, "in")}
			},
			want:     []string{"a"},
			warnings: []string{"in/.out.kubenorm-123: a temporary directory of an interrupted \"kubenorm norm --clean-out-dir\", delete it"},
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

				wd, err := os.Getwd()
				if err != nil {
					t.Fatal(err)
				}

				dir = relativeDir(t, wd, dir)
				writeTestFileAll(t, filepath.Join(dir, "in", "a.yaml"), cm("a"))

				rel, err := filepath.Rel(wd, filepath.Join(dir, "in"))
				if err != nil {
					t.Fatal(err)
				}

				return []string{rel, filepath.Join(dir, "in")}
			},
			want: []string{"a"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			paths := tc.setup(t, t.TempDir())

			resources, err := ReadPaths(paths, nil)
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

			if tc.want == nil && len(got) != tc.wantCount || tc.want != nil && strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("got %v, want %v (%d)", got, tc.want, tc.wantCount)
			}

			assertWarnings(t, walk.Warnings(paths), tc.warnings, tc.warnCount)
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
		skipOrFail(t, "symlinks not supported:", err)
	}
}

// relativeDir returns dir, or, if dir has no path relative to wd, a new
// temporary directory below wd. On the Windows runner the temporary
// directories are on C:, the checkout on D:.
func relativeDir(t *testing.T, wd, dir string) string {
	t.Helper()

	_, err := filepath.Rel(wd, dir)
	if err == nil {
		return dir
	}

	dir, err = os.MkdirTemp(wd, "testdir-") //nolint:usetesting // t.TempDir is the one on the other drive
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	return dir
}

// skipOrFail skips a test that needs what the system can't do, like
// symlinks without the privilege on Windows, but fails in CI, where a skip
// would go unnoticed.
func skipOrFail(t *testing.T, args ...any) {
	t.Helper()

	if os.Getenv("CI") != "" {
		t.Fatal(args...)
	}

	t.Skip(args...)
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

// assertWarnings checks that every warning contains the part of want at its
// index, or, without want, the number of warnings.
func assertWarnings(t *testing.T, warnings, want []string, count int) {
	t.Helper()

	if len(warnings) != max(len(want), count) {
		t.Fatalf("warnings: got %q, want %q", warnings, want)
	}

	for i, w := range want {
		if !strings.Contains(filepath.ToSlash(warnings[i]), w) {
			t.Fatalf("warning %d: got %q, want %q", i, warnings[i], w)
		}
	}
}
