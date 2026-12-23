package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareOutDir(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// setup prepares dir, which does not exist yet.
		setup   func(t *testing.T, dir string)
		mode    outDirMode
		errText string
		// staleKept: stale.yaml is still there afterwards.
		staleKept bool
	}{
		{name: "missing dir"},
		{name: "existing dir", setup: mkdirOut, errText: "already exists, use --clean-out-dir"},
		{name: "allow existing keeps stale files", setup: dirWithFile("stale.yaml"), mode: outDirMode{allowExisting: true}, staleKept: true},
		{name: "clean removes stale files", setup: dirWithFile("stale.yaml"), mode: outDirMode{clean: true}},
		{name: "clean refuses other files", setup: dirWithFile("notes.txt"), mode: outDirMode{clean: true}, errText: "--clean-out-dir"},
		{name: "allow existing needs a directory", setup: asFile, mode: outDirMode{allowExisting: true}, errText: "is not a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := filepath.Join(t.TempDir(), "out")
			if tc.setup != nil {
				tc.setup(t, dir)
			}

			err := prepareOutDir(dir, tc.mode)

			switch {
			case tc.errText != "":
				if err == nil || !strings.Contains(err.Error(), tc.errText) {
					t.Fatalf("got %v, want %q", err, tc.errText)
				}

				return
			case err != nil:
				t.Fatal(err)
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

func dirWithFile(name string) func(t *testing.T, dir string) {
	return func(t *testing.T, dir string) {
		t.Helper()
		mkdirOut(t, dir)
		writeFile(t, filepath.Join(dir, name), "x\n")
	}
}

func asFile(t *testing.T, dir string) {
	t.Helper()
	writeFile(t, dir, "x\n")
}
