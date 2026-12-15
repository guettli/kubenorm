package normalize

import (
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// processWithPatches parses input and patches and runs Process without
// the common config.
func processWithPatches(t *testing.T, input string, patches ...string) ([]Resource, error) {
	t.Helper()

	resources, err := ParseYAML([]byte(input), "input.yaml")
	if err != nil {
		t.Fatal(err)
	}

	opts := &Options{}

	for i, p := range patches {
		parsed, err := ParseYAML([]byte(p), filepath.Join("patches", string(rune('a'+i))+".yaml"))
		if err != nil {
			t.Fatal(err)
		}

		opts.Patches = append(opts.Patches, parsed...)
	}

	return opts.Process(resources)
}

func mustProcessWithPatches(t *testing.T, input string, patches ...string) string {
	t.Helper()

	resources, err := processWithPatches(t, input, patches...)
	if err != nil {
		t.Fatal(err)
	}

	var b strings.Builder

	for _, r := range resources {
		out, err := yaml.Marshal(r.Object)
		if err != nil {
			t.Fatal(err)
		}

		b.WriteString("---\n")
		b.Write(out)
	}

	return b.String()
}

const patchDeployments = `apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: a}
spec:
  template:
    spec:
      containers:
      - name: web
        image: nginx
        resources: {limits: {cpu: "1"}}
      - name: log
        image: busybox
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: b}
spec:
  template:
    spec:
      containers:
      - {name: web, image: nginx}
`

func TestPatchStrategicMerge(t *testing.T) {
	t.Parallel()

	got := mustProcessWithPatches(t, patchDeployments, `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: a}
spec:
  template:
    spec:
      containers:
      - name: web
        resources: {limits: {memory: 1Gi}}
      - name: log
        $patch: delete
`)

	// Containers are merged by name: cpu stays, memory is added, log goes.
	for _, want := range []string{"cpu: \"1\"", "memory: 1Gi"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}

	if strings.Contains(got, "busybox") {
		t.Errorf("container log not deleted:\n%s", got)
	}
}

func TestPatchEveryNamespace(t *testing.T) {
	t.Parallel()

	got := mustProcessWithPatches(t, patchDeployments, `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: "*", labels: {team: x}}
`)

	if strings.Count(got, "team: x") != 2 {
		t.Fatalf("want the label on both Deployments:\n%s", got)
	}

	if strings.Contains(got, `namespace: '*'`) || strings.Contains(got, `namespace: "*"`) {
		t.Fatalf("the namespace of the patch must not be copied:\n%s", got)
	}
}

func TestPatchOrder(t *testing.T) {
	t.Parallel()

	patch := "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: a}\ndata: {k: %s}\n"

	got := mustProcessWithPatches(t, "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: a}\ndata: {k: v0}\n",
		strings.Replace(patch, "%s", "first", 1), strings.Replace(patch, "%s", "second", 1))

	if !strings.Contains(got, "k: second") {
		t.Fatalf("the later patch must win:\n%s", got)
	}
}

func TestPatchJSONMergeForCustomResources(t *testing.T) {
	t.Parallel()

	got := mustProcessWithPatches(t, `
apiVersion: example.com/v1
kind: Widget
metadata: {name: w, namespace: a}
spec:
  items: [a, b]
  keep: 1
  drop: 2
`, `
apiVersion: example.com/v1
kind: Widget
metadata: {name: w, namespace: a}
spec:
  items: [c]
  drop: null
`)

	for _, want := range []string{"- c", "keep: 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}

	for _, unwanted := range []string{"- a", "drop:"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("unexpected %q in\n%s", unwanted, got)
		}
	}
}

func TestPatchDeleteResource(t *testing.T) {
	t.Parallel()

	resources, err := processWithPatches(t, patchDeployments, `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: b}
$patch: delete
`)
	if err != nil {
		t.Fatal(err)
	}

	if len(resources) != 1 || resources[0].Unstructured().GetNamespace() != "a" {
		t.Fatalf("want only the Deployment in a, got %d resources", len(resources))
	}
}

func TestPatchClusterScoped(t *testing.T) {
	t.Parallel()

	got := mustProcessWithPatches(t, `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: viewer}
rules: [{apiGroups: [""], resources: [pods], verbs: [get]}]
`, `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: viewer, labels: {team: x}}
`)

	if !strings.Contains(got, "team: x") {
		t.Fatalf("missing label:\n%s", got)
	}
}

func TestPatchErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, patch, err string }{
		{"no match", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: api, namespace: a}\n", "matches no resource: Deployment.apps a/api"},
		{"no match with glob", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web, namespace: 'c*'}\n", "matches no resource"},
		{"other group", "apiVersion: extensions/v1beta1\nkind: Deployment\nmetadata: {name: web, namespace: a}\n", "matches no resource"},
		{"namespace missing", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web}\n", "metadata.namespace is required"},
		{"cluster-scoped with namespace", "apiVersion: v1\nkind: Namespace\nmetadata: {name: a, namespace: a}\n", "cluster-scoped, remove metadata.namespace"},
		{"name missing", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {namespace: a}\n", "metadata.name are required"},
		{"bad glob", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web, namespace: '['}\n", "invalid namespace glob"},
		{"top-level directive", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web, namespace: a}\n$patch: replace\n", `only "$patch: delete" is allowed`},
		{"delete with content", "apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web, namespace: a}\n$patch: delete\nspec: {}\n", `only "$patch: delete" is allowed`},
	} {
		_, err := processWithPatches(t, patchDeployments, tc.patch)
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: got error %v, want %q", tc.name, err, tc.err)
		}
	}
}

func TestPatchDirectiveNeedsBuiltinKind(t *testing.T) {
	t.Parallel()

	_, err := processWithPatches(t, "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: a}\nspec: {items: [{name: x}]}\n",
		"apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: a}\nspec: {items: [{name: x, $patch: delete}]}\n")
	if err == nil || !strings.Contains(err.Error(), "needs a built-in kind") {
		t.Fatalf("got %v", err)
	}
}

func TestReadPatches(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cm := "apiVersion: v1\nkind: ConfigMap\nmetadata: {name: NAME, namespace: ns}\ndata: {k: '${VAR}'}\n"
	// Byte order: "10-" before "9-".
	writeTestFile(t, filepath.Join(dir, "9-b.yaml"), strings.Replace(cm, "NAME", "nine", 1))
	writeTestFile(t, filepath.Join(dir, "10-a.yaml"), strings.Replace(cm, "NAME", "ten", 1))
	single := filepath.Join(t.TempDir(), "first.yaml")
	writeTestFile(t, single, strings.Replace(cm, "NAME", "first", 1))

	patches, err := ReadPatches([]string{single, dir}, nil, lookupVars(map[string]string{"VAR": "v"}))
	if err != nil {
		t.Fatal(err)
	}

	names := make([]string, 0, len(patches))
	for _, p := range patches {
		names = append(names, p.Unstructured().GetName())
	}

	if strings.Join(names, ",") != "first,ten,nine" {
		t.Fatalf("got order %v", names)
	}

	_, err = ReadPatches([]string{dir}, nil, lookupVars(nil))
	if err == nil || !strings.Contains(err.Error(), "variable VAR is not set") {
		t.Fatalf("want an error for the unset variable, got %v", err)
	}

	_, err = ReadPatches([]string{dir}, []string{dir}, lookupVars(map[string]string{"VAR": "v"}))
	if err == nil || !strings.Contains(err.Error(), "read both as an input and as a patch") {
		t.Fatalf("want an overlap error, got %v", err)
	}
}

func TestDiffListsByName(t *testing.T) {
	t.Parallel()

	before := []any{
		map[string]any{"name": "a", "image": "x"},
		map[string]any{"name": "b", "image": "y"},
	}
	after := []any{
		map[string]any{"name": "b", "image": "z"},
		map[string]any{"name": "c", "image": "w"},
	}

	var changes []Change

	diffValues(before, after, "containers", "r", &changes)

	got := make([]string, 0, len(changes))
	for _, c := range changes {
		got = append(got, formatTestChange(c))
	}

	want := "- containers[0] | ~ containers[0].image | + containers[1]"
	if strings.Join(got, " | ") != want {
		t.Fatalf("got %q, want %q", strings.Join(got, " | "), want)
	}
}

func formatTestChange(c Change) string {
	switch {
	case c.New == nil:
		return "- " + c.Path
	case c.Old == nil:
		return "+ " + c.Path
	default:
		return "~ " + c.Path
	}
}

func TestPatchOlderVersionOfBuiltinKind(t *testing.T) {
	t.Parallel()

	// apps/v1beta1 is not apps/v1, but containers are still merged by name.
	got := mustProcessWithPatches(t, strings.Replace(patchDeployments, "apps/v1", "apps/v1beta1", 2), `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: a}
spec: {template: {spec: {containers: [{name: sidecar, image: s}]}}}
`)

	for _, want := range []string{"name: web", "name: log", "name: sidecar"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

func TestPatchDirectiveWithoutTargetField(t *testing.T) {
	t.Parallel()

	_, err := processWithPatches(t, patchDeployments, `
apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: a}
spec:
  strategy:
    $retainKeys: [type]
    type: Recreate
`)
	if err == nil || !strings.Contains(err.Error(), "the directive at spec.strategy.$retainKeys has no effect") {
		t.Fatalf("got %v", err)
	}
}

func TestPatchClusterScopedWithNamespace(t *testing.T) {
	t.Parallel()

	// Some charts set a namespace on cluster-scoped resources.
	got := mustProcessWithPatches(t, `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: viewer, namespace: oops}
`, `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: viewer, labels: {team: x}}
`)

	if !strings.Contains(got, "team: x") {
		t.Fatalf("missing label:\n%s", got)
	}
}

func TestPatchDollarKeysInCustomResources(t *testing.T) {
	t.Parallel()

	got := mustProcessWithPatches(t, "apiVersion: example.com/v1\nkind: Dashboard\nmetadata: {name: d, namespace: a}\nspec: {}\n",
		"apiVersion: example.com/v1\nkind: Dashboard\nmetadata: {name: d, namespace: a}\nspec: {json: {$schema: x}}\n")
	if !strings.Contains(got, "$schema: x") {
		t.Fatalf("missing $schema:\n%s", got)
	}
}

func TestPatchDeletedIsSkipped(t *testing.T) {
	t.Parallel()

	resources, err := ParseYAML([]byte(patchDeployments), "input.yaml")
	if err != nil {
		t.Fatal(err)
	}

	patch, err := ParseYAML([]byte("apiVersion: apps/v1\nkind: Deployment\nmetadata: {name: web, namespace: b}\n$patch: delete\n"), "p.yaml")
	if err != nil {
		t.Fatal(err)
	}

	_, skipped, err := (&Options{Patches: patch}).ProcessSkipped(resources)
	if err != nil {
		t.Fatal(err)
	}

	if len(skipped) != 1 || skipped[0].Reason != "deleted by patch" || skipped[0].Resource.Unstructured().GetNamespace() != "b" {
		t.Fatalf("got %+v", skipped)
	}
}

func TestPatchTargetSOPSEncrypted(t *testing.T) {
	t.Parallel()

	_, err := processWithPatches(t, "apiVersion: v1\nkind: Secret\nmetadata: {name: s, namespace: a}\nsops: {mac: x}\n",
		"apiVersion: v1\nkind: Secret\nmetadata: {name: s, namespace: a}\ndata: {k: dg==}\n")
	if err == nil || !strings.Contains(err.Error(), "is SOPS-encrypted and skipped") {
		t.Fatalf("got %v", err)
	}
}

func TestReadPatchesRejects(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ content, err string }{
		{"apiVersion: v1\nkind: ConfigMap\nmetdata: {name: cm, namespace: a}\n", "a patch needs apiVersion, kind and metadata"},
		{"apiVersion: v1\nkind: Secret\nmetadata: {name: s, namespace: a}\nsops: {mac: x}\n", "SOPS-encrypted patches are not supported"},
		{"apiVersion: v1\nkind: List\nmetadata: {}\nitems: [{apiVersion: v1, kind: ConfigMap, metadata: {name: a, namespace: a}}]\n", "a List is not a patch"},
	} {
		file := filepath.Join(t.TempDir(), "p.yaml")
		writeTestFile(t, file, tc.content)

		_, err := ReadPatches([]string{file}, nil, lookupVars(nil))
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%q: got %v, want %q", tc.content, err, tc.err)
		}
	}
}

func TestDiffListsOrder(t *testing.T) {
	t.Parallel()

	a := map[string]any{"name": "a"}
	b := map[string]any{"name": "b"}

	var changes []Change

	diffValues([]any{a, b}, []any{b, a}, "containers", "r", &changes)

	if len(changes) != 1 || changes[0].Path != "containers (order)" {
		t.Fatalf("got %+v", changes)
	}
}
