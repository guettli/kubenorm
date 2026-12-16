package normalize

import (
	"errors"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// pruneYAML normalizes the resources of the YAML with StrictUnknownFields
// (so unknown fields are removed) and the CRDs of the YAML, ignoring the
// messages about unknown fields, and returns them as YAML.
func pruneYAML(t *testing.T, in string) string {
	t.Helper()

	resources, err := ParseYAML([]byte(in), "in.yaml")
	if err != nil {
		t.Fatal(err)
	}

	opts := (&Options{StrictUnknownFields: true}).WithCRDs(resources)
	out := ""

	for _, r := range resources {
		_, err := opts.normalize(r.Object, nil)
		if err != nil {
			t.Fatal(err)
		}

		b, err := yaml.Marshal(r.Object)
		if err != nil {
			t.Fatal(err)
		}

		out += "---\n" + string(b)
	}

	return out
}

// The api-server prunes the fields a CRD schema does not know and null in
// non-nullable fields. x-kubernetes-preserve-unknown-fields,
// additionalProperties and embedded resources keep their fields.
func TestPruneByCRDSchema(t *testing.T) {
	t.Parallel()

	got := pruneYAML(t, `
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: widgets.example.com}
spec:
  group: example.com
  names: {kind: Widget, plural: widgets}
  scope: Namespaced
  versions:
  - name: v1
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        type: object
        properties:
          spec:
            type: object
            properties:
              a: {type: string}
              withDefault: {type: string, default: x}
              opt: {type: string, nullable: true}
              free:
                type: object
                x-kubernetes-preserve-unknown-fields: true
                properties:
                  known: {type: object, properties: {b: {type: string}}}
              labels:
                type: object
                additionalProperties: {type: string}
              list:
                type: array
                items: {type: object, properties: {c: {type: string}}}
              template:
                type: object
                x-kubernetes-embedded-resource: true
                properties: {spec: {type: object, properties: {d: {type: string}}}}
  - name: v2
    served: true
    storage: false
    schema:
      openAPIV3Schema:
        type: object
        x-kubernetes-preserve-unknown-fields: true
---
apiVersion: example.com/v1
kind: Widget
metadata: {name: w1, namespace: ns}
spec:
  a: null
  withDefault: null
  opt: null
  typo: 1
  free:
    anything: 1
    known: {b: "", unknown: 1}
  labels: {x: "1", "y": null}
  list:
  - {c: "", unknown: 1}
  template:
    apiVersion: v1
    kind: Pod
    metadata: {name: p}
    spec: {d: "", unknown: 1}
    unknown: 1
unknown: 1
---
apiVersion: example.com/v2
kind: Widget
metadata: {name: w2, namespace: ns}
spec:
  typo: 1
`)

	want := `---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.example.com
spec:
  group: example.com
  names:
    kind: Widget
    plural: widgets
  scope: Namespaced
  versions:
  - name: v1
    schema:
      openAPIV3Schema:
        properties:
          spec:
            properties:
              a:
                type: string
              free:
                properties:
                  known:
                    properties:
                      b:
                        type: string
                    type: object
                type: object
                x-kubernetes-preserve-unknown-fields: true
              labels:
                additionalProperties:
                  type: string
                type: object
              list:
                items:
                  properties:
                    c:
                      type: string
                  type: object
                type: array
              opt:
                nullable: true
                type: string
              template:
                properties:
                  spec:
                    properties:
                      d:
                        type: string
                    type: object
                type: object
                x-kubernetes-embedded-resource: true
              withDefault:
                default: x
                type: string
            type: object
        type: object
    served: true
    storage: true
  - name: v2
    schema:
      openAPIV3Schema:
        type: object
        x-kubernetes-preserve-unknown-fields: true
    served: true
    storage: false
---
apiVersion: example.com/v1
kind: Widget
metadata:
  name: w1
  namespace: ns
spec:
  free:
    anything: 1
    known:
      b: ""
  labels:
    x: "1"
  list:
  - c: ""
  opt: null
  template:
    apiVersion: v1
    kind: Pod
    metadata:
      name: p
    spec:
      d: ""
---
apiVersion: example.com/v2
kind: Widget
metadata:
  name: w2
  namespace: ns
spec:
  typo: 1
`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// Review cases, checked against the pruning and defaulting of
// k8s.io/apiextensions-apiserver: x-kubernetes-preserve-unknown-fields on
// an array reaches its items, additionalProperties: true prunes nested
// maps by an empty schema, and a non-nullable null with a default becomes
// the default where the default rules don't remove it (map values, list
// items).
func TestPruneByCRDSchema_Structural(t *testing.T) {
	t.Parallel()

	got := pruneYAML(t, `
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: widgets.example.com}
spec:
  group: example.com
  names: {kind: Widget, plural: widgets}
  scope: Namespaced
  versions:
  - name: v1
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        type: object
        properties:
          spec:
            type: object
            properties:
              free:
                type: object
                additionalProperties: true
                properties: {a: {type: string}}
              arr:
                type: array
                x-kubernetes-preserve-unknown-fields: true
                items: {type: object, properties: {c: {type: string}}}
              m:
                type: object
                additionalProperties: {type: string, default: dflt}
              l:
                type: array
                items: {type: string, default: dflt}
              p: {type: string, default: dflt}
---
apiVersion: example.com/v1
kind: Widget
metadata: {name: w, namespace: ns}
spec:
  free: {a: x, nested: {b: 1}, scalar: 2}
  arr:
  - {c: x, unknown: 1}
  m: {k: null}
  l: [null]
  p: null
`)

	want := `---
apiVersion: example.com/v1
kind: Widget
metadata:
  name: w
  namespace: ns
spec:
  arr:
  - c: x
    unknown: 1
  free:
    a: x
    nested: {}
    scalar: 2
  l:
  - dflt
  m:
    k: dflt
`

	_, widget, _ := strings.Cut(got, "---\napiVersion: example.com/v1")
	if got := "---\napiVersion: example.com/v1" + widget; got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// The api-server does not prune for a CRD with preserveUnknownFields: true
// (legacy CRDs) or an apiextensions.k8s.io/v1beta1 CRD, and a later copy of
// the CRD replaces the schema of an earlier one (WithCRDs, then the input).
func TestPruneByCRDSchema_PreserveUnknownFields(t *testing.T) {
	t.Parallel()

	crd := func(apiVersion, preserve string) []Resource {
		resources, err := ParseYAML([]byte(`
apiVersion: `+apiVersion+`
kind: CustomResourceDefinition
metadata: {name: widgets.example.com}
spec:
  group: example.com
  names: {kind: Widget, plural: widgets}
  scope: Namespaced
  `+preserve+`
  versions:
  - name: v1
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        type: object
        properties:
          spec: {type: object, properties: {a: {type: string}}}
`), "crd.yaml")
		if err != nil {
			t.Fatal(err)
		}

		return resources
	}

	widget := func() []Resource {
		resources, err := ParseYAML([]byte(`
apiVersion: example.com/v1
kind: Widget
metadata: {name: w, namespace: ns}
spec: {a: x, legacy: 1}
`), "widget.yaml")
		if err != nil {
			t.Fatal(err)
		}

		return resources
	}

	for _, tc := range []struct {
		name       string
		known, in  []Resource
		wantLegacy bool
	}{
		{"v1 prunes", crd("apiextensions.k8s.io/v1", ""), nil, false},
		{"preserveUnknownFields", crd("apiextensions.k8s.io/v1", "preserveUnknownFields: true"), nil, true},
		{"v1beta1", crd("apiextensions.k8s.io/v1beta1", ""), nil, true},
		{"later CRD wins", crd("apiextensions.k8s.io/v1", ""), crd("apiextensions.k8s.io/v1", "preserveUnknownFields: true"), true},
	} {
		opts := (&Options{StrictUnknownFields: true}).WithCRDs(append(tc.known, tc.in...))
		obj := widget()[0].Unstructured().Object

		_, err := opts.normalize(obj, nil)
		if err != nil {
			t.Fatal(err)
		}

		spec := asMap(obj["spec"])
		if _, ok := spec["legacy"]; ok != tc.wantLegacy {
			t.Errorf("%s: spec = %v", tc.name, spec)
		}
	}
}

// Normalize (one object, CRDs from WithCRDs) prunes too, and keepFields
// protects a field from it.
func TestPruneByCRDSchema_NormalizeAndKeepFields(t *testing.T) {
	t.Parallel()

	crd, err := ParseYAML([]byte(`
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata: {name: widgets.example.com}
spec:
  group: example.com
  names: {kind: Widget, plural: widgets}
  scope: Namespaced
  versions:
  - name: v1
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        type: object
        properties:
          spec: {type: object, properties: {a: {type: string}}}
`), "crd.yaml")
	if err != nil {
		t.Fatal(err)
	}

	cfg, err := ParseConfig("keep.yaml", []byte("keepFields:\n  - kind: Widget\n    fields: [spec.kept]\n"))
	if err != nil {
		t.Fatal(err)
	}

	obj := map[string]any{
		"apiVersion": "example.com/v1", "kind": "Widget",
		"metadata": map[string]any{"name": "w", "namespace": "ns"},
		"spec":     map[string]any{"a": nil, "kept": int64(1), "typo": int64(1)},
	}

	err = (&Options{Config: cfg, StrictUnknownFields: true}).WithCRDs(crd).Normalize(obj)
	if !errors.Is(err, ErrUnknownField) || !strings.Contains(err.Error(), "spec.typo") || strings.Contains(err.Error(), "spec.kept") {
		t.Fatalf("err = %v, want unknown field spec.typo", err)
	}

	spec := asMap(obj["spec"])
	if len(spec) != 1 || spec["kept"] != int64(1) {
		t.Errorf("spec = %v, want only kept: 1", spec)
	}
}
