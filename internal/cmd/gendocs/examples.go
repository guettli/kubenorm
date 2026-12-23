package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// examplesDir holds the input files of the examples in the documentation,
// relative to the root of the repository. Commands of the examples run in
// this directory.
const examplesDir = "docs/examples"

// Generated examples in docs/*.md. A marker comment is followed by a code
// block, which gendocs replaces:
//
//	<!-- gendocs: file deploy.yaml -->            the file below docs/examples
//	<!-- gendocs: run kubenorm norm deploy.yaml --> the output of the command
//	<!-- gendocs: session kubenorm explain x.yaml --> "$ command" and its output
//
// The command may start with NAME=value assignments, which are set in the
// environment while it runs. stdout and stderr are both shown. So the
// examples always show what the current kubenorm prints.
var (
	exampleMarker = regexp.MustCompile("(?m)^<!-- gendocs: (file|run|session) (.+?) -->\n```[a-z0-9-]*\n(?s:.*?\n)??```\n")
	anyMarker     = regexp.MustCompile("(?m)^<!-- gendocs:")
	envAssignment = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*=`)
	versionHeader = regexp.MustCompile(`(?m)^(# https://github\.com/guettli/kubenorm version: ).*$`)
)

// generateExamples updates the examples of every page in docs/.
func (g generator) generateExamples() error {
	pages, err := filepath.Glob(filepath.Join(g.root, "docs", "*.md"))
	if err != nil {
		return fmt.Errorf("listing docs: %w", err)
	}

	for _, page := range pages {
		data, err := os.ReadFile(page)
		if err != nil {
			return fmt.Errorf("reading %s: %w", page, err)
		}

		out, err := g.replaceExamples(data)
		if err != nil {
			return fmt.Errorf("%s: %w", page, err)
		}

		if bytes.Equal(out, data) {
			continue
		}

		err = os.WriteFile(page, out, 0o600) //nolint:gosec // page comes from the glob docs/*.md
		if err != nil {
			return fmt.Errorf("writing %s: %w", page, err)
		}
	}

	return nil
}

// replaceExamples returns the page data with its examples updated.
func (g generator) replaceExamples(data []byte) ([]byte, error) {
	// A marker without a code block right after it would be skipped
	// silently, and its example would go stale.
	markers, blocks := len(anyMarker.FindAllIndex(data, -1)), len(exampleMarker.FindAllIndex(data, -1))
	if markers != blocks {
		return nil, fmt.Errorf("%d gendocs markers, but only %d are followed directly by a code block (```, LF line endings)", markers, blocks)
	}

	var firstErr error

	out := exampleMarker.ReplaceAllFunc(data, func(match []byte) []byte {
		sub := exampleMarker.FindSubmatch(match)
		mode, arg := string(sub[1]), string(sub[2])

		block, err := g.renderExample(mode, arg)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("example %q: %w", arg, err)
			}

			return match
		}

		return fmt.Appendf(nil, "<!-- gendocs: %s %s -->\n%s", mode, arg, block)
	})

	return out, firstErr
}

// renderExample returns the code block of one example.
func (g generator) renderExample(mode, arg string) (string, error) {
	if mode == "file" {
		content, err := os.ReadFile(filepath.Join(g.root, examplesDir, arg))
		if err != nil {
			return "", fmt.Errorf("reading example input: %w", err)
		}

		return codeBlock(languageOf(arg), string(content))
	}

	env, words := splitEnv(arg)

	output, err := g.runExample(env, words)
	if err != nil {
		return "", err
	}

	if mode == "session" {
		return codeBlock("text", "$ "+arg+"\n"+output)
	}

	lang := "text"
	if len(words) > 1 && words[1] == "norm" {
		lang = "yaml"
	}

	return codeBlock(lang, output)
}

// splitEnv splits a command line at spaces (no quoting) into the leading
// NAME=value assignments and the command.
func splitEnv(command string) (env, words []string) {
	words = strings.Fields(command)
	for len(words) > 0 && envAssignment.MatchString(words[0]) {
		env = append(env, words[0])
		words = words[1:]
	}

	return env, words
}

// runExample runs a kubenorm command in examplesDir with the environment
// assignments and returns stdout and stderr. Exit code 1 (differences) is
// fine, 2 is an error.
func (g generator) runExample(env, words []string) (string, error) {
	if len(words) == 0 || words[0] != toolName {
		return "", errors.New("the command must start with " + toolName)
	}

	output, err := g.output(env, words[1:]...)
	if err != nil {
		return "", err
	}

	// The version changes with every release.
	return versionHeader.ReplaceAllString(output, "${1}vX.Y.Z"), nil
}

func languageOf(file string) string {
	switch filepath.Ext(file) {
	case ".yaml", ".yml":
		return "yaml"
	case ".j2":
		// Templates of --template-dir (Rouge, the highlighter of Jekyll,
		// knows Jinja).
		return "jinja"
	default:
		return "text"
	}
}

// codeBlock returns content as a fenced code block. Content with a fence
// would end the block early, so it is an error.
func codeBlock(lang, content string) (string, error) {
	if strings.Contains(content, "```") {
		return "", errors.New("the content contains ```, which would end the code block")
	}

	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}

	return "```" + lang + "\n" + content + "```\n", nil
}
