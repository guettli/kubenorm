package main

import (
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the want files of testdata/golden and testdata/golden-diff")

// TestGolden normalizes rendered helm charts (scripts/render-golden-inputs.sh)
// and compares the result with want.yaml. Run with -update after a deliberate
// change and review the diff.
func TestGolden(t *testing.T) {
	t.Parallel()

	dirs, err := filepath.Glob("testdata/golden/*")
	if err != nil {
		t.Fatal(err)
	}

	for _, dir := range dirs {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			t.Parallel()

			args, err := os.ReadFile(filepath.Join(dir, "args"))
			if err != nil {
				t.Fatal(err)
			}

			cliArgs := append([]string{"norm", filepath.Join(dir, "input.yaml")}, strings.Fields(string(args))...)

			code, stdout, stderr := runCLI(t, "", cliArgs...)
			if code != 0 {
				t.Fatalf("exit code %d: %s", code, stderr)
			}

			got := stripHeader(stdout)
			wantFile := filepath.Join(dir, "want.yaml")

			if *update {
				err = os.WriteFile(wantFile, []byte(got), 0o600) //nolint:gosec // path comes from testdata/golden
				if err != nil {
					t.Fatal(err)
				}
			}

			want, err := os.ReadFile(wantFile)
			if err != nil {
				t.Fatal(err)
			}

			if got != string(want) {
				t.Errorf("output differs from %s, run: go test -run TestGolden -update\n%s", wantFile, goldenDiff(wantFile, string(want), got))
			}

			// Idempotent: normalizing the output again changes nothing.
			cliArgs[1] = wantFile

			code, stdout, stderr = runCLI(t, "", cliArgs...)
			if code != 0 {
				t.Fatalf("second pass: exit code %d: %s", code, stderr)
			}

			if again := stripHeader(stdout); again != got {
				t.Errorf("not idempotent: normalizing %s changes it", wantFile)
			}
		})
	}
}

// TestGoldenDiff runs kubenorm diff on testdata/golden-diff/input/{old,new}
// with the args of each case in testdata/golden-diff/cases and compares the
// output with want.txt, so a change of the output format shows up in review.
func TestGoldenDiff(t *testing.T) {
	t.Parallel()

	cases, err := filepath.Glob("testdata/golden-diff/cases/*")
	if err != nil {
		t.Fatal(err)
	}

	for _, dir := range cases {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			t.Parallel()

			args, err := os.ReadFile(filepath.Join(dir, "args"))
			if err != nil {
				t.Fatal(err)
			}

			cliArgs := append([]string{"diff", "testdata/golden-diff/input/old", "testdata/golden-diff/input/new"}, strings.Fields(string(args))...)

			code, stdout, stderr := runCLI(t, "", cliArgs...)
			if code != 1 {
				t.Fatalf("exit code %d, want 1: %s", code, stderr)
			}

			// stderr (the skip summary) is part of the output too; most
			// cases have none, so its file exists only if it is not empty.
			checkGoldenFile(t, filepath.Join(dir, "want.txt"), stdout, false)
			checkGoldenFile(t, filepath.Join(dir, "want-stderr.txt"), stderr, true)
		})
	}
}

// checkGoldenFile compares got with wantFile (rewriting it with -update).
// With optional a missing file means empty output, and -update removes the
// file instead of writing an empty one.
func checkGoldenFile(t *testing.T, wantFile, got string, optional bool) {
	t.Helper()

	if *update {
		updateGoldenFile(t, wantFile, got, optional)
	}

	want, err := os.ReadFile(wantFile)
	if optional && errors.Is(err, fs.ErrNotExist) {
		err = nil
	}

	if err != nil {
		t.Fatal(err)
	}

	if got != string(want) {
		t.Errorf("output differs from %s, run: go test -run TestGoldenDiff -update\n%s", wantFile, goldenDiff(wantFile, string(want), got))
	}
}

// updateGoldenFile writes got to wantFile, or removes an optional file if
// got is empty.
func updateGoldenFile(t *testing.T, wantFile, got string, optional bool) {
	t.Helper()

	if !optional || got != "" {
		err := os.WriteFile(wantFile, []byte(got), 0o600) //nolint:gosec // path comes from testdata/golden-diff
		if err != nil {
			t.Fatal(err)
		}

		return
	}

	err := os.Remove(wantFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

// goldenDiff returns a unified diff from the want file to the output.
func goldenDiff(wantFile, want, got string) string {
	return unifiedDiff(wantFile, statusModified, []byte(want), []byte(got), func(string) (string, string) {
		return wantFile, "got"
	})
}
