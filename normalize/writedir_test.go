package normalize

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteDirWith(t *testing.T) {
	t.Parallel()

	rendered := Rendered{"demo/ConfigMap/a.yaml": []byte("a\n")}

	for _, tc := range []struct {
		name string
		// setup prepares dir, which does not exist yet.
		setup   func(t *testing.T, dir string)
		opts    WriteDirOptions
		wantErr error  // matched with errors.Is
		errText string // or contained in the message
		// stale is a file that must be gone (or kept) afterwards.
		staleKept bool
	}{
		{name: "missing dir is created"},
		{name: "existing dir", setup: mkdirOut, wantErr: ErrDirExists},
		{name: "allow existing keeps stale files", setup: withStale, opts: WriteDirOptions{AllowExisting: true}, staleKept: true},
		{name: "clean removes stale files", setup: withStale, opts: WriteDirOptions{Clean: true}},
		{name: "clean refuses other files", setup: dirWithFile("notes.txt"), opts: WriteDirOptions{Clean: true}, wantErr: ErrNotRemovable},
		{name: "allow existing needs a directory", setup: asFile, opts: WriteDirOptions{AllowExisting: true}, errText: "is not a directory"},
		{name: "both options", opts: WriteDirOptions{Clean: true, AllowExisting: true}, errText: "mutually exclusive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := filepath.Join(t.TempDir(), "out")
			if tc.setup != nil {
				tc.setup(t, dir)
			}

			err := rendered.WriteDirWith(dir, tc.opts)

			switch {
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("got %v, want %v", err, tc.wantErr)
				}

				return
			case tc.errText != "":
				if err == nil || !strings.Contains(err.Error(), tc.errText) {
					t.Fatalf("got %v, want %q", err, tc.errText)
				}

				return
			case err != nil:
				t.Fatal(err)
			}

			got, err := os.ReadFile(filepath.Join(dir, "demo", "ConfigMap", "a.yaml"))
			if err != nil || string(got) != "a\n" {
				t.Fatalf("got %q %v", got, err)
			}

			_, err = os.Stat(filepath.Join(dir, "stale.yaml"))
			if kept := err == nil; kept != tc.staleKept {
				t.Fatalf("stale.yaml kept: %v, want %v", kept, tc.staleKept)
			}
		})
	}
}

func mkdirOut(t *testing.T, dir string) {
	t.Helper()

	err := os.Mkdir(dir, 0o755)
	if err != nil {
		t.Fatal(err)
	}
}

func withStale(t *testing.T, dir string) {
	t.Helper()
	dirWithFile("stale.yaml")(t, dir)
}

func dirWithFile(name string) func(t *testing.T, dir string) {
	return func(t *testing.T, dir string) {
		t.Helper()
		mkdirOut(t, dir)

		err := os.WriteFile(filepath.Join(dir, name), []byte("x\n"), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}
}

func asFile(t *testing.T, dir string) {
	t.Helper()

	err := os.WriteFile(dir, []byte("x\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}
