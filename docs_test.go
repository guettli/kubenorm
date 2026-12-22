package main

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/guettli/kubenorm/normalize"
)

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

// gendocs is a tool of the repository (internal/cmd/gendocs), not a
// command of the release binary: it would overwrite docs/ in the current
// directory.
func TestNoGendocsCommand(t *testing.T) {
	t.Parallel()

	code, _, errOut := runCLI(t, "", "gendocs")
	if code != exitError || !strings.Contains(errOut, `unknown command "gendocs"`) {
		t.Fatalf("got %d: %s", code, errOut)
	}
}
