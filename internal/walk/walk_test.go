package walk

import (
	"os"
	"path/filepath"
	"testing"
)

// A symlink to the root of the file system resolves to the root of the
// drive of the link. On Windows filepath.EvalSymlinks alone returns "\",
// which filepath.Abs puts on the drive of the working directory.
func TestResolve_LinkToRoot(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	link := filepath.Join(dir, "root")

	err := os.Symlink(string(filepath.Separator), link)
	if err != nil {
		t.Skip("symlinks not supported:", err)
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
