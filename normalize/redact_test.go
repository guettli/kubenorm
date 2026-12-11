package normalize

import (
	"fmt"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestRedactSecretsDropsCopyAnnotations(t *testing.T) {
	t.Parallel()

	const value = "fixture-redact-copy-annotations"

	for _, noConfig := range []bool{true, false} {
		obj := map[string]any{
			"apiVersion": "v1",
			"kind":       kindSecret,
			"metadata": map[string]any{
				"name":      "s",
				"namespace": "default",
				"annotations": map[string]any{
					"kubectl.kubernetes.io/last-applied-configuration": `{"data":{"p":"` + value + `"}}`,
					"objectset.rio.cattle.io/applied":                  "H4sI-" + value,
					"kapp.k14s.io/original":                            `{"stringData":{"p":"` + value + `"}}`,
					"example.com/keep":                                 "yes",
				},
			},
			"stringData": map[string]any{"p": value},
		}

		opts := &Options{RedactSecrets: true}

		if !noConfig {
			cfg, err := LoadConfig(true, "")
			if err != nil {
				t.Fatal(err)
			}

			opts.Config = cfg
		}

		err := opts.Normalize(obj)
		if err != nil {
			t.Fatal(err)
		}

		out, err := yaml.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}

		if strings.Contains(string(out), value) {
			t.Fatalf("noConfig=%v: secret value leaked:\n%s", noConfig, out)
		}

		if !strings.Contains(string(out), "example.com/keep") {
			t.Fatalf("noConfig=%v: unrelated annotation removed:\n%s", noConfig, out)
		}
	}
}

func TestParseYAMLTypedListItems(t *testing.T) {
	t.Parallel()

	input := `apiVersion: v1
kind: List
items:
- metadata: {name: generic}
---
apiVersion: apps/v1
kind: DeploymentList
items:
- metadata: {name: typed}
- kind: Foo
  metadata: {name: has-kind}
---
apiVersion: v1
kind: ComponentStatusList
items:
- metadata: {name: cs}
`

	resources, err := ParseYAML([]byte(input), "in")
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]string{}

	for _, r := range resources {
		u := r.Unstructured()
		got[u.GetName()] = u.GetAPIVersion() + " " + u.GetKind()
	}

	want := map[string]string{
		"generic":  " ",                  // a generic List has no type
		"typed":    "apps/v1 Deployment", // from the typed list
		"has-kind": " Foo",               // like kubectl: only if both are empty
		"cs":       "v1 ComponentStatus",
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s: got %q, want %q", name, got[name], w)
		}
	}
}

func TestExplainHidesRedactedValues(t *testing.T) {
	t.Parallel()

	const value = "fixture-explain-hidden"

	resources := []Resource{{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       kindSecret,
		"metadata": map[string]any{
			"name": "s", "namespace": "ns",
			"managedFields": []any{map[string]any{"manager": "m"}},
		},
		"stringData": map[string]any{"p": value},
	}}}

	explanations, err := (&Options{RedactSecrets: true}).Explain(resources)
	if err != nil {
		t.Fatal(err)
	}

	var hidden, managedFieldsShown bool

	for _, change := range explanations[0].Changes {
		if strings.Contains(fmt.Sprint(change.Old), value) {
			t.Fatalf("explain shows the value: %+v", change)
		}

		if change.Path == "stringData.p" && change.Old == hiddenValue {
			hidden = true
		}

		// Other steps keep their old values.
		if change.Path == "metadata.managedFields" && change.Old != nil && change.Old != hiddenValue {
			managedFieldsShown = true
		}
	}

	if !hidden || !managedFieldsShown {
		t.Fatalf("hidden=%v managedFieldsShown=%v: %+v", hidden, managedFieldsShown, explanations[0].Changes)
	}
}

func TestRedactHelmReleaseConfigMap(t *testing.T) {
	t.Parallel()

	const release = "H4sIAAAAAAAC-fixture-helm-release"

	newCM := func(labels map[string]any) map[string]any {
		return map[string]any{
			"apiVersion": "v1",
			"kind":       kindConfigMap,
			"metadata":   map[string]any{"name": "sh.helm.release.v1.app.v1", "namespace": "ns", "labels": labels},
			"data":       map[string]any{"release": release},
		}
	}

	for _, labels := range []map[string]any{
		{"owner": "helm", "name": "app", "status": "deployed"},
		{"OWNER": "TILLER", "NAME": "app"},
	} {
		obj := newCM(labels)
		metadata, _ := obj["metadata"].(map[string]any)
		metadata["annotations"] = map[string]any{lastAppliedAnnotation: `{"data":{"release":"` + release + `"}}`}

		explanations, err := (&Options{RedactSecrets: true}).Explain([]Resource{{Object: obj}})
		if err != nil {
			t.Fatal(err)
		}

		if data, _ := obj["data"].(map[string]any); data["release"] != RedactionMarker || metadata["annotations"] != nil {
			t.Fatalf("%v: release or annotation kept: %v", labels, obj)
		}

		if strings.Contains(fmt.Sprint(explanations), release) {
			t.Fatalf("%v: explain shows the release: %v", labels, explanations)
		}

		// norm --check --redact-secrets: the input side is redacted too.
		if !Redact(newCM(labels)) {
			t.Fatalf("%v: Redact changed nothing", labels)
		}
	}

	// Without the labels, or without --redact-secrets, the data stays.
	for _, labels := range []map[string]any{{"owner": "someone", "name": "x"}, {"owner": "helm"}} {
		other := newCM(labels)
		if Redact(other) {
			t.Fatalf("unexpected redaction: %v", other)
		}
	}

	helm := newCM(map[string]any{"owner": "helm", "name": "app"})

	err := (&Options{}).Normalize(helm)
	if err != nil {
		t.Fatal(err)
	}

	if data, _ := helm["data"].(map[string]any); data["release"] != release {
		t.Fatalf("release redacted without --redact-secrets: %v", helm["data"])
	}
}
