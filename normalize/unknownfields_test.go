package normalize

import (
	"errors"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

const unknownFieldsInput = `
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
              size: {type: integer}
              template:
                type: object
                x-kubernetes-embedded-resource: true
                x-kubernetes-preserve-unknown-fields: true
---
apiVersion: example.com/v1
kind: Widget
metadata: {name: w, namespace: ns}
spec:
  size: 1
  sise: 2
  template:
    apiVersion: v1
    kind: Pod
    metadata: {name: p, lables: {a: b}}
    anything: kept
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: d, namespace: ns, annotaions: {a: b}}
spec:
  replcas: 2
  selector: {matchLabels: {app: d}}
  template:
    metadata: {labels: {app: d}}
    spec:
      containers:
      - name: c
        image: i
        imagePullPolicyy: Always
        env:
        - {name: E, valu: x}
---
apiVersion: v1
kind: Pod
metadata: {name: p, namespace: ns}
spec:
  containers:
  - name: c
    image: i
    resources:
      limits: {cpu: "1"}
      limit: {cpu: "1"}
  overhead: {cpu: "1"}
---
apiVersion: other.example.com/v1
kind: Gadget
metadata: {name: g, namespace: ns, lables: {a: b}}
spec: {unknownCRD: kept}
`

var wantUnknownFields = []string{
	"Widget ns/w from in.yaml: unknown field spec.sise",
	"Widget ns/w from in.yaml: unknown field spec.template.metadata.lables",
	"Deployment ns/d from in.yaml: unknown field metadata.annotaions",
	"Deployment ns/d from in.yaml: unknown field spec.replcas",
	"Deployment ns/d from in.yaml: unknown field spec.template.spec.containers[0].imagePullPolicyy",
	"Deployment ns/d from in.yaml: unknown field spec.template.spec.containers[0].env[0].valu",
	"Pod ns/p from in.yaml: unknown field spec.containers[0].resources.limit",
	"Gadget ns/g from in.yaml: unknown field metadata.lables",
}

func processUnknown(t *testing.T, opts *Options, in string) ([]Resource, error) {
	t.Helper()

	resources, err := ParseYAML([]byte(in), "in.yaml")
	if err != nil {
		t.Fatal(err)
	}

	return opts.Process(resources)
}

// With StrictUnknownFields, the fields that the type of a resource does
// not have are an error, with the path of each.
func TestUnknownFields_Strict(t *testing.T) {
	t.Parallel()

	_, err := processUnknown(t, &Options{StrictUnknownFields: true}, unknownFieldsInput)
	if !errors.Is(err, ErrUnknownField) {
		t.Fatalf("err = %v, want ErrUnknownField", err)
	}

	for _, want := range wantUnknownFields {
		if !strings.Contains(err.Error(), want+"\n") && !strings.HasSuffix(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}

	if got := strings.Count(err.Error(), "unknown field "); got != len(wantUnknownFields) {
		t.Errorf("%d unknown fields, want %d:\n%v", got, len(wantUnknownFields), err)
	}
}

// Without StrictUnknownFields, they are warnings; either way they are
// removed, like the api-server does. What a schema or metadata allows
// stays: additional fields of a preserve-unknown-fields embedded resource,
// the spec of a custom resource without CRD.
func TestUnknownFields_Warn(t *testing.T) {
	t.Parallel()

	var warnings []string

	opts := &Options{Warn: func(msg string) { warnings = append(warnings, msg) }}

	kept, err := processUnknown(t, opts, unknownFieldsInput)
	if err != nil {
		t.Fatal(err)
	}

	if len(warnings) != len(wantUnknownFields) {
		t.Errorf("warnings = %q, want %d", warnings, len(wantUnknownFields))
	}

	for _, w := range warnings {
		if !strings.HasSuffix(w, ", the api-server drops it") {
			t.Errorf("warning %q", w)
		}
	}

	out := ""

	for _, r := range kept {
		b, err := yaml.Marshal(r.Unstructured().Object)
		if err != nil {
			t.Fatal(err)
		}

		out += string(b) + "---\n"
	}

	for _, gone := range []string{"sise", "lables", "annotaions", "replcas", "imagePullPolicyy", "valu", "limit:"} {
		if strings.Contains(out, gone) {
			t.Errorf("%s not removed:\n%s", gone, out)
		}
	}

	for _, stays := range []string{"anything: kept", "unknownCRD: kept", "size: 1", "limits:", "overhead:"} {
		if !strings.Contains(out, stays) {
			t.Errorf("%s removed:\n%s", stays, out)
		}
	}
}

// keepFields keeps an unknown field, a removeFields rule removes it
// anyway: neither is an error, the user decided.
func TestUnknownFields_KeepAndRemoveRules(t *testing.T) {
	t.Parallel()

	cfg, err := ParseConfig("rules.yaml", []byte(`
keepFields:
  - kind: Deployment
    fields:
      - spec.replcas
removeFields:
  - kind: Deployment
    fields:
      - spec.template.spec.containers.imagePullPolicyy
      - metadata.annotaions
`))
	if err != nil {
		t.Fatal(err)
	}

	kept, err := processUnknown(t, &Options{Config: cfg, StrictUnknownFields: true}, `
apiVersion: apps/v1
kind: Deployment
metadata: {name: d, namespace: ns, annotaions: {a: b}}
spec:
  replcas: 2
  selector: {matchLabels: {app: d}}
  template:
    metadata: {labels: {app: d}}
    spec:
      containers:
      - {name: c, image: i, imagePullPolicyy: Always}
`)
	if err != nil {
		t.Fatal(err)
	}

	spec := asMap(kept[0].Unstructured().Object["spec"])
	if spec["replcas"] != int64(2) {
		t.Errorf("spec.replcas = %v, want kept", spec["replcas"])
	}
}

// Normalize reports the unknown fields of the single object.
func TestUnknownFields_Normalize(t *testing.T) {
	t.Parallel()

	obj := map[string]any{
		fieldAPIVersion: "v1",
		fieldKind:       "ConfigMap",
		fieldMetadata:   map[string]any{"name": "c", "namespace": "ns"},
		"date":          map[string]any{"a": "b"},
	}

	err := (&Options{StrictUnknownFields: true}).Normalize(obj)
	if !errors.Is(err, ErrUnknownField) || !strings.Contains(err.Error(), "unknown field date") {
		t.Fatalf("err = %v, want unknown field date", err)
	}

	if _, ok := obj["date"]; ok {
		t.Error("date not removed")
	}
}

func TestFormatPath(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		path []any
		want string
	}{
		{[]any{"spec", "containers", 0, "name"}, "spec.containers[0].name"},
		{[]any{"metadata", "a.b"}, `metadata["a.b"]`},
		{[]any{"x"}, "x"},
	} {
		if got := formatPath(tc.path); got != tc.want {
			t.Errorf("formatPath(%v) = %q, want %q", tc.path, got, tc.want)
		}
	}
}
