package normalize

import (
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

const jsonPatchWidget = `apiVersion: example.com/v1
kind: Widget
metadata: {name: w, namespace: a, labels: {app: w}}
spec:
  replicas: 1
  template:
    spec:
      initContainers:
      - {name: init-a, image: busybox}
      - {name: init-b, image: alpine, resources: {limits: {cpu: 100m}}}
`

// jsonPatchTarget is the target of the patches of jsonPatchWidget.
const jsonPatchTarget = "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: a}\n"

func TestJSONPatchOps(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, ops string
		want      []string
		unwanted  []string
	}{
		{
			name: "replace",
			ops:  "- {op: replace, path: /spec/template/spec/initContainers/1/resources, value: {limits: {memory: 1Gi}}}",
			want: []string{"memory: 1Gi"}, unwanted: []string{"cpu: 100m"},
		},
		{
			name: "replace keeps integers",
			ops:  "- {op: replace, path: /spec/replicas, value: 3}",
			want: []string{"replicas: 3\n"},
		},
		{
			name: "add to a list and a map",
			ops:  "- {op: add, path: /spec/template/spec/initContainers/-, value: {name: init-c, image: c}}\n- {op: add, path: /metadata/labels/team, value: x}",
			want: []string{"name: init-c", "team: x"},
		},
		{
			name: "remove",
			ops:  "- {op: remove, path: /spec/template/spec/initContainers/0}",
			want: []string{"name: init-b"}, unwanted: []string{"init-a"},
		},
		{
			name: "move",
			ops:  "- {op: move, from: /spec/replicas, path: /spec/count}",
			want: []string{"count: 1"}, unwanted: []string{"replicas"},
		},
		{
			name: "copy",
			ops:  "- {op: copy, from: /metadata/labels/app, path: /spec/app}",
			want: []string{"app: w\n  replicas"},
		},
		{
			name: "test passes, then replace",
			ops:  "- {op: test, path: /spec/template/spec/initContainers/1/name, value: init-b}\n- {op: replace, path: /spec/template/spec/initContainers/1/image, value: alpine:3}",
			want: []string{"image: alpine:3"},
		},
		{
			name: "escaped pointer",
			ops:  "- {op: add, path: /metadata/annotations, value: {}}\n- {op: add, path: /metadata/annotations/example.com~1x, value: 'y'}",
			want: []string{"example.com/x: \"y\""},
		},
	} {
		got := mustProcessWithPatches(t, jsonPatchWidget, jsonPatchTarget+"$jsonPatch:\n"+tc.ops+"\n")

		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: missing %q in\n%s", tc.name, w, got)
			}
		}

		for _, u := range tc.unwanted {
			if strings.Contains(got, u) {
				t.Errorf("%s: unexpected %q in\n%s", tc.name, u, got)
			}
		}
	}
}

func TestJSONPatchApplyErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, ops, err string }{
		{
			"failing test",
			"- {op: replace, path: /spec/replicas, value: 2}\n- {op: test, path: /spec/template/spec/initContainers/1/name, value: init-a}",
			`$jsonPatch[1] (test "/spec/template/spec/initContainers/1/name"): test failed: /spec/template/spec/initContainers/1/name is "init-b", want "init-a"`,
		},
		{"test of a missing field", "- {op: test, path: /spec/nope, value: 1}", "test failed: /spec/nope does not exist, want 1"},
		{"replace missing key", "- {op: replace, path: /spec/nope, value: 1}", `$jsonPatch[0] (replace "/spec/nope"): /spec/nope does not exist: use op add`},
		{"remove missing key", "- {op: remove, path: /spec/nope}", `$jsonPatch[0] (remove "/spec/nope")`},
		{"add below a missing field", "- {op: add, path: /spec/nope/x, value: 1}", "add operation does not apply"},
		{"index out of range", "- {op: replace, path: /spec/template/spec/initContainers/5/image, value: x}", `$jsonPatch[0] (replace`},
		{"move from missing", "- {op: move, from: /spec/nope, path: /spec/x}", `$jsonPatch[0] (move "/spec/x")`},
		{"negative index", "- {op: remove, path: /spec/template/spec/initContainers/-1}", "negative list index"},
		{"leading zero", "- {op: remove, path: /spec/template/spec/initContainers/01}", `"01" is not a list index`},
		{"remove the end", "- {op: remove, path: /spec/template/spec/initContainers/-}", `"-" (after the last item) is only for the path of add`},
		{"replace the end", "- {op: replace, path: /spec/template/spec/initContainers/-, value: {}}", `"-" (after the last item)`},
		{"test number exactly", "- {op: test, path: /spec/replicas, value: 9007199254740993}", "/spec/replicas is 1, want 9007199254740993"},
		{"test int and float", "- {op: test, path: /spec/replicas, value: 1.5}", "is 1, want 1.5"},
		{"rename", "- {op: replace, path: /metadata/name, value: v}", `changes "Widget.example.com a/w" to "Widget.example.com a/v"`},
		{"other group", "- {op: replace, path: /apiVersion, value: other.com/v1}", `to "Widget.other.com a/w"`},
		{"whole document", "- {op: replace, path: '', value: {}}", `$jsonPatch[0] (replace ""): changes`},
		{"move the namespace", "- {op: move, from: /metadata/namespace, path: /spec/ns}", `changes "Widget.example.com a/w" to "Widget.example.com w"`},
		{"boolean label", "- {op: add, path: /metadata/labels/x, value: y}", "metadata.labels.x: true is a boolean"},
	} {
		_, err := processWithPatches(t, jsonPatchWidget, jsonPatchTarget+"$jsonPatch:\n"+tc.ops+"\n")
		if err == nil || !strings.Contains(err.Error(), tc.err) || !strings.Contains(err.Error(), "patch from patches/a.yaml document 1 for Widget a/w") {
			t.Errorf("%s: got error %v, want %q", tc.name, err, tc.err)
		}
	}
}

func TestJSONPatchCompileErrors(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, patch, err string }{
		{"empty list", "$jsonPatch: []", "must be a non-empty list"},
		{"not a list", "$jsonPatch: {op: add}", "must be a non-empty list"},
		{"unknown op", "$jsonPatch: [{op: merge, path: /spec}]", "$jsonPatch[0]: op merge is unknown"},
		{"op not a map", "$jsonPatch: [x]", "an operation is a map"},
		{"value missing", "$jsonPatch: [{op: test, path: /spec/a, value: 1}, {op: add, path: /spec/a}]", "$jsonPatch[1]: op add needs value"},
		{"from missing", "$jsonPatch: [{op: copy, path: /spec/a}]", "op copy needs from"},
		{"unknown field", "$jsonPatch: [{op: remove, path: /spec/a, value: 1}]", `op remove has no field "value"`},
		{"not a pointer", "$jsonPatch: [{op: remove, path: spec.a}]", "path spec.a is not a JSON pointer"},
		{"other fields", "$jsonPatch: [{op: remove, path: /spec/a}]\nspec: {b: 1}", "but it has spec too"},
		{"labels beside", "metadata: {name: w, namespace: a, labels: {x: 'y'}}\n$jsonPatch: [{op: remove, path: /spec/a}]", "but it has metadata too"},
		{"move into its own child", "$jsonPatch: [{op: move, from: /spec, path: /spec/inner}]", "op move can't move /spec into its own child /spec/inner"},
		{"with $patch: delete", "$patch: delete\n$jsonPatch: [{op: remove, path: /spec}]", "but it has $patch too"},
		{"nested", "spec: {$jsonPatch: [{op: remove, path: /x}]}", "$jsonPatch is only allowed at the top level, next to the target, not at spec.$jsonPatch"},
		{"nested in metadata", "metadata: {name: w, namespace: a, $jsonPatch: [{op: remove, path: /x}]}", "not at metadata.$jsonPatch"},
	} {
		patch := jsonPatchTarget + tc.patch + "\n"
		if strings.HasPrefix(tc.patch, "metadata:") {
			patch = "apiVersion: example.com/v1\nkind: Widget\n" + tc.patch + "\n"
		}

		_, err := processWithPatches(t, jsonPatchWidget, patch)
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: got error %v, want %q", tc.name, err, tc.err)
		}
	}
}

// A test op may read the target fields, it changes nothing. Numbers are
// compared by value, null is a value, and a change of the version keeps
// the target.
func TestJSONPatchTestPasses(t *testing.T) {
	t.Parallel()

	got := mustProcessWithPatches(t, "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: a}\nspec: {num: 1, flt: 1.0, big: 9007199254740993, empty: null, m: {a: [1, {b: x}]}}\n",
		jsonPatchTarget+`$jsonPatch:
- {op: test, path: /metadata/name, value: w}
- {op: test, path: /spec/num, value: 1.0}
- {op: test, path: /spec/flt, value: 1}
- {op: test, path: /spec/big, value: 9007199254740993}
- {op: test, path: /spec/empty, value: null}
- {op: test, path: /spec/m, value: {a: [1.0, {b: x}]}}
- {op: replace, path: /apiVersion, value: example.com/v2}
`)
	if !strings.Contains(got, "apiVersion: example.com/v2") {
		t.Fatalf("want the new version:\n%s", got)
	}
}

func TestJSONPatchClusterScoped(t *testing.T) {
	t.Parallel()

	got := mustProcessWithPatches(t, `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: viewer}
rules: [{apiGroups: [""], resources: [pods], verbs: [get]}]
`, `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: viewer}
$jsonPatch: [{op: add, path: /rules/0/verbs/-, value: list}]
`)

	if !strings.Contains(got, "- list") {
		t.Fatalf("missing verb:\n%s", got)
	}
}

// A value added to several resources is not shared: a later patch of one
// does not change the other.
func TestJSONPatchDeepCopy(t *testing.T) {
	t.Parallel()

	resources, err := processWithPatches(t, patchDeployments, `apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: "*"}
$jsonPatch: [{op: add, path: /spec/extra, value: {k: v}}]
`, `apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: a}
$jsonPatch: [{op: replace, path: /spec/extra/k, value: changed}]
`)
	if err != nil {
		t.Fatal(err)
	}

	for _, r := range resources {
		extra, _ := r.Object["spec"].(map[string]any)["extra"].(map[string]any)

		want := "v"
		if r.Unstructured().GetNamespace() == "a" {
			want = "changed"
		}

		if extra["k"] != want {
			t.Errorf("namespace %s: got %v, want %s", r.Unstructured().GetNamespace(), extra["k"], want)
		}
	}
}

// A document with only comments is not counted. The parallel fix of the
// document numbers (splitDocuments) may change this to the physical
// number, 2: then update the test.
func TestJSONPatchDocumentNumberAfterComments(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "p.yaml")
	writeTestFile(t, file, "# only a comment\n---\n"+jsonPatchTarget+"$jsonPatch: [{op: test, path: /spec/replicas, value: 2}]\n")

	patches, err := ReadPatches([]string{file}, nil, lookupVars(nil))
	if err != nil {
		t.Fatal(err)
	}

	resources, err := ParseYAML([]byte(jsonPatchWidget), "input.yaml")
	if err != nil {
		t.Fatal(err)
	}

	_, err = (&Options{Patches: patches}).Process(resources)
	if err == nil || !strings.Contains(err.Error(), "p.yaml document 1 for") {
		t.Fatalf("got %v", err)
	}
}

func TestJSONPatchBuiltinKindAndGlob(t *testing.T) {
	t.Parallel()

	// "*": both Deployments; the list index is used as it is, not merged
	// by name like in a strategic merge patch.
	got := mustProcessWithPatches(t, patchDeployments, `apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: "*"}
$jsonPatch:
- {op: test, path: /spec/template/spec/containers/0/name, value: web}
- {op: replace, path: /spec/template/spec/containers/0/image, value: nginx:1.27}
`)

	if strings.Count(got, "image: nginx:1.27") != 2 {
		t.Fatalf("want the image replaced in both Deployments:\n%s", got)
	}

	// The test fails in namespace b, which has only one container.
	_, err := processWithPatches(t, patchDeployments, `apiVersion: apps/v1
kind: Deployment
metadata: {name: web, namespace: "*"}
$jsonPatch: [{op: test, path: /spec/template/spec/containers/1/name, value: log}]
`)
	if err == nil || !strings.Contains(err.Error(), "for Deployment b/web") || !strings.Contains(err.Error(), "containers/1/name does not exist, want \"log\"") {
		t.Fatalf("got %v", err)
	}
}

// Merge patches and JSON patches in one file and in several files are
// applied in order: files sorted by path, documents from top to bottom.
func TestJSONPatchWithMergePatches(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "010-mixed.yaml"), jsonPatchTarget+`spec: {replicas: 2}
---
`+jsonPatchTarget+`$jsonPatch:
- {op: test, path: /spec/replicas, value: 2}
- {op: replace, path: /spec/replicas, value: ${REPLICAS}}
- {op: add, path: /metadata/labels/team, value: '${TEAM}'}
`)
	writeTestFile(t, filepath.Join(dir, "020-merge.yaml"), "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: a, labels: {team: other}}\n")
	writeTestFile(t, filepath.Join(dir, "030-json.yaml"), jsonPatchTarget+"$jsonPatch: [{op: test, path: /metadata/labels/team, value: other}]\n")

	patches, err := ReadPatches([]string{dir}, nil, lookupVars(map[string]string{"REPLICAS": "4", "TEAM": "platform"}))
	if err != nil {
		t.Fatal(err)
	}

	resources, err := ParseYAML([]byte(jsonPatchWidget), "input.yaml")
	if err != nil {
		t.Fatal(err)
	}

	out, err := (&Options{Patches: patches}).Process(resources)
	if err != nil {
		t.Fatal(err)
	}

	got, err := yaml.Marshal(out[0].Object)
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"replicas: 4\n", "team: other"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}

	// A failing test names the file and the document.
	writeTestFile(t, filepath.Join(dir, "040-fail.yaml"), "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: w, namespace: a, labels: {x: 'y'}}\n---\n"+jsonPatchTarget+
		"$jsonPatch: [{op: test, path: /spec/replicas, value: 4}, {op: test, path: /spec/replicas, value: 2}]\n")

	patches, err = ReadPatches([]string{dir}, nil, lookupVars(map[string]string{"REPLICAS": "4", "TEAM": "platform"}))
	if err != nil {
		t.Fatal(err)
	}

	_, err = (&Options{Patches: patches}).Process(resources)

	want := "040-fail.yaml document 2 for Widget a/w from input.yaml: $jsonPatch[1] (test \"/spec/replicas\"): test failed: /spec/replicas is 4, want 2"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v, want %q", err, want)
	}
}

func TestJSONPatchNoMatch(t *testing.T) {
	t.Parallel()

	_, err := processWithPatches(t, jsonPatchWidget, "apiVersion: example.com/v1\nkind: Widget\nmetadata: {name: x, namespace: a}\n$jsonPatch: [{op: remove, path: /spec}]\n")
	if err == nil || !strings.Contains(err.Error(), "patch from patches/a.yaml document 1 matches no resource: Widget.example.com a/x") {
		t.Fatalf("got %v", err)
	}
}

func TestJSONEqual(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		a, b any
		want bool
	}{
		{int64(1), float64(1), true},
		{float64(1), int64(1), true},
		{int64(1), float64(1.5), false},
		{int64(9007199254740993), float64(9007199254740992), false},
		{nil, nil, true},
		{nil, "", false},
		{"1", int64(1), false},
		{map[string]any{"a": []any{int64(1)}}, map[string]any{"a": []any{float64(1)}}, true},
		{[]any{int64(1)}, []any{int64(1), int64(2)}, false},
	} {
		if got := jsonEqual(tc.a, tc.b); got != tc.want {
			t.Errorf("jsonEqual(%#v, %#v) = %v", tc.a, tc.b, got)
		}
	}
}
