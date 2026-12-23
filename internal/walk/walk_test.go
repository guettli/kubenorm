package walk

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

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

// A symlink to the root of the file system resolves to the root of the
// drive of the link. On Windows filepath.EvalSymlinks alone returns "\",
// which filepath.Abs puts on the drive of the working directory.
func TestResolve_LinkToRoot(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	link := filepath.Join(dir, "root")

	err := os.Symlink(string(filepath.Separator), link)
	if err != nil {
		skipOrFail(t, "symlinks not supported:", err)
	}

	got, err := Resolve(link)
	if err != nil {
		t.Fatal(err)
	}

	want := filepath.VolumeName(dir) + string(filepath.Separator)
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// A link to a directory of a relative input is skipped with a warning. Up
// to v1.93.0 the real directories were keyed by their relative path and
// the links by the absolute one, so "in/alias -> real" was read a second
// time, without a warning. Not parallel: t.Chdir.
func TestFiles_RelativeInputAlias(t *testing.T) {
	t.Chdir(t.TempDir())

	err := os.MkdirAll(filepath.Join("in", "real"), 0o750)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(filepath.Join("in", "real", "a.yaml"), nil, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	err = os.Symlink("real", filepath.Join("in", "alias"))
	if err != nil {
		skipOrFail(t, "symlinks not supported:", err)
	}

	var files, warnings []string

	err = Files("in", func(msg string) { warnings = append(warnings, msg) }, func(p string) error {
		files = append(files, filepath.ToSlash(p))

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(files, []string{"in/real/a.yaml"}) {
		t.Errorf("files: got %q", files)
	}

	if len(warnings) != 1 || !strings.Contains(filepath.ToSlash(warnings[0]), "skipped in/alias: it is the directory") ||
		!strings.HasSuffix(filepath.ToSlash(warnings[0]), "read already as in/real") {
		t.Errorf("warnings: got %q", warnings)
	}
}
