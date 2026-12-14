package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/guettli/kubenorm/normalize"
)

// The generated examples in docs/*.md match the current kubenorm. Not
// parallel: the examples run in docs/examples (os.Chdir).
func TestDocsExamplesUpToDate(t *testing.T) {
	pages, err := filepath.Glob("docs/*.md")
	if err != nil {
		t.Fatal(err)
	}

	for _, page := range pages {
		data, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}

		out, err := replaceExamples(data)
		if err != nil {
			t.Fatalf("%s: %v", page, err)
		}

		if string(out) != string(data) {
			t.Errorf("%s: the examples are not up to date, run: go run . gendocs", page)
		}
	}
}

func TestReplaceExamplesErrors(t *testing.T) {
	for _, tc := range []struct{ page, err string }{
		{"<!-- gendocs: file missing.yaml -->\n```\n```\n", "reading example input"},
		{"<!-- gendocs: run ls -->\n```\n```\n", "must start with kubenorm"},
		{"<!-- gendocs: run kubenorm norm missing.yaml -->\n```\n```\n", "exit code 2"},
		{"<!-- gendocs: file deploy.yaml -->\n\n```\n```\n", "only 0 are followed directly by a code block"},
		{"<!-- gendocs: file deploy.yaml -->\r\n```\r\n```\r\n", "only 0 are followed"},
	} {
		_, err := replaceExamples([]byte(tc.page))
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%q: got error %v, want %q", tc.page, err, tc.err)
		}
	}
}

// The yaml blocks of docs/config.md are valid configs.
func TestDocsConfigExamples(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("docs/config.md")
	if err != nil {
		t.Fatal(err)
	}

	blocks := regexp.MustCompile("(?s)```yaml\n(.*?)```").FindAllSubmatch(data, -1)
	if len(blocks) == 0 {
		t.Fatal("no yaml blocks in docs/config.md")
	}

	for _, b := range blocks {
		_, err := normalize.ParseConfig("docs/config.md", b[1])
		if err != nil {
			t.Errorf("%v\n%s", err, b[1])
		}
	}
}

func TestCodeBlockRejectsFence(t *testing.T) {
	t.Parallel()

	_, err := codeBlock("text", "a\n```\nb\n")
	if err == nil {
		t.Fatal("want an error for content with a fence")
	}
}

func TestSetEnvRestoresInReverse(t *testing.T) {
	t.Setenv("KUBENORM_GENDOCS_TEST", "before")

	restore, err := setEnv([]string{"KUBENORM_GENDOCS_TEST=1", "KUBENORM_GENDOCS_TEST=2"})
	if err != nil {
		t.Fatal(err)
	}

	if got := os.Getenv("KUBENORM_GENDOCS_TEST"); got != "2" {
		t.Fatalf("got %q, want 2", got)
	}

	restore()

	if got := os.Getenv("KUBENORM_GENDOCS_TEST"); got != "before" {
		t.Fatalf("got %q after restore, want before", got)
	}
}
