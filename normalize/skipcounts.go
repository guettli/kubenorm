package normalize

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// skipReasonSOPS is the Skip.Reason of SOPS-encrypted documents.
const skipReasonSOPS = "SOPS-encrypted"

// encryptedKind is the kind SkipCounts uses for SOPS-encrypted documents:
// SOPS encrypts apiVersion and kind too.
const encryptedKind = "(encrypted)"

// SkipCounts counts dropped resources by Skip.Reason and kind, in columns,
// for example the old and the new side of a diff. It is safe for concurrent
// use.
type SkipCounts struct {
	mu        sync.Mutex
	columns   []string
	counts    map[skipCountKey][]int
	uncounted map[skipCountKey][]bool
	note      string
}

type skipCountKey struct{ reason, kind string }

// SkipCount is the number of resources of one kind that one reason dropped,
// per column.
type SkipCount struct {
	Reason string
	// Kind is the Kind, Kind.group outside the core group (like kubectl), or
	// "(encrypted)" for SOPS-encrypted documents.
	Kind string
	// Counts has one entry per column of NewSkipCounts.
	Counts []int
	// Uncounted has one entry per column: true if the count of the column
	// is not known (see MarkUncounted). WriteSummary then prints "-"
	// instead of the count in Counts.
	Uncounted []bool
}

// NewSkipCounts returns empty counts with these column names.
func NewSkipCounts(columns ...string) *SkipCounts {
	return &SkipCounts{columns: columns, counts: map[skipCountKey][]int{}, uncounted: map[skipCountKey][]bool{}}
}

// Add counts item, dropped for skip, in the column with this index.
func (c *SkipCounts) Add(column int, skip Skip, item *unstructured.Unstructured) {
	key := skipCountKey{reason: skip.Reason, kind: skipKind(skip, item)}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.row(key)[column]++
}

// MarkUncounted marks the count of the row of skip and item in the column
// with this index as not known, for example because a side never read
// resources like item. WriteSummary prints "-" for it.
func (c *SkipCounts) MarkUncounted(column int, skip Skip, item *unstructured.Unstructured) {
	key := skipCountKey{reason: skip.Reason, kind: skipKind(skip, item)}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.row(key)

	uncounted := c.uncounted[key]
	if uncounted == nil {
		uncounted = make([]bool, len(c.columns))
		c.uncounted[key] = uncounted
	}

	uncounted[column] = true
}

// SetUncountedNote sets the text WriteSummary writes below the table if a
// count is marked as not known, to say why.
func (c *SkipCounts) SetUncountedNote(note string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.note = note
}

// AddSkipped counts the resources returned by ProcessSkipped in the column
// with this index.
func (c *SkipCounts) AddSkipped(column int, skipped []Skipped) {
	for i := range skipped {
		c.Add(column, skipped[i].Skip, skipped[i].Resource.Unstructured())
	}
}

func skipKind(skip Skip, item *unstructured.Unstructured) string {
	if skip.Reason == skipReasonSOPS {
		return encryptedKind
	}

	gvk := item.GroupVersionKind()
	if gvk.Group == "" {
		return gvk.Kind
	}

	return gvk.Kind + "." + gvk.Group
}

// Rows returns the counts sorted by reason, then kind.
func (c *SkipCounts) Rows() []SkipCount {
	c.mu.Lock()
	defer c.mu.Unlock()

	rows := make([]SkipCount, 0, len(c.counts))
	for key, counts := range c.counts {
		uncounted := slices.Clone(c.uncounted[key])
		if uncounted == nil {
			uncounted = make([]bool, len(c.columns))
		}

		rows = append(rows, SkipCount{Reason: key.reason, Kind: key.kind, Counts: slices.Clone(counts), Uncounted: uncounted})
	}

	slices.SortFunc(rows, func(a, b SkipCount) int {
		if c := strings.Compare(a.Reason, b.Reason); c != 0 {
			return c
		}

		return strings.Compare(a.Kind, b.Kind)
	})

	return rows
}

// WriteSummary writes the counts as a table, nothing if nothing was
// dropped. Counts marked as not known are "-", explained by the note of
// SetUncountedNote:
//
//	Skipped resources        old  new
//	  skipResources[pods] in common config
//	    Pod                   85    0
func (c *SkipCounts) WriteSummary(w io.Writer) error {
	rows := c.Rows()
	if len(rows) == 0 {
		return nil
	}

	const (
		title  = "Skipped resources"
		indent = "    "
	)

	nameWidth, numWidth := len(title), 0
	for _, name := range c.columns {
		numWidth = max(numWidth, len(name))
	}

	for _, row := range rows {
		nameWidth = max(nameWidth, len(indent)+len(row.Kind))
		for _, n := range row.Counts {
			numWidth = max(numWidth, len(strconv.Itoa(n)))
		}
	}

	var b strings.Builder

	anyUncounted := false

	fmt.Fprintf(&b, "%-*s", nameWidth, title)

	for _, name := range c.columns {
		fmt.Fprintf(&b, "  %*s", numWidth, name)
	}

	b.WriteString("\n")

	for i, row := range rows {
		if i == 0 || rows[i-1].Reason != row.Reason {
			fmt.Fprintf(&b, "  %s\n", row.Reason)
		}

		fmt.Fprintf(&b, "%-*s", nameWidth, indent+row.Kind)

		if writeSkipCounts(&b, row, numWidth) {
			anyUncounted = true
		}
	}

	c.mu.Lock()
	note := c.note
	c.mu.Unlock()

	if anyUncounted && note != "" {
		fmt.Fprintf(&b, "  -: %s\n", note)
	}

	_, err := io.WriteString(w, b.String())
	if err != nil {
		return fmt.Errorf("writing skip summary: %w", err)
	}

	return nil
}

// row returns the counts of key, created if missing. c.mu must be held.
func (c *SkipCounts) row(key skipCountKey) []int {
	counts := c.counts[key]
	if counts == nil {
		counts = make([]int, len(c.columns))
		c.counts[key] = counts
	}

	return counts
}

// writeSkipCounts writes the counts of row and the newline; it reports
// whether a count is not known.
func writeSkipCounts(b *strings.Builder, row SkipCount, numWidth int) bool {
	anyUncounted := false

	for col, n := range row.Counts {
		if row.Uncounted[col] {
			anyUncounted = true

			fmt.Fprintf(b, "  %*s", numWidth, "-")

			continue
		}

		fmt.Fprintf(b, "  %*d", numWidth, n)
	}

	b.WriteString("\n")

	return anyUncounted
}
