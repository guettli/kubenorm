package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// repoRoot is the root of the repository, seen from this package.
const repoRoot = "../../.."

// gen is the generator of the tests, with a kubenorm built by TestMain.
var gen generator

func TestMain(m *testing.M) {
	bin, cleanup, err := buildKubenorm(repoRoot)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	gen = generator{root: repoRoot, bin: bin}
	code := m.Run()

	cleanup()
	os.Exit(code)
}

// The generated examples in docs/*.md match the current kubenorm.
func TestDocsExamplesUpToDate(t *testing.T) {
	t.Parallel()

	pages, err := filepath.Glob(filepath.Join(repoRoot, "docs", "*.md"))
	if err != nil {
		t.Fatal(err)
	}

	for _, page := range pages {
		data, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}

		out, err := gen.replaceExamples(data)
		if err != nil {
			t.Fatalf("%s: %v", page, err)
		}

		if !sameExamples(string(out), string(data)) {
			t.Errorf("%s: the examples are not up to date, run: go run ./internal/cmd/gendocs", page)
		}
	}
}

// sameExamples compares generated docs. The docs show the output on Linux:
// on Windows kubenorm names the files of an input directory with "\"
// (patches\010-resources.yaml), so there the separators don't count.
func sameExamples(got, want string) bool {
	if runtime.GOOS == "windows" {
		got = strings.ReplaceAll(got, `\`, "/")
		want = strings.ReplaceAll(want, `\`, "/")
	}

	return got == want
}

// docs/reference.md matches the help texts of the current kubenorm.
func TestReferenceUpToDate(t *testing.T) {
	t.Parallel()

	want, err := gen.referenceDoc()
	if err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(filepath.Join(repoRoot, "docs", "reference.md"))
	if err != nil {
		t.Fatal(err)
	}

	if string(got) != string(want) {
		t.Error("docs/reference.md is not up to date, run: go run ./internal/cmd/gendocs")
	}

	// Every command, also the subcommands of completion, but not help.
	for _, cmd := range []string{"kubenorm", "kubenorm norm", "kubenorm completion bash"} {
		if !strings.Contains(string(want), "\n## `"+cmd+"`\n") {
			t.Errorf("no section for %s", cmd)
		}
	}

	if strings.Contains(string(want), "## `kubenorm help`") {
		t.Error("the help command has a section")
	}
}

func TestReplaceExamplesErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ page, err string }{
		{"<!-- gendocs: file missing.yaml -->\n```\n```\n", "reading example input"},
		{"<!-- gendocs: run ls -->\n```\n```\n", "must start with kubenorm"},
		{"<!-- gendocs: run kubenorm norm missing.yaml -->\n```\n```\n", "exit status 2"},
		{"<!-- gendocs: file deploy.yaml -->\n\n```\n```\n", "only 0 are followed directly by a code block"},
		{"<!-- gendocs: file deploy.yaml -->\r\n```\r\n```\r\n", "only 0 are followed"},
	} {
		_, err := gen.replaceExamples([]byte(tc.page))
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%q: got error %v, want %q", tc.page, err, tc.err)
		}
	}
}

// NAME=value before the command is set in its environment.
func TestRunExampleEnv(t *testing.T) {
	t.Parallel()

	out, err := gen.runExample([]string{"CLUSTER=from-env"}, []string{"kubenorm", "norm", "--envsubst-dir", "envsubst-input"})
	if err != nil || !strings.Contains(out, "Hello from from-env") {
		t.Fatalf("got %v:\n%s", err, out)
	}

	env, words := splitEnv("A=1 B=2 kubenorm version")
	if !slices.Equal(env, []string{"A=1", "B=2"}) || !slices.Equal(words, []string{"kubenorm", "version"}) {
		t.Fatalf("got %q %q", env, words)
	}
}

func TestSubcommands(t *testing.T) {
	t.Parallel()

	help := "Usage:\n  kubenorm [command]\n\nAvailable Commands:\n  diff        Show a diff\n  help        Help\n\nFlags:\n  -h, --help\n"
	if got := subcommands(help); !slices.Equal(got, []string{"diff", "help"}) {
		t.Fatalf("got %q", got)
	}

	if got := subcommands("Usage:\n  kubenorm norm [flags]\n"); got != nil {
		t.Fatalf("got %q for a command without subcommands", got)
	}
}

func TestCodeBlockRejectsFence(t *testing.T) {
	t.Parallel()

	_, err := codeBlock("text", "a\n```\nb\n")
	if err == nil {
		t.Fatal("want an error for content with a fence")
	}
}
