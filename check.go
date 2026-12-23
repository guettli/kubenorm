package main

import (
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"

	"github.com/guettli/kubenorm/normalize"
	"github.com/spf13/cobra"
)

// runCheckOnly is norm --check, which reads the inputs as they are.
func runCheckOnly(cmd *cobra.Command, flags *normFlags, in inputs) error {
	if len(in.envsubst) > 0 {
		return errors.New("--check and --envsubst-dir are mutually exclusive")
	}

	if len(in.templates) > 0 || len(in.templateValues) > 0 {
		return errors.New("--check and --template-dir are mutually exclusive")
	}

	if len(in.patches) > 0 {
		return errors.New("--check and --patches are mutually exclusive")
	}

	return runCheck(cmd, flags, in)
}

func runCheck(cmd *cobra.Command, flags *normFlags, in inputs) error {
	normOpts, err := flags.options(cmd.ErrOrStderr())
	if err != nil {
		return err
	}

	resources, origins, err := readInputsOrigins(cmd, in)
	if err != nil {
		return err
	}

	noteSOPS(cmd, resources)

	normOpts = withInputNamespaces(normOpts, origins)

	check := newNormalizedCheck(resources, normOpts.RedactSecrets)

	kept, err := normOpts.Process(resources)
	if err != nil {
		return err
	}

	warnUnmatchedNamespaces(cmd.ErrOrStderr(), normOpts, resources)

	notNormalized, err := check.compare(cmd.OutOrStdout(), cmd.ErrOrStderr(), flags, kept)
	if err != nil {
		return err
	}

	if len(notNormalized) == 0 {
		return nil
	}

	fmt.Fprintf(cmd.ErrOrStderr(), "not normalized: %s\n", strings.Join(notNormalized, " "))

	return errDifferences
}

// normalizedCheck compares resources with their normalized version, for
// norm --check and --normalized-dir.
type normalizedCheck struct {
	// originals are the resources to check, which Process changes in
	// place; clones are copies of them, taken before.
	originals, clones []normalize.Resource
	// redacted are the labels of the sources with values which
	// --redact-secrets hides.
	redacted []string
}

// newNormalizedCheck copies the resources to check. Call it before Process.
func newNormalizedCheck(resources []normalize.Resource, redactSecrets bool) normalizedCheck {
	c := normalizedCheck{originals: resources, clones: normalize.CloneResources(resources)}

	if redactSecrets {
		c.redacted = redactInputs(c.clones)
	}

	return c
}

// compare writes the diff of every source file that is not normalized to w
// and returns their labels; kept is the result of Process. Comments, key
// order and the file layout are ignored.
func (c normalizedCheck) compare(w, stderr io.Writer, flags *normFlags, kept []normalize.Resource) ([]string, error) {
	// Only the scope filters (CLI flags) limit the raw side, so every change
	// and every resource dropped by the config shows up in the diff.
	cli, err := flags.cliConfig()
	if err != nil {
		return nil, err
	}

	rawOpts, err := flags.scopeOptions(cli)
	if err != nil {
		return nil, err
	}

	// Compare file by file: separate trees (one per cluster, say) may
	// legitimately contain the same resource.
	sourceDiffs, err := diffBySource(checkPairs(c.originals, c.clones, kept, rawOpts), func(source string) labels {
		return func(rel string) (string, string) {
			return normalize.SourceLabel(source), "normalized: " + rel
		}
	})
	if err != nil {
		return nil, err
	}

	notNormalized, err := writeSourceDiffs(w, sourceDiffs)
	if err != nil {
		return nil, err
	}

	return addRedacted(stderr, notNormalized, c.redacted), nil
}

// checkPairs pairs every resource with its normalized version. Process
// changed the originals in place and returned the kept ones; clones are the
// copies taken before. A resource that normalization drops (for example by a
// skipResources rule) stays as raw side only, so the check fails, unless the
// scope filters of rawOpts exclude it too.
func checkPairs(originals, clones, kept []normalize.Resource, rawOpts *normalize.Options) []checkPair {
	keptObjects := make(map[uintptr]bool, len(kept))
	for _, r := range kept {
		keptObjects[reflect.ValueOf(r.Object).Pointer()] = true
	}

	pairs := make([]checkPair, 0, len(originals))

	for i := range originals {
		r := &originals[i]
		if r.SOPSEncrypted {
			continue
		}

		p := checkPair{raw: clones[i], path: r.RelPath()}

		switch {
		case keptObjects[reflect.ValueOf(r.Object).Pointer()]:
			p.normalized = r
		case !rawOpts.Include(r.Unstructured(), r.Namespaced()):
			continue
		}

		pairs = append(pairs, p)
	}

	return pairs
}

// writeSourceDiffs writes the diffs and returns the labels of the sources
// that differ.
func writeSourceDiffs(w io.Writer, sourceDiffs []sourceDiff) ([]string, error) {
	var (
		differ []string
		out    strings.Builder
	)

	for _, sd := range sourceDiffs {
		if len(sd.Diffs) == 0 {
			continue
		}

		differ = append(differ, normalize.SourceLabel(sd.Source))

		for _, d := range sd.Diffs {
			out.WriteString(d)
		}
	}

	_, err := io.WriteString(w, out.String())
	if err != nil {
		return nil, fmt.Errorf("writing diff: %w", err)
	}

	return differ, nil
}

// redactInputs redacts the input side of the diff of norm --check
// --redact-secrets, so the diff never shows what the normalized side hides,
// and returns the labels of the sources with such values.
func redactInputs(clones []normalize.Resource) []string {
	var redacted []string

	for i := range clones {
		if !clones[i].SOPSEncrypted && normalize.Redact(clones[i].Object) {
			redacted = append(redacted, normalize.SourceLabel(clones[i].Source))
		}
	}

	slices.Sort(redacted)

	return slices.Compact(redacted)
}

// addRedacted reports the sources with values which --redact-secrets hides
// as not normalized, even if nothing else differs.
func addRedacted(w io.Writer, notNormalized, redacted []string) []string {
	if len(redacted) == 0 {
		return notNormalized
	}

	fmt.Fprintf(w, "values which --redact-secrets hides (not shown in the diff): %s\n", strings.Join(redacted, " "))

	for _, label := range redacted {
		if !slices.Contains(notNormalized, label) {
			notNormalized = append(notNormalized, label)
		}
	}

	return notNormalized
}
