package main

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/guettli/kubenorm/normalize"
)

// skipCount is the number of resources of one kind that one reason drops,
// per side of kubenorm diff.
type skipCount struct {
	reason string
	// kind is Kind, or Kind.group for kinds outside the core group.
	kind     string
	old, new int
}

// skipKind names the kind of a skipped resource like kubectl does.
func skipKind(r *normalize.Resource) string {
	u := r.Unstructured()

	gvk := u.GroupVersionKind()
	if gvk.Group == "" {
		return gvk.Kind
	}

	return gvk.Kind + "." + gvk.Group
}

// countSkips groups the skipped resources of both sides by reason and kind,
// sorted by reason, then kind.
func countSkips(oldSkipped, newSkipped []normalize.Skipped) []skipCount {
	type key struct{ reason, kind string }

	counts := map[key]*skipCount{}

	add := func(skipped []normalize.Skipped, isOld bool) {
		for i := range skipped {
			k := key{skipped[i].Reason, skipKind(&skipped[i].Resource)}

			c := counts[k]
			if c == nil {
				c = &skipCount{reason: k.reason, kind: k.kind}
				counts[k] = c
			}

			if isOld {
				c.old++
			} else {
				c.new++
			}
		}
	}

	add(oldSkipped, true)
	add(newSkipped, false)

	out := make([]skipCount, 0, len(counts))
	for _, c := range counts {
		out = append(out, *c)
	}

	slices.SortFunc(out, func(a, b skipCount) int {
		if c := strings.Compare(a.reason, b.reason); c != 0 {
			return c
		}

		return strings.Compare(a.kind, b.kind)
	})

	return out
}

// writeSkipSummary writes how many resources each reason dropped, per kind
// and side:
//
//	Skipped resources        old  new
//	  skipResources[3] in common config
//	    Pod                   85    0
func writeSkipSummary(w io.Writer, counts []skipCount) {
	if len(counts) == 0 {
		return
	}

	const title = "Skipped resources"

	nameWidth, numWidth := len(title), len("old")
	for _, c := range counts {
		nameWidth = max(nameWidth, len("    ")+len(c.kind))
		numWidth = max(numWidth, len(strconv.Itoa(c.old)), len(strconv.Itoa(c.new)))
	}

	var b strings.Builder

	fmt.Fprintf(&b, "%-*s  %*s  %*s\n", nameWidth, title, numWidth, "old", numWidth, "new")

	for i, c := range counts {
		if i == 0 || counts[i-1].reason != c.reason {
			fmt.Fprintf(&b, "  %s\n", c.reason)
		}

		fmt.Fprintf(&b, "%-*s  %*d  %*d\n", nameWidth, "    "+c.kind, numWidth, c.old, numWidth, c.new)
	}

	_, _ = io.WriteString(w, b.String())
}
