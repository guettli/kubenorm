package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/guettli/kubenorm/normalize"
)

const diffTestCM = `apiVersion: v1
kind: ConfigMap
metadata:
  name: a
  namespace: ns
data:
  k: v1
`

func renderYAML(t *testing.T, yamlDocs string) normalize.Rendered {
	t.Helper()

	resources, err := normalize.ParseYAML([]byte(yamlDocs), "test")
	if err != nil {
		t.Fatal(err)
	}

	rendered, err := normalize.Render(resources)
	if err != nil {
		t.Fatal(err)
	}

	return rendered
}

func TestComputeDiff(t *testing.T) {
	t.Parallel()

	oldSide := renderYAML(t, diffTestCM)
	newSide := renderYAML(t, strings.Replace(diffTestCM, "k: v1", "k: v2", 1)+"---\n"+strings.Replace(diffTestCM, "name: a", "name: b", 1))

	diffs := computeDiff(oldSide, newSide, prefixLabels("old", "new"))
	if len(diffs) != 2 || !strings.HasPrefix(diffs[1], "--- /dev/null") {
		t.Fatalf("unexpected diffs %+v", diffs)
	}

	out := diffs[0] + diffs[1]
	for _, want := range []string{"--- old/ns/ConfigMap/a.yaml", "+++ new/ns/ConfigMap/a.yaml", "-  k: v1", "+  k: v2", "--- /dev/null", "+++ new/ns/ConfigMap/b.yaml", "@@ -0,0 +1,"} {
		if !strings.Contains(out, want) {
			t.Errorf("diff output misses %q:\n%s", want, out)
		}
	}

	for _, full := range []bool{false, true} {
		if diffs := compareRendered(oldSide, oldSide, prefixLabels("a", "b"), full, nil); len(diffs) != 0 {
			t.Fatalf("expected no diff, got %+v", diffs)
		}
	}
}

func TestCompareRendered(t *testing.T) {
	t.Parallel()

	oldSide := renderYAML(t, diffTestCM+"---\n"+strings.Replace(diffTestCM, "name: a", "name: c", 1))
	newSide := renderYAML(t, strings.Replace(diffTestCM, "k: v1", "k: v2", 1)+"---\n"+strings.Replace(diffTestCM, "name: a", "name: b", 1))

	diffs := compareRendered(oldSide, newSide, prefixLabels("old", "new"), false, nil)

	got := make([]string, len(diffs))
	for i, d := range diffs {
		got[i] = fmt.Sprintf("%s %s %v", d.rel, d.status, d.unified != "")
	}

	want := []string{"ns/ConfigMap/a.yaml modified true", "ns/ConfigMap/b.yaml added false", "ns/ConfigMap/c.yaml deleted false"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}

	if !strings.Contains(diffs[0].unified, "+  k: v2") {
		t.Errorf("modified resource misses its diff:\n%s", diffs[0].unified)
	}
}

func TestNewDiffSide(t *testing.T) {
	t.Parallel()

	stream := diffTestCM + "---\n" + strings.Replace(diffTestCM, "name: a", "name: b\n  labels:\n    app.kubernetes.io/managed-by: Helm\n  annotations:\n    meta.helm.sh/release-name: web\n    meta.helm.sh/release-namespace: ns", 1)

	multi, err := normalize.ParseYAML([]byte(stream), "chart.yaml")
	if err != nil {
		t.Fatal(err)
	}

	single, err := normalize.ParseYAML([]byte(strings.Replace(diffTestCM, "name: a", "name: c", 1)), "dump/ns/ConfigMap/c.yaml")
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := normalize.LoadConfig(true, "")
	if err != nil {
		t.Fatal(err)
	}

	side, err := newDiffSide(append(multi, single...), &normalize.Options{Config: cfg})
	if err != nil {
		t.Fatal(err)
	}

	for rel, want := range map[string]string{
		"ns/ConfigMap/a.yaml": "Only in new: chart.yaml (ns/ConfigMap/a.yaml)\n",
		"ns/ConfigMap/b.yaml": "Only in new: chart.yaml (ns/ConfigMap/b.yaml) managed by: helm release ns/web\n",
		"ns/ConfigMap/c.yaml": "Only in new: dump/ns/ConfigMap/c.yaml\n",
	} {
		if got := onlyInLine(side.origins[rel], "new"); got != want {
			t.Errorf("%s: got %q, want %q", rel, got, want)
		}
	}

	if strings.Contains(string(side.rendered["ns/ConfigMap/b.yaml"]), "helm") {
		t.Errorf("helm fields not normalized away:\n%s", side.rendered["ns/ConfigMap/b.yaml"])
	}
}

// TestNewDiffSide_KeepsOriginsAcrossProcess guards the assumption that
// Process normalizes the objects in place: List items, a moved namespace and
// canonicalized quantities still map back to their source.
func TestNewDiffSide_KeepsOriginsAcrossProcess(t *testing.T) {
	t.Parallel()

	resources, err := normalize.ParseYAML([]byte(`
apiVersion: v1
kind: List
items:
  - apiVersion: v1
    kind: LimitRange
    metadata:
      name: lr
      namespace: old
      labels:
        kapp.k14s.io/app: "1"
    spec:
      limits:
        - type: Container
          default:
            cpu: 1000m
`), "list.yaml")
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := normalize.LoadConfig(true, "")
	if err != nil {
		t.Fatal(err)
	}

	side, err := newDiffSide(resources, &normalize.Options{Config: cfg, OverwriteNamespace: "new"})
	if err != nil {
		t.Fatal(err)
	}

	want := "Only in new: list.yaml managed by: kapp app 1\n"
	if got := onlyInLine(side.origins["new/LimitRange/lr.yaml"], "new"); got != want {
		t.Fatalf("got %q, want %q (origins %+v)", got, want, side.origins)
	}
}

func TestReadHeader(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ in, want string }{
		{"# a\n# b\napiVersion: v1\n", "# a\n# b\n"},
		{"apiVersion: v1\n# a\n", ""},
		{"---\n# a\n", ""},
		{"# a\n\n# b\n", "# a\n"},
		{"# a\r\napiVersion: v1\r\n", ""},
		{"# a", ""},
		{"", ""},
	} {
		if got := readHeader([]byte(tc.in)); got != tc.want {
			t.Errorf("readHeader(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestWriteDiffStat(t *testing.T) {
	t.Parallel()

	var b strings.Builder

	err := writeDiffStat(&b, []diffStat{
		{rel: "ns/ConfigMap/big.yaml", status: statusModified, insertions: 3, deletions: 77, resources: 1},
		{rel: "ns/ConfigMap/ü.yaml", status: statusAdded, insertions: 1, resources: 1},
	})
	if err != nil {
		t.Fatal(err)
	}

	// git: 1+3*39/80 = 2 plus, 1+80*39/80 = 40 in total.
	want := " M ns/ConfigMap/big.yaml | 80 ++" + strings.Repeat("-", 38) + "\n" +
		" A ns/ConfigMap/ü.yaml   |  1 +\n" +
		" 2 resources changed (1 added, 1 modified), 4 insertions(+), 77 deletions(-)\n"
	if b.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", b.String(), want)
	}

	b.Reset()

	err = writeDiffStat(&b, []diffStat{{rel: "a", status: statusDeleted, deletions: 1, resources: 1}})
	if want := " D a | 1 -\n 1 resource changed (1 deleted), 1 deletion(-)\n"; err != nil || b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}

	b.Reset()

	err = writeDiffStat(&b, nil)
	if err != nil || b.Len() != 0 {
		t.Errorf("no differences: got %q, %v", b.String(), err)
	}
}

func TestComputeStatsDashLines(t *testing.T) {
	t.Parallel()

	oldSide := normalize.Rendered{"a.yaml": []byte("-- x: 1\nk: v\n")}
	newSide := normalize.Rendered{"a.yaml": []byte("++ y: 1\nk: v\n")}
	diffs := compareRendered(oldSide, newSide, prefixLabels("a", "b"), false, nil)

	got := computeStats(diffs, diffSide{rendered: oldSide}, diffSide{rendered: newSide})
	if len(got) != 1 || got[0].insertions != 1 || got[0].deletions != 1 {
		t.Errorf("got %+v", got)
	}
}

func TestNamespaceOf(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		rel, want string
		ok        bool
	}{
		{"ns/ConfigMap/a.yaml", "ns", true},
		{"_cluster/Namespace/ns.yaml", "ns", true},
		{"_cluster/ClusterRole/a.yaml", "", false},
		{"_cluster/example.com_Namespace/ns.yaml", "", false},
		{"a.yaml", "", false},
	} {
		got, ok := namespaceOf(tc.rel)
		if got != tc.want || ok != tc.ok {
			t.Errorf("namespaceOf(%q) = %q, %v, want %q, %v", tc.rel, got, ok, tc.want, tc.ok)
		}
	}
}

func TestGroupNamespaces(t *testing.T) {
	t.Parallel()

	oldSide := normalize.Rendered{
		"both/ConfigMap/a.yaml":         []byte("a\n"),
		"gone/ConfigMap/a.yaml":         []byte("a\n"),
		"gone/ConfigMap/b.yaml":         []byte("b\n"),
		"single/ConfigMap/a.yaml":       []byte("a\n"),
		"_cluster/Namespace/empty.yaml": []byte("ns\n"),
		"filtered/ConfigMap/a.yaml":     []byte("a\n"),
		"filtered/ConfigMap/b.yaml":     []byte("b\n"),
	}
	newSide := normalize.Rendered{
		"both/ConfigMap/b.yaml":         []byte("b\n"),
		"_cluster/Namespace/extra.yaml": []byte("ns\n"),
		"extra/ConfigMap/a.yaml":        []byte("a\n"),
		"_cluster/Namespace/zzz.yaml":   []byte("ns\n"),
		"zzz/ConfigMap/a.yaml":          []byte("a\n"),
		// A Namespace object keeps its namespace on the side.
		"_cluster/Namespace/single.yaml": []byte("ns\n"),
	}

	namespaces := func(side normalize.Rendered) map[string]struct{} {
		out := map[string]struct{}{}

		for rel := range side {
			if ns, ok := namespaceOf(rel); ok {
				out[ns] = struct{}{}
			}
		}

		return out
	}

	oldNamespaces, newNamespaces := namespaces(oldSide), namespaces(newSide)
	// A filter dropped the resources of "filtered" on the new side: it still
	// has the namespace.
	newNamespaces["filtered"] = struct{}{}

	diffs := compareRendered(oldSide, newSide, prefixLabels("a", "b"), false, nil)

	var got []string

	for _, e := range groupNamespaces(diffs, oldNamespaces, newNamespaces) {
		if e.group != nil {
			got = append(got, fmt.Sprintf("%c %s", e.group.status, e.group.label()))
			continue
		}

		got = append(got, fmt.Sprintf("%c %s", e.diff.status, e.diff.rel))
	}

	want := []string{
		"D _cluster/Namespace/empty.yaml",
		"A _cluster/Namespace/single.yaml",
		"D both/ConfigMap/a.yaml",
		"A both/ConfigMap/b.yaml",
		"A namespace extra (2 resources)",
		"D filtered/ConfigMap/a.yaml",
		"D filtered/ConfigMap/b.yaml",
		"D namespace gone (2 resources)",
		"D single/ConfigMap/a.yaml",
		"A namespace zzz (2 resources)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}

	// --full: every resource keeps its diff.
	full := compareRendered(oldSide, newSide, prefixLabels("a", "b"), true, nil)
	if entries := groupNamespaces(full, oldNamespaces, newNamespaces); len(entries) != len(full) {
		t.Errorf("--full: got %d entries, want %d", len(entries), len(full))
	}
}
